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
	"fmt"
	"slices"
	"strings"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// SortDocuments sorts given documents in place according to the given sorting conditions.
//
// If sort path is invalid, it returns a possibly wrapped types.PathError.
func SortDocuments(ctx context.Context, docs []*types.Document, sortDoc *types.Document) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	spec, err := NewContextDocumentSort(ctx, sortDoc)
	if err != nil {
		return err
	}
	if len(spec.fields) == 0 {
		return nil
	}

	rows := make([]keyedDocument, len(docs))
	for i, doc := range docs {
		if err := ctx.Err(); err != nil {
			return err
		}
		key, err := spec.Key(doc)
		if err != nil {
			return err
		}
		rows[i] = keyedDocument{doc: doc, key: key}
	}
	sortKeyedDocuments(ctx, rows, spec)
	for i, row := range rows {
		docs[i] = row.doc
	}
	return ctx.Err()
}

// NewDocumentSort validates and compiles a sort specification for repeated key generation.
func NewDocumentSort(sortDoc *types.Document) (*DocumentSort, error) {
	if sortDoc.Len() == 0 {
		return &DocumentSort{}, nil
	}
	if sortDoc.Len() > 32 {
		return nil, lazyerrors.Errorf("maximum sort keys exceeded: %v", sortDoc.Len())
	}

	result := &DocumentSort{fields: make([]sortField, sortDoc.Len())}
	for i, sortKey := range sortDoc.Keys() {
		value := must.NotFail(sortDoc.Get(sortKey))
		if metadata, ok := value.(*types.Document); ok {
			keyword, err := parseSortMetadata(metadata)
			if err != nil {
				return nil, err
			}
			result.fields[i] = sortField{order: types.Descending, metadata: keyword}
			continue
		}

		fields := strings.Split(sortKey, ".")
		if sortKey != "$natural" {
			for _, field := range fields {
				if strings.HasPrefix(field, "$") {
					return nil, handlererrors.NewCommandErrorMsgWithArgument(
						handlererrors.ErrFieldPathInvalidName,
						"FieldPath field names may not start with '$'. Consider using $getField or $setField.",
						"sort",
					)
				}
			}
		}

		sortType, err := GetSortType(sortKey, value)
		if err != nil {
			return nil, err
		}
		sortPath, err := types.NewPathFromString(sortKey)
		if err != nil {
			return nil, err
		}
		result.fields[i] = sortField{path: sortPath.Slice(), order: sortType}
	}

	return result, nil
}

func parseSortMetadata(spec *types.Document) (string, error) {
	if spec.Len() == 0 || spec.Command() != "$meta" {
		return "", handlererrors.NewCommandErrorMsg(17312, "$meta is the only expression supported by $sort")
	}
	if spec.Len() != 1 {
		return "", handlererrors.NewCommandErrorMsg(handlererrors.ErrFailedToParse, "Cannot have additional keys in a $meta sort specification")
	}
	keyword, _ := must.NotFail(spec.Get("$meta")).(string)
	switch keyword {
	case "score", "searchScore", "vectorSearchScore", metaTextScore:
		return keyword, nil
	case "randVal", "geoNearDistance":
		return "", handlererrors.NewCommandErrorMsg(handlererrors.ErrNotImplemented, "Unsupported $meta sort: "+keyword)
	default:
		return "", handlererrors.NewCommandErrorMsg(31138, "Illegal $meta sort: "+types.FormatAnyValue(spec))
	}
}

// ValidateAggregationSourceSort validates a sort considered for a collection
// read. Such a sort has no upstream stage to provide transient metadata.
func ValidateAggregationSourceSort(sortDoc *types.Document) (*types.Document, error) {
	for _, key := range sortDoc.Keys() {
		if _, ok := must.NotFail(sortDoc.Get(key)).(*types.Document); ok {
			sort, err := NewDocumentSort(sortDoc)
			if err != nil {
				return nil, err
			}
			for _, field := range sort.fields {
				if field.metadata != "" {
					return nil, unavailableSortMetadata(field.metadata)
				}
			}
		}
	}
	return ValidateSortDocument(sortDoc)
}

type findTextSortKey struct{}

// WithFindTextSort makes the text query available when generating find sort keys.
func WithFindTextSort(ctx context.Context, filter *types.Document) context.Context {
	if text := textFilterDoc(filter); text != nil {
		return context.WithValue(ctx, findTextSortKey{}, text)
	}
	return ctx
}

// NewContextDocumentSort compiles a sort with the current text query metadata.
func NewContextDocumentSort(ctx context.Context, sortDoc *types.Document) (*DocumentSort, error) {
	text, _ := ctx.Value(findTextSortKey{}).(*types.Document)
	spec, err := NewDocumentSort(sortDoc)
	if err != nil {
		return nil, err
	}
	spec.transform = aggregations.ReadCollation(ctx)
	if text != nil {
		spec.textScore = func(doc *types.Document) (float64, error) {
			return textSearchScore(ctx, doc, text)
		}
	}
	return spec, nil
}

