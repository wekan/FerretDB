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
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/commonpath"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

const graphLookupLimit = 100 * 1024 * 1024

type graphLookup struct {
	from                                   string
	start                                  any
	connectFrom, connectTo, as, depthField types.Path
	filter                                 *types.Document
	maxDepth                               int64
	allowDiskUse                           bool
	memoryLimit                            int
	open                                   func(context.Context, string) (types.DocumentsIterator, error)
}

func graphLookupError(message string) error {
	return handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue, message, "$graphLookup (stage)")
}

func newGraphLookup(stage *types.Document) (aggregations.Stage, error) {
	spec, err := common.GetRequiredParam[*types.Document](stage, "$graphLookup")
	if err != nil {
		return nil, err
	}
	for _, key := range spec.Keys() {
		switch key {
		case "from", "startWith", "connectFromField", "connectToField", "as", "maxDepth", "depthField", "restrictSearchWithMatch":
		default:
			return nil, graphLookupError(fmt.Sprintf("Unknown $graphLookup option %q", key))
		}
	}
	g := &graphLookup{maxDepth: math.MaxInt64, memoryLimit: graphLookupLimit, allowDiskUse: true}
	g.from, err = common.GetRequiredParam[string](spec, "from")
	if err != nil {
		return nil, err
	}
	if g.from == "" {
		return nil, graphLookupError("from must name a collection")
	}
	g.start, err = spec.Get("startWith")
	if err != nil {
		return nil, graphLookupError("startWith is required")
	}
	for _, field := range []struct {
		name string
		path *types.Path
	}{
		{"connectFromField", &g.connectFrom}, {"connectToField", &g.connectTo}, {"as", &g.as}, {"depthField", &g.depthField},
	} {
		if field.name == "depthField" && !spec.Has(field.name) {
			continue
		}
		name, err := common.GetRequiredParam[string](spec, field.name)
		if err != nil {
			return nil, err
		}
		path, err := types.NewPathFromString(name)
		if err != nil || name == "" || strings.HasPrefix(name, "$") {
			return nil, graphLookupError(fmt.Sprintf("%s must be a valid field path", field.name))
		}
		*field.path = path
	}
	if spec.Has("maxDepth") {
		value, _ := spec.Get("maxDepth")
		g.maxDepth, err = graphLookupDepth(value)
		if err != nil {
			return nil, err
		}
	}
	if spec.Has("restrictSearchWithMatch") {
		g.filter, err = common.GetRequiredParam[*types.Document](spec, "restrictSearchWithMatch")
		if err != nil {
			return nil, handlererrors.NewCommandErrorMsg(40185, "restrictSearchWithMatch must be an object")
		}
		if err := common.ValidateMatchFilter(g.filter); err != nil {
			return nil, fmt.Errorf("Failed to parse 'restrictSearchWithMatch' option to $graphLookup: %w", err)
		}
		if err := common.ValidateGraphLookupFilter(g.filter); err != nil {
			return nil, fmt.Errorf("Failed to parse 'restrictSearchWithMatch' option to $graphLookup: %w", err)
		}
	}
	return g, nil
}

func graphLookupDepth(value any) (int64, error) {
	if !windowStatisticsNumeric(value) {
		return 0, handlererrors.NewCommandErrorMsg(40100, "$graphLookup maxDepth must be numeric")
	}
	var depth int64
	var err error
	if decimal, ok := value.(types.Decimal128); ok {
		number, parseErr := operators.DecimalOperand(decimal)
		if parseErr != nil {
			return 0, parseErr
		}
		depth, err = number.Int64()
	} else {
		depth, err = handlerparams.GetWholeNumberParam(value)
	}
	if err != nil {
		return 0, handlererrors.NewCommandErrorMsg(40102, "$graphLookup maxDepth must be a non-negative integer representable as a long long")
	}
	if depth < 0 {
		return 0, handlererrors.NewCommandErrorMsg(40101, "$graphLookup maxDepth requires a non-negative argument")
	}
	return depth, nil
}

// BindAggregationSources attaches database readers and disk-use policy to stages, including sub-pipelines.
func BindAggregationSources(stages []aggregations.Stage, allowDiskUse bool, open func(context.Context, string) (types.DocumentsIterator, error)) {
	for _, stage := range stages {
		switch s := stage.(type) {
		case *sort:
			s.disk.allowDiskUse = allowDiskUse
		case *VectorSearch:
			s.disk.allowDiskUse = allowDiskUse
		case *sample:
			s.disk.allowDiskUse = allowDiskUse
		case *geoNear:
			s.disk.allowDiskUse = allowDiskUse
		case *textSearch:
			s.open = open
			s.disk.allowDiskUse = allowDiskUse
		case *rankFusion:
			s.disk.allowDiskUse = allowDiskUse
			for _, branch := range s.branches {
				BindAggregationSources(branch.pipeline, allowDiskUse, open)
			}
		case *scoreFusion:
			s.disk.allowDiskUse = allowDiskUse
			for _, branch := range s.branches {
				BindAggregationSources(branch.pipeline, allowDiskUse, open)
			}
		case *graphLookup:
			s.open = open
			s.allowDiskUse = allowDiskUse
		case *Lookup:
			s.graphSource = open
			s.allowDiskUse = allowDiskUse
		case *facet:
			for _, field := range s.fields {
				BindAggregationSources(field.stages, allowDiskUse, open)
			}
		case *UnionWith:
			if s.inline != nil {
				s.inline.graphSource = open
				s.inline.allowDiskUse = allowDiskUse
			}
			BindAggregationSources(s.pipeline, allowDiskUse, open)
		}
	}
}

