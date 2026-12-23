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
	"strings"
	"time"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators/accumulators"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// foreignPipeline is a prepared collection source and scoped aggregation pipeline.
type foreignPipeline struct {
	from              string
	pipeline          []any
	nested            []foreignPipelineChild
	fromDocs          []*types.Document
	documents         any
	listIndexes       func(context.Context, string) (*backends.ListIndexesResult, error)
	graphSource       func(context.Context, string) (types.DocumentsIterator, error)
	allowDiskUse      bool
	unionReader       foreignCollectionReader
	bindUnionChildren func(context.Context, []aggregations.StageExecutionStats) error
}

type foreignPipelineChild struct {
	lookup *Lookup
	union  *foreignPipeline
	facet  *facet
}

func (c foreignPipelineChild) source() *foreignPipeline {
	if c.lookup != nil {
		return &c.lookup.foreignPipeline
	}
	return c.union
}

func lookupPipelineError(message string) error {
	return handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrNotImplemented, message, "$lookup (stage)")
}

func newPipelineLookup(spec *types.Document, from string, compile func(string, *types.Array) (foreignPipeline, error)) (*Lookup, error) {
	raw, err := common.GetOptionalParam(spec, "pipeline", (*types.Array)(nil))
	if err != nil {
		return nil, err
	}
	if raw == nil {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrFailedToParse, "missing 'pipeline' option to $lookup stage specification", "$lookup (stage)")
	}
	if err := rejectForeignWrites(raw, "$lookup", 51047); err != nil {
		return nil, err
	}
	foreign, err := compile(from, raw)
	if err != nil {
		return nil, err
	}

	var bindings *types.Document
	if spec.Has("let") {
		bindings, err = common.GetRequiredParam[*types.Document](spec, "let")
		if err != nil {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrFailedToParse, "'let' option to $lookup must be an object", "$lookup (stage)")
		}
	}
	path, err := lookupOutputPath(spec)
	if err != nil {
		return nil, err
	}
	lookup := &Lookup{foreignPipeline: foreign, outputPath: path, bindings: bindings}
	if spec.Has("localField") || spec.Has("foreignField") {
		lookup.localField, lookup.foreignField, err = lookupEqualityFields(spec)
		if err != nil {
			return nil, err
		}
		lookup.equality = true
	}
	if from != "" {
		lookup.matchField, lookup.matchFilter = lookupLeadingFilter(foreign.pipeline)
	}
	return lookup, nil
}