// AggregationPushdownSort keeps a text score sort after the producing match.
func AggregationPushdownSort(sortDoc, filter *types.Document) *types.Document {
	if textFilterDoc(filter) != nil && hasTextScoreSort(sortDoc) {
		return nil
	}
	return sortDoc
}

func hasTextScoreSort(sortDoc *types.Document) bool {
	for _, key := range sortDoc.Keys() {
		value := must.NotFail(sortDoc.Get(key))
		if doc, ok := value.(*types.Document); ok {
			meta, _ := doc.Get("$meta")
			if meta == metaTextScore {
				return true
			}
		}
	}
	return false
}

// ValidateFindSort accepts text score metadata when a text query supplies it.
func ValidateFindSort(sortDoc, filter *types.Document) (*types.Document, bool, error) {
	hasTextScore := hasTextScoreSort(sortDoc)
	sorted, err := validateSortDocument(sortDoc, hasTextScore)
	if err == nil && hasTextScore && textFilterDoc(filter) == nil {
		err = unavailableSortMetadata(metaTextScore)
	}
	return sorted, hasTextScore, err
}

// ValidateSortDocument validates sort documents, and return
// proper error if it's invalid.
func ValidateSortDocument(sortDoc *types.Document) (*types.Document, error) {
	return validateSortDocument(sortDoc, false)
}

func validateSortDocument(sortDoc *types.Document, textScore bool) (*types.Document, error) {
	if sortDoc.Len() == 0 {
		return nil, nil
	}

	if sortDoc.Len() > 32 {
		return nil, lazyerrors.Errorf("maximum sort keys exceeded: %v", sortDoc.Len())
	}

	res := types.MakeDocument(sortDoc.Len())

	for _, sortKey := range sortDoc.Keys() {
		fields := strings.Split(sortKey, ".")

		switch {
		case sortKey == "$natural":
			if sortDoc.Len() != 1 {
				return nil, handlererrors.NewCommandErrorMsgWithArgument(
					handlererrors.ErrBadValue,
					fmt.Sprintf(`Cannot include '$natural' in compound sort: %v`, types.FormatAnyValue(sortDoc)),
					"sort",
				)
			}
		default:
			// TODO https://github.com/FerretDB/FerretDB/issues/3127
			for _, field := range fields {
				if strings.HasPrefix(field, "$") {
					return nil, handlererrors.NewCommandErrorMsgWithArgument(
						handlererrors.ErrFieldPathInvalidName,
						"FieldPath field names may not start with '$'. Consider using $getField or $setField.",
						"sort",
					)
				}
			}
		}

		sortField := must.NotFail(sortDoc.Get(sortKey))

		if metadata, ok := sortField.(*types.Document); ok && textScore {
			keyword, err := parseSortMetadata(metadata)
			if err != nil {
				return nil, err
			}
			if keyword == metaTextScore {
				res.Set(sortKey, metadata)
				continue
			}
		}

		sortValue, err := getSortValue(sortKey, sortField)
		if err != nil {
			return nil, err
		}

		_, err = types.NewPathFromString(sortKey)
		if err != nil {
			return nil, err
		}

		res.Set(sortKey, sortValue)
	}

	return res, nil
}

type keyedDocument struct {
	doc *types.Document
	key []any
}

func sortKeyedDocuments(ctx context.Context, rows []keyedDocument, spec *DocumentSort) {
	slices.SortFunc(rows, func(a, b keyedDocument) int {
		if ctx.Err() != nil {
			return 0
		}
		return spec.Compare(a.key, b.key)
	})
}

// GetSortType determines SortType from input sort value.
func GetSortType(key string, value any) (types.SortType, error) {
	sortValue, err := getSortValue(key, value)
	if err != nil {
		return 0, err
	}

	switch sortValue {
	case 1:
		return types.Ascending, nil
	case -1:
		return types.Descending, nil
	default:
		panic("unreachable")
	}
}

// getSortValue validates if the value from sort document is the proper sort field,
// and returns it.
func getSortValue(key string, value any) (int64, error) {
	sortValue, err := handlerparams.GetWholeNumberParam(value)
	if err != nil {
		switch {
		case errors.Is(err, handlerparams.ErrUnexpectedType):
			if _, ok := value.(types.NullType); ok {
				value = "null"
			}

			return 0, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrSortBadValue,
				fmt.Sprintf(`Illegal key in $sort specification: %v: %v`, key, value),
				"$sort",
			)
		case errors.Is(err, handlerparams.ErrNotWholeNumber):
			return 0, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrSortBadOrder,
				"$sort key ordering must be 1 (for ascending) or -1 (for descending)",
				"$sort",
			)
		default:
			return 0, err
		}
	}

	if sortValue != -1 && sortValue != 1 {
		return 0, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrSortBadOrder,
			"$sort key ordering must be 1 (for ascending) or -1 (for descending)",
			"$sort",
		)
	}

	return sortValue, nil
}