type graphVertex struct {
	doc  *types.Document
	size int
}

type graphIndexEntry struct {
	key    any
	vertex int
}

type graphIndex struct {
	vertices []graphVertex
	entries  []graphIndexEntry
	disk     *graphDiskIndex
}

func (g *graphLookup) Process(ctx context.Context, iter types.DocumentsIterator, closer *iterator.MultiCloser) (types.DocumentsIterator, error) {
	if g.open == nil {
		return nil, graphLookupError("No foreign collection source for $graphLookup")
	}
	var index *graphIndex
	result := iterator.ForFunc(func() (struct{}, *types.Document, error) {
		key, doc, err := iter.Next()
		if err != nil {
			return key, nil, err
		}
		if index == nil {
			index, err = g.readGraph(ctx)
			if err != nil {
				return key, nil, err
			}
		}
		out, err := g.walk(ctx, index, doc)
		return key, out, err
	})
	closer.Add(result, iterator.CloserFunc(func() {
		if index != nil && index.disk != nil {
			index.disk.Close()
		}
	}))
	return result, nil
}

func (g *graphLookup) readGraph(ctx context.Context) (_ *graphIndex, resultErr error) {
	iter, err := g.open(ctx, g.from)
	if err != nil {
		return nil, err
	}
	defer iter.Close()

	locale := aggregations.ReadCollation(ctx)
	filter := g.filter
	if filter != nil && locale != nil {
		filter = locale.Key(filter).(*types.Document)
	}
	index := new(graphIndex)
	defer func() {
		if resultErr != nil && index.disk != nil {
			index.disk.Close()
		}
	}()
	size := 0
	position := 0
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		_, doc, err := iter.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			break
		}
		if err != nil {
			return nil, err
		}
		if filter != nil {
			matches, err := common.FilterDocumentContext(ctx, locale.Key(doc).(*types.Document), filter)
			if err != nil {
				return nil, err
			}
			if !matches {
				continue
			}
		}
		keys, err := graphPathValues(doc, g.connectTo, true)
		if err != nil {
			return nil, err
		}
		if len(keys) == 0 {
			continue
		}
		docSize, err := graphDocumentSize(doc)
		if err != nil {
			return nil, err
		}
		if locale != nil {
			// Keep the original vertex for output, outgoing paths and regex matching.
			comparisonKeys := make([]any, len(keys))
			for i, key := range keys {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				comparisonKeys[i] = locale.Key(key)
				if index.disk == nil {
					keySize, err := graphDocumentSize(must.NotFail(types.NewDocument("key", comparisonKeys[i])))
					if err != nil {
						return nil, err
					}
					size += keySize
				}
			}
			keys = comparisonKeys
		}
		if index.disk == nil {
			size += docSize + 64 + 32*len(keys)
			for _, key := range keys {
				if array, ok := key.(*types.Array); ok {
					size += 32 * array.Len()
				}
			}
			if size > g.memoryLimit {
				if !g.allowDiskUse {
					return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrQueryExceededMemoryLimitNoDiskUseAllowed,
						"$graphLookup exceeded the 100 MiB memory limit and disk use is disabled", "$graphLookup")
				}
				index.disk, err = spillGraph(ctx, index)
				if err != nil {
					return nil, err
				}
				index.vertices, index.entries = nil, nil
			}
		}

		if index.disk != nil {
			if err := index.disk.addVertex(ctx, position, doc); err != nil {
				return nil, err
			}
		} else {
			index.vertices = append(index.vertices, graphVertex{doc, docSize})
		}
		for _, key := range keys {
			if err := index.addEntry(ctx, position, key); err != nil {
				return nil, err
			}

		}
		position++
	}
	if index.disk != nil {
		return index, nil
	}
	slices.SortFunc(index.entries, func(a, b graphIndexEntry) int {
		return int(types.CompareForAggregation(a.key, b.key))
	})
	return index, nil
}

func (index *graphIndex) addEntry(ctx context.Context, position int, key any) error {
	if index.disk != nil {
		return index.disk.writeEntry(ctx, index.disk.vertex, key)
	}
	index.entries = append(index.entries, graphIndexEntry{key, position})
	return nil
}

