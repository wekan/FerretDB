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

package stages

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/commonpath"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// Lookup represents an equality join or a foreign collection subpipeline.
// The aggregate handler binds the foreign collection before processing.
type Lookup struct {
	foreignPipeline
	localField     string
	foreignField   string
	equality       bool
	bindings       *types.Document
	inherited      *types.Document
	outputPath     types.Path
	readCandidates func(context.Context, *types.Document, *aggregations.LookupSourceStats) ([]*types.Document, error)
	canPushdown    func(string) bool
	matchField     string
	matchFilter    func(*types.Document) *types.Document
}

// newLookup creates a new $lookup stage for an equality join or a subpipeline.
func newLookup(stage *types.Document) (aggregations.Stage, error) {
	return parseLookup(stage, newForeignPipeline)
}

// parseLookup validates options with a caller-provided foreign pipeline compiler.
func parseLookup(stage *types.Document, compile func(string, *types.Array) (foreignPipeline, error)) (aggregations.Stage, error) {
	spec, err := stage.Get("$lookup")
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	specDoc, ok := spec.(*types.Document)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrFailedToParse,
			fmt.Sprintf("the $lookup specification must be an object, got %s", types.FormatAnyValue(spec)),
			"$lookup (stage)",
		)
	}

	for _, key := range specDoc.Keys() {
		switch key {
		case "from", "as", "let", "pipeline", "localField", "foreignField":
		default:
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrFailedToParse,
				"unknown argument to $lookup: "+key,
				"$lookup (stage)",
			)
		}
	}

	if specDoc.Has("pipeline") || specDoc.Has("let") {
		var from string
		if specDoc.Has("from") {
			from, err = getRequiredStringField(specDoc, "from")
			if err != nil {
				return nil, err
			}
			if from == "" {
				return nil, invalidLookupCollection()
			}
		}
		return newPipelineLookup(specDoc, from, compile)
	}

	from, err := getRequiredStringField(specDoc, "from")
	if err != nil {
		return nil, err
	}

	if from == "" {
		return nil, invalidLookupCollection()
	}

	localField, foreignField, err := lookupEqualityFields(specDoc)
	if err != nil {
		return nil, err
	}

	path, err := lookupOutputPath(specDoc)
	if err != nil {
		return nil, err
	}

	return &Lookup{
		foreignPipeline: foreignPipeline{from: from},
		localField:      localField,
		foreignField:    foreignField,
		outputPath:      path,
	}, nil
}

func invalidLookupCollection() error {
	return handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrInvalidNamespace,
		"$lookup from must name a collection", "$lookup (stage)")
}

// lookupEqualityFields parses the field pair shared by equality and pipeline joins.
func lookupEqualityFields(spec *types.Document) (string, string, error) {
	local, err := getRequiredStringField(spec, "localField")
	if err != nil {
		return "", "", err
	}
	foreign, err := getRequiredStringField(spec, "foreignField")
	if err != nil {
		return "", "", err
	}
	if local == "" || foreign == "" {
		return "", "", handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrFailedToParse,
			"$lookup equality fields must be nonempty", "$lookup (stage)")
	}
	return local, foreign, nil
}

// lookupOutputPath parses the destination shared by both forms of lookup.
func lookupOutputPath(spec *types.Document) (types.Path, error) {
	as, err := getRequiredStringField(spec, "as")
	if err != nil {
		return types.Path{}, err
	}
	if as == "" {
		return types.Path{}, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrFailedToParse,
			"$lookup requires a nonempty as field", "$lookup (stage)")
	}
	path, err := types.NewPathFromString(as)
	if err != nil {
		return types.Path{}, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue,
			"$lookup requires a valid as field path", "$lookup (stage)")
	}
	return path, nil
}

// setLookupOutput preserves sibling fields and replaces non-document parents.
func (l *Lookup) setLookupOutput(doc *types.Document, matches *types.Array) {
	setDocumentPathReplacingParents(doc, l.outputPath, matches)
}