// lookupNumericRange accepts literal query comparisons only. Expression
// comparisons use BSON type ordering instead of query type bracketing.
func lookupNumericRange(op *types.Document) bool {
	if op.Len() == 0 {
		return false
	}
	for _, k := range op.Keys() {
		switch k {
		case "$gt", "$gte", "$lt", "$lte":
		default:
			return false
		}
		switch n := must.NotFail(op.Get(k)).(type) {
		case int32, int64:
		case float64:
			if math.IsInf(n, 0) || math.IsNaN(n) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// lookupLeadingFilter recognizes a leading equality, numeric range or literal $in predicate on a
// foreign field. The original match still validates and compares documents.
func lookupLeadingFilter(pipeline []any) (string, func(*types.Document) *types.Document) {
	if len(pipeline) == 0 {
		return "", nil
	}
	stage := pipeline[0].(*types.Document)
	raw, _ := stage.Get("$match")
	match, ok := raw.(*types.Document)
	if !ok || match.Len() != 1 {
		return "", nil
	}
	field := match.Command()
	if field != "$expr" {
		if !lookupFieldCanPushDown(field) {
			return "", nil
		}
		value := must.NotFail(match.Get(field))
		if op, ok := value.(*types.Document); ok {
			// The special oplog ts range scan assumes scalar timestamps.
			if field != "ts" && !strings.Contains(field, ".") && lookupNumericRange(op) {
				return field, func(*types.Document) *types.Document { return match }
			}
			if op.Len() != 1 {
				return "", nil
			}
			if raw, err := op.Get("$in"); err == nil {
				keys, ok := raw.(*types.Array)
				if !ok || keys.Len() == 0 || keys.Len() > maxLookupKeys {
					return "", nil
				}
				for i := 0; i < keys.Len(); i++ {
					if !isLookupScalarKey(must.NotFail(keys.Get(i))) {
						return "", nil
					}
				}
				return field, func(*types.Document) *types.Document { return match }
			}
			value, _ = op.Get("$eq")
		}
		if isLookupScalarKey(value) {
			return field, func(*types.Document) *types.Document { return must.NotFail(types.NewDocument(field, value)) }
		}
		return "", nil
	}

	raw = must.NotFail(match.Get("$expr"))
	expr, ok := raw.(*types.Document)
	if !ok || expr.Len() != 1 {
		return "", nil
	}
	op := expr.Command()
	switch op {
	case "$eq", "$gt", "$gte", "$lt", "$lte":
	default:
		return "", nil
	}
	raw, _ = expr.Get(op)
	args, ok := raw.(*types.Array)
	if !ok || args.Len() != 2 {
		return "", nil
	}
	left, right := must.NotFail(args.Get(0)), must.NotFail(args.Get(1))
	field = lookupFieldReference(left)
	if field == "" {
		field = lookupFieldReference(right)
		right = left
		switch op {
		case "$gt":
			op = "$lt"
		case "$gte":
			op = "$lte"
		case "$lt":
			op = "$gt"
		case "$lte":
			op = "$gte"
		}
	}
	if field == "" {
		return "", nil
	}
	if op != "$eq" {
		ref, ok := right.(string)
		if !ok || !strings.HasPrefix(ref, "$$") || strings.Contains(field, ".") {
			return "", nil
		}
		return field, func(vars *types.Document) *types.Document {
			value, err := operators.EvaluateWithoutInput(ref, vars)
			if err != nil || value == nil {
				return nil
			}
			if _, _, ok := types.NumericInt64Ceiling(value); !ok {
				return nil
			}
			args := must.NotFail(types.NewArray("$"+field, value))
			return must.NotFail(types.NewDocument("$expr", must.NotFail(types.NewDocument(op, args))))
		}
	}
	if ref, ok := right.(string); ok && strings.HasPrefix(ref, "$$") {
		return field, func(vars *types.Document) *types.Document {
			value, _ := operators.EvaluateWithoutInput(ref, vars)
			if !isLookupScalarKey(value) {
				return nil
			}
			return must.NotFail(types.NewDocument(field, value))
		}
	}
	if literal, ok := right.(*types.Document); ok && literal.Len() == 1 {
		if literal.Has("$literal") || literal.Has("$const") {
			value := must.NotFail(literal.Get(literal.Command()))
			if isLookupScalarKey(value) {
				return field, func(*types.Document) *types.Document { return must.NotFail(types.NewDocument(field, value)) }
			}
		}
	}
	if text, ok := right.(string); ok && strings.HasPrefix(text, "$") {
		return "", nil
	}
	if isLookupScalarKey(right) {
		return field, func(*types.Document) *types.Document { return must.NotFail(types.NewDocument(field, right)) }
	}
	return "", nil
}

func lookupFieldReference(operand any) string {
	path, ok := operand.(string)
	if !ok {
		return ""
	}
	field, ok := strings.CutPrefix(path, "$")
	if !ok || !lookupFieldCanPushDown(field) {
		return ""
	}
	return field
}

func lookupFieldCanPushDown(field string) bool {
	if strings.ContainsAny(field, "\x00$") {
		return false
	}
	path, err := types.NewPathFromString(field)
	if err != nil {
		return false
	}
	// A numeric component can resolve as both an array index and an object
	// field. A backend JSON path cannot be assumed to include both.
	for _, segment := range path.Slice()[1:] {
		if strings.Trim(segment, "0123456789") == "" {
			return false
		}
	}
	return true
}

func newForeignPipeline(from string, raw *types.Array) (foreignPipeline, error) {
	pipeline := make([]any, raw.Len())
	for i := range pipeline {
		pipeline[i] = must.NotFail(raw.Get(i))
	}
	source, err := foreignPipelineSource(from, pipeline)
	if err != nil {
		return foreignPipeline{}, err
	}
	if source != nil {
		pipeline = pipeline[1:]
	}
	return compileForeignPipeline(from, pipeline, source)
}

func compileForeignPipeline(from string, pipeline []any, source any) (foreignPipeline, error) {
	nested := make([]foreignPipelineChild, len(pipeline))
	for i, value := range pipeline {
		stage, ok := value.(*types.Document)
		if !ok || stage.Len() != 1 {
			return foreignPipeline{}, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrStageInvalid,
				"$lookup pipeline stages must contain exactly one field", "$lookup (stage)")
		}
		switch stage.Command() {
		case "$geoNear":
			if _, err := common.GetRequiredParam[*types.Document](stage, "$geoNear"); err != nil {
				return foreignPipeline{}, err
			}
		case "$lookup":
			child, err := newLookup(stage)
			if err != nil {
				return foreignPipeline{}, err
			}
			nested[i].lookup = child.(*Lookup)
		case "$unionWith":
			child, err := newForeignUnion(must.NotFail(stage.Get("$unionWith")))
			if err != nil {
				return foreignPipeline{}, err
			}
			nested[i].union = &child
		case "$facet":
			child, err := parseFacet(stage, func(name string, branch []any) (facetField, error) {
				compiled, err := compileForeignPipeline("", branch, nil)
				return facetField{name: name, scoped: &compiled}, err
			})
			if err != nil {
				return foreignPipeline{}, err
			}
			nested[i].facet = child
		case "$graphLookup":
			if _, err := newGraphLookup(stage); err != nil {
				return foreignPipeline{}, err
			}
		case "$match", "$limit", "$skip", "$sort", "$score", "$project", "$addFields", "$set", "$unset", "$group", "$count",
			"$unwind", "$replaceRoot", "$replaceWith", "$sample", "$sortByCount", "$fill", "$densify", "$setWindowFields":
		default:
			return foreignPipeline{}, lookupPipelineError(fmt.Sprintf("Stage %s is unavailable in a $lookup pipeline", stage.Command()))
		}
	}
	return foreignPipeline{from: from, documents: source, pipeline: pipeline, nested: nested}, nil
}

// rejectForeignWrites validates direct children before compiling their pipeline.
func rejectForeignWrites(pipeline *types.Array, parent string, code handlererrors.ErrorCode) error {
	for i := 0; i < pipeline.Len(); i++ {
		stage, ok := must.NotFail(pipeline.Get(i)).(*types.Document)
		if !ok || stage.Len() != 1 {
			continue
		}
		switch name := stage.Command(); name {
		case "$merge", "$out":
			return handlererrors.NewCommandErrorMsgWithArgument(code,
				fmt.Sprintf("%s is not allowed within a %s's sub-pipeline", name, parent), parent+" (stage)")
		}
	}
	return nil
}

// foreignPipelineSource checks whether the pipeline has a valid foreign source.
func foreignPipelineSource(from string, pipeline []any) (any, error) {
	if from == "" {
		var first *types.Document
		if len(pipeline) != 0 {
			first, _ = pipeline[0].(*types.Document)
		}
		if first == nil || !first.Has("$documents") {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrFailedToParse,
				"A foreign pipeline without a collection must start with $documents")
		}
	}
	return CollectionlessSource(pipeline, from == "")
}

func newForeignUnion(value any) (foreignPipeline, error) {
	from, pipeline, err := parseUnionOptions(value)
	if err != nil {
		return foreignPipeline{}, err
	}
	if pipeline == nil {
		return foreignPipeline{from: from}, nil
	}
	return newForeignPipeline(from, pipeline)
}

func (l *Lookup) processLookupPipeline(ctx context.Context, input types.DocumentsIterator, closer *iterator.MultiCloser, stats *aggregations.StageExecutionStats) types.DocumentsIterator {
	pipelineStats, sourceStats := l.executionStats(stats)
	result := iterator.ForFunc(func() (struct{}, *types.Document, error) {
		key, doc, err := input.Next()
		if err != nil {
			return key, nil, err
		}

		var lookupStats *aggregations.LookupSourceStats
		if stats != nil {
			lookupStats = stats.LookupSource
		}
		matches, err := l.runLookupPipeline(ctx, doc, pipelineStats, sourceStats, lookupStats)
		if err != nil {
			return key, nil, err
		}
		array := types.MakeArray(len(matches))
		for _, match := range matches {
			array.Append(match)
		}
		output := doc.DeepCopy()
		l.setLookupOutput(output, array)
		return key, output, nil
	})
	closer.Add(result)
	return result
}

func (l *Lookup) runLookupPipeline(ctx context.Context, doc *types.Document, stats []aggregations.StageExecutionStats, sourceStats *aggregations.StageExecutionStats, lookupStats *aggregations.LookupSourceStats) ([]*types.Document, error) {
	vars, err := operators.LookupBindings(ctx, l.bindings, l.inherited, doc)
	if err != nil {
		return nil, err
	}

	locale := aggregations.ReadCollation(ctx)
	localValue := locale.Key(lookupJoinValue(doc, l.localField))
	matchesEquality := func(foreign *types.Document) bool {
		return lookupMatches(locale, localValue, foreign, l.foreignField)
	}
	start := time.Now()
	var source []*types.Document
	if l.readCandidates == nil {
		source, err = l.readSource(ctx, vars)
	} else {
		var filter *types.Document
		if l.equality && l.canPushdown(l.foreignField) {
			if isLookupScalarKey(localValue) {
				filter = must.NotFail(types.NewDocument(l.foreignField, localValue))
			} else {
				filter = lookupKeyBatch(l.foreignField, 1, func(int) any { return localValue })
			}
		}
		if filter == nil && l.matchFilter != nil && l.canPushdown(l.matchField) {
			filter = l.matchFilter(vars)
		}
		source, err = l.readCandidates(ctx, filter, lookupStats)
	}
	if err != nil {
		return nil, err
	}
	docs := make([]*types.Document, 0, len(source))
	for _, foreign := range source {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !l.equality || matchesEquality(foreign) {
			docs = append(docs, foreign.DeepCopy())
		}
	}
	if sourceStats != nil {
		sourceStats.Elapsed += time.Since(start)
	}
	return l.run(ctx, docs, vars, stats, sourceStats)
}

func (p *foreignPipeline) readSource(ctx context.Context, vars *types.Document) ([]*types.Document, error) {
	if p.documents != nil {
		return EvaluateDocuments(ctx, p.documents, vars)
	}
	return p.fromDocs, nil
}

func (p *foreignPipeline) runUnion(ctx context.Context, closer *iterator.MultiCloser, vars *types.Document, stats *aggregations.StageExecutionStats) (types.DocumentsIterator, error) {
	pipelineStats, sourceStats := p.executionStats(stats)
	if p.bindUnionChildren != nil {
		if err := p.bindUnionChildren(ctx, pipelineStats); err != nil {
			return nil, err
		}
	}

	var iter types.DocumentsIterator
	if p.unionReader != nil {
		result, err := p.unionReader(ctx, p.from, nil, nil)
		if err != nil {
			return nil, err
		}
		iter = result.Iter
	} else {
		start := time.Now()
		source, err := p.readSource(ctx, vars)
		if err != nil {
			return nil, err
		}
		i := 0
		iter = iterator.ForFunc(func() (struct{}, *types.Document, error) {
			if i >= len(source) {
				return struct{}{}, nil, iterator.ErrIteratorDone
			}
			doc := source[i].DeepCopy()
			i++
			return struct{}{}, doc, nil
		})
		if sourceStats != nil {
			sourceStats.Elapsed += time.Since(start)
			iter = sourceStats.MeasureOutput(iter)
		}
	}
	closer.Add(iter)
	return p.process(ctx, iter, closer, vars, pipelineStats)
}

// executionStats keeps the same counters across repeated foreign pipeline invocations.
func (p *foreignPipeline) executionStats(stats *aggregations.StageExecutionStats) ([]aggregations.StageExecutionStats, *aggregations.StageExecutionStats) {
	if stats == nil || (p.documents == nil && len(p.pipeline) == 0) {
		return nil, nil
	}
	if stats.Pipeline == nil {
		size := len(p.pipeline)
		if p.documents != nil {
			size++
		}
		stats.Pipeline = make([]aggregations.StageExecutionStats, size)
	}
	if p.documents != nil {
		return stats.Pipeline[1:], &stats.Pipeline[0]
	}
	return stats.Pipeline, nil
}

func (p *foreignPipeline) run(ctx context.Context, docs []*types.Document, vars *types.Document, stats []aggregations.StageExecutionStats, sourceStats *aggregations.StageExecutionStats) ([]*types.Document, error) {
	closer := iterator.NewMultiCloser()
	defer closer.Close()
	var iter types.DocumentsIterator = iterator.Values(iterator.ForSlice(docs))
	closer.Add(iter)
	if sourceStats != nil {
		iter = sourceStats.MeasureOutput(iter)
	}
	out, err := p.process(ctx, iter, closer, vars, stats)
	if err != nil {
		return nil, err
	}
	return iterator.ConsumeValues(out)
}

// process executes scoped stages over input supplied by the source or a facet.
func (p *foreignPipeline) process(ctx context.Context, iter types.DocumentsIterator, closer *iterator.MultiCloser, vars *types.Document, stats []aggregations.StageExecutionStats) (types.DocumentsIterator, error) {
	pipeline := p.pipeline
	if p.documents == nil && len(pipeline) > 0 && pipeline[0].(*types.Document).Has("$geoNear") {
		pipeline = append([]any(nil), pipeline...)
		if err := ResolveGeoNearConstants(ctx, pipeline[:1], vars); err != nil {
			return nil, err
		}
	}

	for i, value := range pipeline {
		spec := value.(*types.Document)
		if err := ValidateGeoNearPosition(spec, i == 0 && p.documents == nil); err != nil {
			return nil, err
		}
		var stageStats []aggregations.StageExecutionStats
		if stats != nil {
			stageStats = stats[i : i+1]
		}
		child := p.nested[i]
		if child.union != nil {
			start := time.Now()
			var unionStats *aggregations.StageExecutionStats
			if stageStats != nil {
				unionStats = &stageStats[0]
			}
			iter = unionDocuments(ctx, iter, closer, unionStats, func(branch *iterator.MultiCloser) (types.DocumentsIterator, error) {
				union := *child.union
				union.graphSource = p.graphSource
				union.allowDiskUse = p.allowDiskUse
				return union.runUnion(ctx, branch, vars, unionStats)
			})
			if unionStats != nil {
				unionStats.Elapsed += time.Since(start)
				iter = unionStats.MeasureOutput(iter)
			}
			continue
		}

		var stage aggregations.Stage
		switch {
		case child.facet != nil:
			scoped := *child.facet
			scoped.scope = p
			scoped.vars = vars
			stage = &scoped
		case child.lookup != nil:
			scoped := *child.lookup
			scoped.inherited = vars
			scoped.graphSource = p.graphSource
			scoped.allowDiskUse = p.allowDiskUse
			stage = &scoped
		default:
			spec, err := BindStageExpressions(ctx, spec, vars)
			if err != nil {
				return nil, err
			}
			folded, err := bindPipelineStage(ctx, spec, func(value any) (any, error) { return operators.FoldPipelineExpressionContext(ctx, value) }, pipelineBindOptions{foldConstants: true})
			if err != nil {
				return nil, pipelineOptimizationError(err)
			}
			spec = folded.(*types.Document)
			stage, err = NewStageContext(ctx, spec)
			if err != nil {
				return nil, err
			}
		}

		switch s := stage.(type) {
		case *match:
			if i == 0 && p.from != "" && p.documents == nil && p.listIndexes != nil {
				if err := s.bindIndex(ctx, p.from, p.listIndexes); err != nil {
					return nil, err
				}
			}
		case *sort:
			s.disk.allowDiskUse = p.allowDiskUse
		case *VectorSearch:
			s.disk.allowDiskUse = p.allowDiskUse
		case *sample:
			s.disk.allowDiskUse = p.allowDiskUse
		case *geoNear:
			s.disk.allowDiskUse = p.allowDiskUse
			var indexes []backends.IndexInfo
			if p.listIndexes != nil {
				result, err := p.listIndexes(ctx, p.from)
				if err != nil {
					return nil, err
				}
				indexes = result.Indexes
			}
			if err := s.selectIndex(ctx, indexes, vars); err != nil {
				return nil, err
			}
		case *textSearch:
			s.disk.allowDiskUse = p.allowDiskUse
		case *graphLookup:
			s.open = p.graphSource
			s.allowDiskUse = p.allowDiskUse
		}

		var err error
		iter, err = aggregations.ProcessPipelineWithStats(ctx, iter, closer, []aggregations.Stage{stage}, stageStats)
		if err != nil {
			return nil, err
		}
	}
	return iter, nil
}

// BindStageExpressions rewrites only slots that use aggregation expressions.
func BindStageExpressions(ctx context.Context, stage, vars *types.Document) (*types.Document, error) {
	return bindStageExpressions(ctx, stage, func(value any) (any, error) {
		return operators.BindLookupExpressionContext(ctx, value, vars)
	}, true, pipelineBindOptions{})
}

type expressionBinder func(any) (any, error)

func bindStageExpressions(ctx context.Context, stage *types.Document, bind expressionBinder, lookupScope bool, options pipelineBindOptions) (*types.Document, error) {
	foldConstants := options.foldConstants
	name := stage.Command()
	spec := must.NotFail(stage.Get(name))
	var bound any
	var err error
	switch name {
	case "$match":
		filter, ok := spec.(*types.Document)
		if !ok {
			return stage, nil
		}
		bound, err = bindQueryExpressions(filter, bind)

	case "$redact":
		spec, err = bindRedactVariables(ctx, spec)
		if err != nil {
			return nil, err
		}
		bound, err = bind(spec)

	case "$replaceWith", "$sortByCount":
		bound, err = bind(spec)

	case "$project", "$addFields", "$set", "$group", "$replaceRoot":
		fields, ok := spec.(*types.Document)
		if !ok {
			return stage, nil
		}
		pairs := make([]any, 0, 2*fields.Len())
		iter := fields.Iterator()
		defer iter.Close()
		for {
			key, expr, err := iter.Next()
			if errors.Is(err, iterator.ErrIteratorDone) {
				break
			}
			if err != nil {
				return nil, err
			}
			switch {
			case name == "$group" && key != "_id":
				expr, err = bindAccumulatorOperand(ctx, name, expr, bind, foldConstants)
			case name != "$replaceRoot" || key == "newRoot":
				expr, err = bind(expr)
			}
			if err != nil {
				return nil, err
			}
			pairs = append(pairs, key, expr)
		}
		bound, err = types.NewDocument(pairs...)

	case "$score":
		fields, ok := spec.(*types.Document)
		if !ok {
			return stage, nil
		}
		replacement := fields.DeepCopy()
		err = bindExpressionFields(replacement, bind, "score")
		bound = replacement

	case "$graphLookup":
		fields, ok := spec.(*types.Document)
		if !ok {
			return stage, nil
		}
		replacement := fields.DeepCopy()
		err = bindExpressionFields(replacement, bind, "startWith")
		bound = replacement

	case "$fill", "$setWindowFields":
		fields, ok := spec.(*types.Document)
		if !ok {
			return stage, nil
		}
		bound, err = bindPartitionedStage(ctx, fields, bind, name == "$fill", lookupScope, options)

	default:
		return stage, nil
	}
	if err != nil {
		return nil, err
	}
	return types.NewDocument(name, bound)
}

func isArraySelection(name string) bool {
	return name == "$firstN" || name == "$lastN" || name == "$minN" || name == "$maxN"
}

func isRankSelection(name string) bool {
	return name == "$top" || name == "$bottom" || name == "$topN" || name == "$bottomN"
}

// Group and bucket initializers fold before inputs. Automatic buckets
// reject dynamic counts immediately, but defer numeric checks until execution.
func foldGroupSelection(ctx context.Context, stage string, doc *types.Document) (any, error) {
	name := doc.Command()
	// Leave malformed specifications to the stage parser so syntax errors
	// do not acquire a pipeline optimization error prefix.
	if _, err := accumulators.NewAccumulatorContext(ctx, "$group", "result", doc); err != nil {
		return doc, nil
	}
	// Group selections use the last occurrence after syntax validation.
	options := must.NotFail(doc.Get(name)).(*types.Document).Map()
	spec := types.MakeDocument(len(options))
	if pattern := options["sortBy"]; pattern != nil {
		spec.Set("sortBy", pattern)
	}
	key := "input"
	if isRankSelection(name) {
		key = "output"
	}
	n := options["n"]
	var constant bool
	var err error
	if n != nil {
		n, constant, err = operators.FoldConstantExpressionContext(ctx, n)
		if err != nil {
			return nil, err
		}
	}
	if stage == "$bucketAuto" && n != nil && !constant {
		return nil, handlererrors.NewCommandErrorMsg(4544714, "Can't refer to the group key in $bucketAuto")
	}
	input, _, err := operators.FoldConstantExpressionContext(ctx, options[key])
	if err != nil {
		return nil, err
	}
	if stage == "$group" && constant {
		raw, err := operators.EvaluateExpressionContext(ctx, n, types.MakeDocument(0))
		if err != nil {
			return nil, err
		}
		count, err := operators.GroupSelectionCount(name, raw)
		if err != nil {
			return nil, handlererrors.NewCommandErrorMsg(7548606, "parameter 'n' must be coercible to a positive 64-bit integer")
		}
		n = count
	}
	spec.Set(key, input)
	if n != nil {
		spec.Set("n", n)
	}
	return types.NewDocument(name, spec)
}

// bindAccumulatorOperand preserves the accumulator name and binds only the
// expression it receives. Leave malformed accumulators to the stage parser.
func bindAccumulatorOperand(ctx context.Context, stage string, value any, bind expressionBinder, foldConstants bool) (any, error) {
	doc, ok := value.(*types.Document)
	if !ok || doc.Len() != 1 {
		return value, nil
	}
	name := doc.Command()
	if foldConstants && (isArraySelection(name) || isRankSelection(name)) {
		return foldGroupSelection(ctx, stage, doc)
	}
	operand, err := bind(must.NotFail(doc.Get(name)))
	if err != nil {
		return nil, err
	}
	return types.NewDocument(name, operand)
}

// bindPartitionedStage binds partition keys and output expressions while
// preserving sort directions, fill methods, shift offsets, and window bounds.
func bindPartitionedStage(ctx context.Context, fields *types.Document, bind expressionBinder, fill, lookupScope bool, options pipelineBindOptions) (*types.Document, error) {
	foldConstants := options.foldConstants
	result := fields.DeepCopy()
	output, _ := result.Get("output")
	outputs, _ := output.(*types.Document)
	if !fill || !foldConstants || fillUsesMethods(outputs) {
		if err := bindExpressionFields(result, bind, "partitionBy"); err != nil {
			return nil, err
		}
	}

	for _, key := range outputs.Keys() {
		value := must.NotFail(outputs.Get(key))
		spec, ok := value.(*types.Document)
		if !ok {
			continue
		}
		if fill {
			if err := bindExpressionFields(spec, bind, "value"); err != nil {
				return nil, err
			}
			continue
		}
		for _, operator := range spec.Keys() {
			switch {
			case operator == "window" && options.windowBound != nil:
				if _, dup := spec.DuplicateKey(); dup {
					continue
				}
				raw, _ := spec.Get(operator)
				if window, ok := raw.(*types.Document); ok {
					if err := bindWindowBounds(window, options.windowBound); err != nil {
						return nil, err
					}
				}
			case isArraySelection(operator) || isRankSelection(operator):
				if config, ok := must.NotFail(spec.Get(operator)).(*types.Document); ok {
					key := "input"
					if isRankSelection(operator) {
						key = "output"
					}
					if _, duplicate := config.DuplicateKey(); duplicate {
						bound, err := bindWindowOptions(config, key, bind, "n", bind)
						if err != nil {
							return nil, err
						}
						spec.Set(operator, bound)
						continue
					}
					if err := bindExpressionFields(config, bind, key, "n"); err != nil {
						return nil, err
					}
				}

			case (operator == "$median" || operator == "$percentile") && !foldConstants:
				config, _ := spec.Get(operator)
				if percentile, ok := config.(*types.Document); ok {
					if _, duplicate := percentile.DuplicateKey(); duplicate {
						continue
					}
					keys := []string{"input"}
					// Command constants can supply probabilities. Correlated
					// variables depend on the outer row and cannot.
					if operator == "$percentile" && !lookupScope {
						keys = append(keys, "p")
					}
					if err := bindExpressionFields(percentile, bind, keys...); err != nil {
						return nil, err
					}
				}
			case (operator == "$addToSet" || operator == "$concatArrays" || operator == "$mergeObjects" || operator == "$setUnion") && !foldConstants:
				if err := bindExpressionFields(spec, bind, operator); err != nil {
					return nil, err
				}
			case operator == "$minMaxScaler" && !foldConstants:
				config, _ := spec.Get(operator)
				if scaler, ok := config.(*types.Document); ok {
					if _, duplicate := scaler.DuplicateKey(); duplicate {
						continue
					}
					if err := bindExpressionFields(scaler, bind, "input", "min", "max"); err != nil {
						return nil, err
					}
				}
			case (operator == "$derivative" || operator == "$integral") && !foldConstants:
				config, _ := spec.Get(operator)
				if calc, ok := config.(*types.Document); ok {
					bound, err := bindWindowOptions(calc, "input", bind, "unit", func(value any) (any, error) { return value, nil })
					if err != nil {
						return nil, err
					}
					spec.Set(operator, bound)
				}
			case operator == "$expMovingAvg" && !foldConstants:
				// Only the input is an expression. The weights must be literals.
				config, _ := spec.Get(operator)
				if avg, ok := config.(*types.Document); ok && avg.Len() == 2 && (avg.Has("N") || avg.Has("alpha")) {
					if err := bindExpressionFields(avg, bind, "input"); err != nil {
						return nil, err
					}
				}
			case (operator == "$covariancePop" || operator == "$covarianceSamp" || operator == "$linearFill" || operator == "$locf") && !foldConstants:
				if err := bindExpressionFields(spec, bind, operator); err != nil {
					return nil, err
				}
			case operator == "$shift":
				config := must.NotFail(spec.Get(operator))
				if shift, ok := config.(*types.Document); ok {
					bound, err := bindShift(ctx, shift, bind, lookupScope, options)
					if err != nil {
						return nil, err
					}
					spec.Set(operator, bound)
				}
			case isAccumulatorWindowOperator(operator) && operator != "$count":
				if err := bindExpressionFields(spec, bind, operator); err != nil {
					return nil, err
				}
			}
		}
	}
	return result, nil
}

// Only object expressions accept variables. Strings are literal boundary
// keywords, and correlated lookup bindings cannot supply constant offsets.
func bindWindowBounds(window *types.Document, bind expressionBinder) error {
	if _, dup := window.DuplicateKey(); dup {
		return nil
	}
	for _, kind := range []string{"documents", "range"} {
		raw, _ := window.Get(kind)
		bounds, ok := raw.(*types.Array)
		if !ok || bounds.Len() != 2 {
			continue
		}
		for i := range bounds.Len() {
			expr, ok := must.NotFail(bounds.Get(i)).(*types.Document)
			if !ok {
				continue
			}
			bound, err := bind(expr)
			if err != nil {
				return err
			}
			must.NoError(bounds.Set(i, bound))
		}
	}
	return nil
}

// Parse every option before optimizing the surviving output. Defaults must
// be constant even if a later occurrence replaces them.
func bindShift(ctx context.Context, config *types.Document, bind expressionBinder, validateDefault bool, options pipelineBindOptions) (*types.Document, error) {
	if options.foldConstants {
		shift, err := parseShift(ctx, config)
		if err != nil {
			return nil, err
		}
		output, err := bind(shift.output)
		if err != nil {
			return nil, err
		}
		var fallback any = "$$REMOVE"
		if shift.def != nil {
			fallback = must.NotFail(types.NewDocument("$literal", shift.def))
		}
		return types.NewDocument("output", output, "by", shift.by, "default", fallback)
	}
	bindDefault := bind
	// Freeze runtime variables only in output. The parser needs their
	// original references to reject nonconstant defaults.
	if options.bindSystemVariables {
		bindDefault = func(arg any) (any, error) { return arg, nil }
	}
	if validateDefault {
		bindDefault = func(arg any) (any, error) {
			if arg == "$$REMOVE" {
				return arg, nil
			}
			if _, err := operators.EvaluateConstantContext(ctx, arg, types.MakeDocument(0)); err != nil {
				return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrFailedToParse, "$shift default expression must yield a constant value", "$setWindowFields (stage)")
			}
			return arg, nil
		}
	}
	return bindWindowOptions(config, "output", bind, "default", bindDefault)
}

