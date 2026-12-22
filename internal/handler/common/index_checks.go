// Copyright 2021 FerretDB Inc.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package common

import (
	"context"
	"errors"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
)

type textIndexCheck struct {
	index  *TextIndex
	filter *types.Document
}

// IndexChecks validates geospatial keys and text language overrides.
type IndexChecks struct {
	validation backends.ValidationOptions
	rule       documentRule
	geo        GeoIndexChecks
	text       []textIndexCheck
}

func newIndexChecks(indexes []backends.IndexInfo, geo bool) (IndexChecks, error) {
	var checks IndexChecks
	if geo {
		var err error
		checks.geo, err = newGeoIndexChecks(indexes)
		if err != nil {
			return IndexChecks{}, err
		}
	}
	for _, spec := range indexes {
		for _, key := range spec.Key {
			if key.Text {
				index := newTextIndex(spec)
				if index.version >= 2 {
					checks.text = append(checks.text, textIndexCheck{index: index, filter: spec.PartialFilterExpression})
				}
				break
			}
		}
	}
	return checks, nil
}

// LoadIndexChecks loads metadata for validating documents before writes.
func LoadIndexChecks(ctx context.Context, collection backends.Collection) (IndexChecks, error) {
	result, err := collection.ListIndexes(ctx, nil)
	if backends.ErrorCodeIs(err, backends.ErrorCodeCollectionDoesNotExist, backends.ErrorCodeDatabaseDoesNotExist) {
		return IndexChecks{}, nil
	}
	if err != nil {
		return IndexChecks{}, err
	}
	checks, err := newIndexChecks(result.Indexes, backends.SupportsPlanarIndexes(collection))
	if err != nil {
		return IndexChecks{}, err
	}
	checks.validation = result.Validation
	checks.rule, err = loadRule(ctx, result.Validation)
	return checks, err
}

// ValidateIndexDocuments checks existing documents before creating indexes.
func ValidateIndexDocuments(ctx context.Context, collection backends.Collection, indexes []backends.IndexInfo) error {
	checks, err := newIndexChecks(indexes, true)
	if err != nil || len(checks.geo) == 0 && len(checks.text) == 0 {
		return err
	}

	result, err := collection.Query(ctx, &backends.QueryParams{Operation: "find"})
	if err != nil {
		return err
	}
	defer result.Iter.Close()

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		_, doc, err := result.Iter.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			return nil
		}
		if err != nil {
			return err
		}
		if code, err := checks.Validate(doc); err != nil {
			if code != handlererrors.ErrBadValue {
				return handlererrors.NewCommandErrorMsgWithArgument(code, err.Error(), "createIndexes")
			}
			return handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrCannotCreateIndex,
				"Could not index a geospatial location: "+err.Error(), "createIndexes")
		}
	}
}

// Validate checks a document against each applicable index before storage.
func (checks IndexChecks) Validate(doc *types.Document) (handlererrors.ErrorCode, error) {
	if code, err := checks.geo.Validate(doc); err != nil {
		return code, err
	}
	for _, check := range checks.text {
		if check.filter != nil {
			matches, err := FilterDocument(doc, check.filter)
			if err != nil {
				return handlererrors.ErrBadValue, err
			}
			if !matches {
				continue
			}
		}
		switch code := check.index.collect(doc, "", false, nil, textMatchOptions{}, nil); code {
		case 17261:
			return code, errors.New("language override field must contain a string")
		case 17262:
			return code, errors.New("unsupported text index language override")
		}
	}
	return 0, nil
}

// RecheckValidation preserves the original decision for unchanged rules,
// including random expressions. Updates supply the pre-image for moderate
// validation, even if the earlier rule was strict or absent.
func (checks IndexChecks) RecheckValidation(old *types.Document) backends.ValidationRecheck {
	snapshot := checks.validation
	return func(ctx context.Context, current backends.ValidationOptions, docs []*types.Document) error {
		if current == snapshot {
			return nil
		}
		rule, err := loadRule(ctx, current)
		if err != nil {
			return err
		}
		for _, doc := range docs {
			if err := ctx.Err(); err != nil {
				return err
			}
			if code, err := rule.check(ctx, doc, old); err != nil {
				return handlererrors.NewCommandError(code, err)
			}
		}
		return nil
	}
}

// ValidateWrite checks the document validator and index constraints before storing a post-image.
func (checks IndexChecks) ValidateWrite(ctx context.Context, doc, old *types.Document) (handlererrors.ErrorCode, error) {
	if code, err := checks.rule.check(ctx, doc, old); err != nil {
		return code, err
	}
	return checks.Validate(doc)
}