func setDocumentPathReplacingParents(doc *types.Document, path types.Path, field any) {
	for _, key := range path.Slice()[:path.Len()-1] {
		value, _ := doc.Get(key)
		child, ok := value.(*types.Document)
		if !ok {
			child = must.NotFail(types.NewDocument())
			doc.Set(key, child)
		}
		doc = child
	}
	doc.Set(path.Suffix(), field)
}

// getRequiredStringField returns the string value of the given field in the $lookup specification,
// returning a MongoDB-compatible error if it is missing or not a string.
func getRequiredStringField(specDoc *types.Document, field string) (string, error) {
	v, err := specDoc.Get(field)
	if err != nil {
		return "", handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrFailedToParse,
			fmt.Sprintf("missing '%s' option to $lookup stage specification", field),
			"$lookup (stage)",
		)
	}

	s, ok := v.(string)
	if !ok {
		return "", handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrFailedToParse,
			fmt.Sprintf("argument '%s' to $lookup stage must be a string, is type %s", field, types.FormatAnyValue(v)),
			"$lookup (stage)",
		)
	}

	return s, nil
}

// From returns the name of the `from` collection to join against.
func (l *Lookup) From() string {
	return l.from
}

// SetFromDocuments injects the pre-fetched documents of the `from` collection.
func (l *Lookup) SetFromDocuments(docs []*types.Document) {
	l.fromDocs = docs
}

// Process implements Stage interface.
func (l *Lookup) Process(ctx context.Context, iter types.DocumentsIterator, closer *iterator.MultiCloser) (types.DocumentsIterator, error) { //nolint:lll // for readability
	return l.ProcessWithStats(ctx, iter, closer, nil)
}

// ProcessWithStats records execution across all invocations of the foreign pipeline.
func (l *Lookup) ProcessWithStats(ctx context.Context, iter types.DocumentsIterator, closer *iterator.MultiCloser, stats *aggregations.StageExecutionStats) (types.DocumentsIterator, error) {
	if l.pipeline != nil {
		return l.processLookupPipeline(ctx, iter, closer, stats), nil
	}

	docs, err := iterator.ConsumeValues(iter)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	foreign := l.fromDocs
	if l.readCandidates != nil && len(docs) != 0 {
		var sourceStats *aggregations.LookupSourceStats
		if stats != nil {
			sourceStats = stats.LookupSource
		}
		foreign, err = l.readCandidates(ctx, l.lookupKeyFilter(docs), sourceStats)
		if err != nil {
			return nil, err
		}
	}
	out := make([]*types.Document, 0, len(docs))

	for _, doc := range docs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		matched := types.MakeArray(0)

		locale := aggregations.ReadCollation(ctx)
		localValue := locale.Key(lookupJoinValue(doc, l.localField))
		for _, fromDoc := range foreign {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if lookupMatches(locale, localValue, fromDoc, l.foreignField) {
				matched.Append(fromDoc.DeepCopy())
			}
		}

		l.setLookupOutput(doc, matched)
		out = append(out, doc)
	}

	resIter := iterator.Values(iterator.ForSlice(out))
	closer.Add(resIter)

	return resIter, nil
}

const maxLookupKeys = 256

func isLookupScalarKey(value any) bool {
	switch value.(type) {
	case string, types.ObjectID, bool:
		return true
	default:
		return false
	}
}

// lookupBatchKey canonicalizes exactly representable numeric keys. The
// original BSON values still decide matches after the candidate read.
func lookupBatchKey(value any) (any, bool) {
	var n float64
	switch v := value.(type) {
	case int32:
		n = float64(v)
	case int64:
		n = float64(v)
	case float64:
		n = v
	case types.Decimal128:
		var err error
		n, err = strconv.ParseFloat(v.String(), 64)
		if err != nil || types.CompareForAggregation(v, n) != types.Equal {
			return nil, false
		}
	default:
		return value, isLookupScalarKey(value)
	}
	if math.IsNaN(n) || math.Abs(n) > types.MaxSafeDouble {
		return nil, false
	}
	if n == math.Trunc(n) {
		return int64(n), true
	}
	return n, true
}