func (g *graphLookup) walk(ctx context.Context, index *graphIndex, input *types.Document) (*types.Document, error) {
	locale := aggregations.ReadCollation(ctx)
	start, err := operators.EvaluateExpressionPreservingMissingContext(ctx, g.start, input)
	if err != nil {
		return nil, err
	}
	var frontier []any
	if start != nil {
		frontier = appendGraphValues(frontier, start)
	}

	visited := make(map[int]struct{})
	searched := make(map[int]struct{})
	searchedRegex := make(map[types.Regex]struct{})
	results := types.MakeArray(0)
	size := 5
	for depth := int64(0); len(frontier) != 0; depth++ {
		var next []any
		visit := func(position int, vertex graphVertex) error {
			if _, seen := visited[position]; seen {
				return nil
			}
			visited[position] = struct{}{}
			doc, docSize := vertex.doc, vertex.size
			if g.depthField.Len() != 0 {
				doc = doc.DeepCopy()
				if err := doc.SetByPath(g.depthField, depth); err != nil {
					return graphLookupError(err.Error())
				}
				var err error
				if docSize, err = graphDocumentSize(doc); err != nil {
					return err
				}
			}
			size += docSize + len(strconv.Itoa(results.Len())) + 2
			if size > types.MaxDocumentLen {
				return graphLookupError("$graphLookup results exceed the BSON document size limit")
			}
			results.Append(doc)

			if depth < g.maxDepth {
				values, err := graphPathValues(doc, g.connectFrom, false)
				if err != nil {
					return err
				}
				for _, value := range values {
					next = appendGraphValues(next, value)
				}
			}
			return nil
		}
		for _, key := range frontier {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if re, ok := key.(types.Regex); ok {
				if _, seen := searchedRegex[re]; seen {
					continue
				}
				searchedRegex[re] = struct{}{}
				if err := g.visitRegex(ctx, index, re, visit); err != nil {
					return nil, err
				}
				continue
			}
			key = locale.Key(key)
			if index.disk != nil {
				if err := index.disk.visitKey(ctx, key, visit); err != nil {
					return nil, err
				}
				continue
			}
			first, found := slices.BinarySearchFunc(index.entries, key, func(entry graphIndexEntry, key any) int {
				return int(types.CompareForAggregation(entry.key, key))
			})
			if !found {
				continue
			}
			if _, seen := searched[first]; seen {
				continue
			}
			searched[first] = struct{}{}
			for _, entry := range index.entries[first:] {
				if types.CompareForAggregation(entry.key, key) != types.Equal {
					break
				}
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				if err := visit(entry.vertex, index.vertices[entry.vertex]); err != nil {
					return nil, err
				}
			}
		}
		frontier = next
	}

	out := input.DeepCopy()
	if err := out.SetByPath(g.as, results); err != nil {
		return nil, graphLookupError(err.Error())
	}
	outSize, err := graphDocumentSize(out)
	if err != nil {
		return nil, err
	}
	if outSize > types.MaxDocumentLen {
		return nil, graphLookupError("$graphLookup output exceeds the BSON document size limit")
	}
	return out, nil
}

func (g *graphLookup) visitRegex(ctx context.Context, index *graphIndex, regex types.Regex, visit func(int, graphVertex) error) error {
	query := must.NotFail(types.NewDocument("key", regex))
	match := func(position int, vertex graphVertex) error {
		keys, err := graphPathValues(vertex.doc, g.connectTo, true)
		if err != nil {
			return err
		}
		for _, key := range keys {
			switch key.(type) {
			case string, types.Regex:
				matches, err := common.FilterDocument(must.NotFail(types.NewDocument("key", key)), query)
				if err != nil {
					return err
				}
				if matches {
					return visit(position, vertex)
				}
			}
		}
		return nil
	}
	if index.disk != nil {
		return index.disk.visitAll(ctx, match)
	}
	for position, vertex := range index.vertices {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := match(position, vertex); err != nil {
			return err
		}
	}
	return nil
}

func graphDocumentSize(doc *types.Document) (int, error) {
	encoded, err := bson.FromDocument(doc)
	if err != nil {
		return 0, err
	}
	raw, err := encoded.Encode()
	return len(raw), err
}

// The foreign path is a query predicate. The outgoing path is a traversal
// expression and only follows a canonical numeric segment as an array index.
func graphPathValues(doc *types.Document, path types.Path, foreign bool) ([]any, error) {
	mode := commonpath.ArrayIndexOnly
	if foreign {
		mode = commonpath.ArrayIndexAndDocuments
	}
	return commonpath.FindValues(doc, path, &commonpath.FindValuesOpts{
		FindArrayDocuments:       true,
		FindArrayIndex:           true,
		ArrayIndexMode:           mode,
		IncludeLeafArrayElements: foreign,
	})
}

func appendGraphValues(values []any, value any) []any {
	if array, ok := value.(*types.Array); ok {
		for i := 0; i < array.Len(); i++ {
			element, _ := array.Get(i)
			values = append(values, element)
		}
		return values
	}
	return append(values, value)
}

var _ aggregations.Stage = (*graphLookup)(nil)