// Preserve repeated options in wire order for validation by the window parser.
func bindWindowOptions(config *types.Document, input string, bindInput expressionBinder, option string, bindOption expressionBinder) (*types.Document, error) {
	iter := config.Iterator()
	defer iter.Close()
	pairs := make([]any, 0, 2*config.Len())
	for range config.Len() {
		key, arg, err := iter.Next()
		if err != nil {
			return nil, err
		}
		switch key {
		case input:
			arg, err = bindInput(arg)
		case option:
			arg, err = bindOption(arg)
		}
		if err != nil {
			return nil, err
		}
		pairs = append(pairs, key, arg)
	}
	return types.NewDocument(pairs...)
}

func bindExpressionFields(doc *types.Document, bind expressionBinder, keys ...string) error {
	for _, key := range keys {
		value, err := doc.Get(key)
		if err != nil {
			continue
		}
		bound, err := bind(value)
		if err != nil {
			return err
		}
		doc.Set(key, bound)
	}
	return nil
}

// BindQueryExpressions rewrites expressions in query predicates without touching
// literal values in ordinary field comparisons.
func BindQueryExpressions(filter, vars *types.Document) (*types.Document, error) {
	return BindQueryExpressionsContext(context.Background(), filter, vars)
}

// BindQueryExpressionsContext checks cancellation while resolving filter variables.
func BindQueryExpressionsContext(ctx context.Context, filter, vars *types.Document) (*types.Document, error) {
	return bindQueryExpressions(filter, func(value any) (any, error) {
		return operators.BindLookupExpressionContext(ctx, value, vars)
	})
}

func bindQueryExpressions(filter *types.Document, bind expressionBinder) (*types.Document, error) {
	fields := make([]any, 0, filter.Len()*2)
	iter := filter.Iterator()
	defer iter.Close()
	for {
		key, value, err := iter.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			return types.NewDocument(fields...)
		}
		if err != nil {
			return nil, err
		}
		switch key {
		case "$expr":
			bound, err := bind(value)
			if err != nil {
				return nil, err
			}
			value = bound
		case "$and", "$or", "$nor":
			if clauses, ok := value.(*types.Array); ok {
				bound := types.MakeArray(clauses.Len())
				for i := 0; i < clauses.Len(); i++ {
					clause := must.NotFail(clauses.Get(i))
					if predicate, ok := clause.(*types.Document); ok {
						var err error
						clause, err = bindQueryExpressions(predicate, bind)
						if err != nil {
							return nil, err
						}
					}
					bound.Append(clause)
				}
				value = bound
			}
		}
		fields = append(fields, key, value)
	}
}