// lookupKeyFilter batches the same one-level keys that valuesMatch compares.
func (l *Lookup) lookupKeyFilter(input []*types.Document) *types.Document {
	return lookupKeyBatch(l.foreignField, len(input), func(i int) any { return lookupJoinValue(input[i], l.localField) })
}

// Fall back to the full source if any key cannot be represented safely.
func lookupKeyBatch(field string, count int, keyAt func(int) any) *types.Document {
	ids := types.MakeArray(min(count, maxLookupKeys))
	seen := make(map[any]struct{})
	add := func(value any) bool {
		value, ok := lookupBatchKey(value)
		if !ok {
			return false
		}
		if _, exists := seen[value]; exists {
			return true
		}
		if len(seen) == maxLookupKeys {
			return false
		}
		seen[value] = struct{}{}
		ids.Append(value)
		return true
	}
	for i := 0; i < count; i++ {
		v := keyAt(i)
		if arr, ok := v.(*types.Array); ok {
			if arr.Len() == 0 {
				return nil
			}
			for j := 0; j < arr.Len(); j++ {
				if !add(must.NotFail(arr.Get(j))) {
					return nil
				}
			}
		} else if !add(v) {
			return nil
		}
	}
	return must.NotFail(types.NewDocument(field, must.NotFail(types.NewDocument("$in", ids))))
}

// lookupPathValues resolves terminal values using local or foreign lookup semantics.
func lookupPathValues(doc *types.Document, field string, foreign bool) []any {
	path, err := types.NewPathFromString(field)
	if err != nil {
		return nil
	}
	if !foreign && !strings.Contains(field, ".") {
		v, err := doc.GetByPath(path)
		if err != nil {
			return nil
		}
		return []any{v}
	}

	mode := commonpath.ArrayIndexOnly
	if foreign {
		mode = commonpath.ArrayIndexAndDocuments
	}
	values, err := commonpath.FindValues(doc, path, &commonpath.FindValuesOpts{
		FindArrayDocuments:       true,
		FindArrayIndex:           true,
		ArrayIndexMode:           mode,
		IncludeMissingAsNull:     foreign,
		IncludeLeafArrayElements: foreign,
	})
	if err != nil {
		return nil
	}
	return values
}

// lookupJoinValue resolves local join keys and uses null when there are no keys.
func lookupJoinValue(doc *types.Document, field string) any {
	values := lookupPathValues(doc, field, false)
	switch len(values) {
	case 0:
		return types.Null
	case 1:
		if array, ok := values[0].(*types.Array); ok && array.Len() == 0 {
			return types.Null
		}
		return values[0]
	}

	// Collect the terminal values as join keys, expanding terminal arrays once.
	keys := types.MakeArray(len(values))
	for _, value := range values {
		if array, ok := value.(*types.Array); ok {
			for i := 0; i < array.Len(); i++ {
				keys.Append(must.NotFail(array.Get(i)))
			}
		} else {
			keys.Append(value)
		}
	}
	if keys.Len() == 0 {
		return types.Null
	}
	return keys
}

// lookupMatches compares local keys to each foreign terminal value.
func lookupMatches(locale aggregations.Collation, local any, foreign *types.Document, field string) bool {
	for _, value := range lookupPathValues(foreign, field, true) {
		if valuesMatch(local, locale.Key(value)) {
			return true
		}
	}
	return false
}

// valuesMatch expands a local array into keys for the foreign equality match.
func valuesMatch(local, foreign any) bool {
	if array, ok := local.(*types.Array); ok {
		for i := 0; i < array.Len(); i++ {
			if types.CompareForAggregation(must.NotFail(array.Get(i)), foreign) == types.Equal {
				return true
			}
		}
		return false
	}
	return types.CompareForAggregation(local, foreign) == types.Equal
}

// check interfaces
var (
	_ aggregations.Stage = (*Lookup)(nil)
)

// EndsSearchScope marks the end of the upstream $$SEARCH_META binding.
func (*Lookup) EndsSearchScope() {}
