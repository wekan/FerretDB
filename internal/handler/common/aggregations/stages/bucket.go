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
	"math"
	"reflect"
	gosort "sort"
	"strings"

	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators/accumulators"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// $bucket and $bucketAuto are registered here rather than in the Stages map
// literal to keep the grouping-related stages grouped together; there is no
// initialization cycle because neither stage calls NewStage.
func init() {
	Stages["$bucket"] = newBucket
	Stages["$bucketAuto"] = newBucketAuto
}

// bucket represents the $bucket stage.
//
//	{ $bucket: {
//		groupBy: <expression>,
//		boundaries: [ <lowerbound1>, <lowerbound2>, ... ],
//		default: <literal>,
//		output: { <output1>: { <accumulator>: <expression> }, ... }
//	}}
//
// It categorizes incoming documents into groups (buckets) based on the value of
// groupBy and the half-open ranges defined by boundaries.
type bucket struct {
	groupBy    any
	defaultVal any
	output     []groupBy
	boundaries []bucketBoundary
	hasDefault bool
}

// newBucket creates a new $bucket stage.
func newBucket(ctx context.Context, stage *types.Document) (aggregations.Stage, error) {
	fields, err := common.GetRequiredParam[*types.Document](stage, "$bucket")
	if err != nil {
		return nil, handlererrors.NewCommandErrorMsg(40201, "Argument to $bucket stage must be an object")
	}
	b := new(bucket)
	var hasOutput bool
	for _, key := range fields.Keys() {
		value := must.NotFail(fields.Get(key))
		switch key {
		case "groupBy":
			if !validBucketGroupBy(value) {
				return nil, handlererrors.NewCommandErrorMsg(40202, "$bucket groupBy must be a field path or an expression object")
			}
			b.groupBy = value
		case "boundaries":
			array, ok := value.(*types.Array)
			if !ok {
				return nil, handlererrors.NewCommandErrorMsg(40200, "$bucket boundaries must be an array")
			}
			b.boundaries, err = parseBucketBoundaries(ctx, array)
			if err != nil {
				return nil, err
			}
		case "default":
			b.defaultVal, err = bucketConstant(ctx, value, 40195, "$bucket default must be a constant expression")
			if err != nil {
				return nil, err
			}
			b.hasDefault = true
		case "output":
			output, ok := value.(*types.Document)
			if !ok {
				return nil, handlererrors.NewCommandErrorMsg(40196, "$bucket output must be an object")
			}
			b.output, err = parseBucketOutput(ctx, "$bucket", output)
			if err != nil {
				return nil, err
			}
			hasOutput = true
		default:
			return nil, handlererrors.NewCommandErrorMsg(40197, "Unrecognized option to $bucket: "+key)
		}
	}
	if b.groupBy == nil || len(b.boundaries) == 0 {
		return nil, handlererrors.NewCommandErrorMsg(40198, "$bucket requires 'groupBy' and 'boundaries' to be specified")
	}
	lower, upper := b.boundaries[0], b.boundaries[len(b.boundaries)-1]
	defaultKey := aggregations.ReadCollation(ctx).Key(b.defaultVal)
	if b.hasDefault && sameBucketType(lower.value, b.defaultVal) &&
		types.CompareForAggregation(defaultKey, lower.key) != types.Less &&
		types.CompareForAggregation(defaultKey, upper.key) == types.Less {
		return nil, handlererrors.NewCommandErrorMsg(40199, "$bucket default must be below the lowest boundary or at least the highest boundary")
	}
	if !hasOutput {
		acc, err := accumulators.NewAccumulatorContext(ctx, "$bucket", "count", must.NotFail(types.NewDocument("$sum", int32(1))))
		if err != nil {
			return nil, err
		}
		b.output = []groupBy{{outputField: "count", accumulator: acc}}
	}
	return b, nil
}

func validBucketGroupBy(value any) bool {
	switch value := value.(type) {
	case string:
		return len(value) > 1 && strings.HasPrefix(value, "$")
	case *types.Document:
		return strings.HasPrefix(value.Command(), "$")
	default:
		return false
	}
}

// bucketBoundary retains the user-supplied label separately from its comparison key.
type bucketBoundary struct{ value, key any }

func parseBucketBoundaries(ctx context.Context, array *types.Array) ([]bucketBoundary, error) {
	locale := aggregations.ReadCollation(ctx)
	boundaries := make([]bucketBoundary, array.Len())
	for i := range boundaries {
		value, err := bucketConstant(ctx, must.NotFail(array.Get(i)), 40191, "$bucket boundaries must be constant expressions")
		if err != nil {
			return nil, err
		}
		boundaries[i] = bucketBoundary{value: value, key: locale.Key(value)}
	}
	if len(boundaries) < 2 {
		return nil, handlererrors.NewCommandErrorMsg(40192, "$bucket boundaries must contain at least two values")
	}
	for i := 1; i < len(boundaries); i++ {
		left, right := boundaries[i-1], boundaries[i]
		if !sameBucketType(left.value, right.value) {
			return nil, handlererrors.NewCommandErrorMsg(40193, "$bucket boundaries must have the same BSON type")
		}
		if types.CompareForAggregation(left.key, right.key) != types.Less {
			return nil, handlererrors.NewCommandErrorMsg(40194, "$bucket boundaries must be in ascending order")
		}
	}
	return boundaries, nil
}

func sameBucketType(a, b any) bool {
	return reflect.TypeOf(a) == reflect.TypeOf(b) || windowStatisticsNumeric(a) && windowStatisticsNumeric(b)
}

func bucketConstant(ctx context.Context, value any, code handlererrors.ErrorCode, message string) (any, error) {
	expr, constant, err := operators.FoldConstantExpressionContext(ctx, value)
	if err != nil {
		return nil, err
	}
	if !constant {
		return nil, handlererrors.NewCommandErrorMsg(code, message)
	}
	return operators.EvaluateConstantContext(ctx, expr, nil)
}

type missingBucketSource struct{}

// WithMissingBucketSource marks an absent collection, which skips fixed
// bucket count validation when the pipeline produces no documents.
func WithMissingBucketSource(ctx context.Context) context.Context {
	return context.WithValue(ctx, missingBucketSource{}, true)
}

// Process implements Stage interface.
func (b *bucket) Process(ctx context.Context, iter types.DocumentsIterator, closer *iterator.MultiCloser) (types.DocumentsIterator, error) { //nolint:lll // for readability
	docs, err := iterator.ConsumeValues(iter)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	if len(docs) > 0 || ctx.Value(missingBucketSource{}) != true {
		for _, out := range b.output {
			if err := accumulators.ValidateBucketCount(ctx, out.accumulator, false); err != nil {
				return nil, err
			}
		}
	}
	locale := aggregations.ReadCollation(ctx)
	buckets := make([][]*types.Document, len(b.boundaries)-1)

	var defaultDocs []*types.Document

	for _, doc := range docs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		v, err := evalGroupBy(ctx, b.groupBy, doc)
		if err != nil {
			return nil, processGroupStageError(err)
		}

		idx := b.findBucket(locale.Key(v))
		if idx < 0 {
			if !b.hasDefault {
				return nil, handlererrors.NewCommandErrorMsg(7158303, "$bucket could not find a matching branch for an input, and no default was specified")
			}

			defaultDocs = append(defaultDocs, doc)

			continue
		}

		buckets[idx] = append(buckets[idx], doc)
	}

	var res []*types.Document

	for i, bucketDocs := range buckets {
		if len(bucketDocs) == 0 {
			continue
		}

		doc, err := buildBucketOutput(ctx, b.boundaries[i].value, bucketDocs, nil, b.output)
		if err != nil {
			return nil, err
		}

		res = append(res, doc)
	}

	if len(defaultDocs) > 0 {
		doc, err := buildBucketOutput(ctx, b.defaultVal, defaultDocs, nil, b.output)
		if err != nil {
			return nil, err
		}

		res = append(res, doc)
	}

	order := must.NotFail(types.NewDocument("_id", int32(1)))
	if err := common.SortDocuments(ctx, res, order); err != nil {
		return nil, err
	}
	resIter := iterator.Values(iterator.ForSlice(res))
	closer.Add(resIter)

	return resIter, nil
}

// findBucket returns the index of the bucket whose half-open range [lower, upper)
// contains v, or -1 if v is outside all boundaries.
func (b *bucket) findBucket(v any) int {
	upper := gosort.Search(len(b.boundaries), func(i int) bool {
		return types.CompareForAggregation(v, b.boundaries[i].key) == types.Less
	})
	if upper == 0 || upper == len(b.boundaries) {
		return -1
	}
	return upper - 1
}

// bucketAuto represents the $bucketAuto stage.
//
//	{ $bucketAuto: {
//		groupBy: <expression>,
//		buckets: <number>,
//		output: { <output1>: { <accumulator>: <expression> }, ... },
//		granularity: <string>
//	}}
//
// It categorizes documents into a specified number of buckets, each with roughly
// equal numbers of documents.
type bucketAuto struct {
	groupBy     any
	output      []groupBy
	buckets     int64
	granularity string
}

// newBucketAuto creates a new $bucketAuto stage.
func newBucketAuto(ctx context.Context, stage *types.Document) (aggregations.Stage, error) {
	fields, err := common.GetRequiredParam[*types.Document](stage, "$bucketAuto")
	if err != nil {
		return nil, handlererrors.NewCommandErrorMsg(40240, "The argument to $bucketAuto must be an object")
	}
	ba := new(bucketAuto)
	var hasBuckets bool
	for _, key := range fields.Keys() {
		value := must.NotFail(fields.Get(key))
		switch key {
		case "groupBy":
			if !validBucketGroupBy(value) {
				return nil, handlererrors.NewCommandErrorMsg(40239, "$bucketAuto groupBy must be a field path or an expression object")
			}
			ba.groupBy = value
		case "buckets":
			ba.buckets, err = bucketAutoCount(value)
			if err != nil {
				return nil, err
			}
			hasBuckets = true
		case "output":
			output, ok := value.(*types.Document)
			if !ok {
				return nil, handlererrors.NewCommandErrorMsg(40244, "$bucketAuto output must be an object")
			}
			ba.output, err = parseBucketOutput(ctx, "$bucketAuto", output)
			if err != nil {
				return nil, err
			}
		case "granularity":
			name, ok := value.(string)
			if !ok {
				return nil, handlererrors.NewCommandErrorMsg(40261, "$bucketAuto granularity must be a string")
			}
			if _, ok := bucketGranularitySeries[name]; !ok && name != "POWERSOF2" {
				return nil, handlererrors.NewCommandErrorMsg(40257, "Unknown rounding granularity '"+name+"'")
			}
			ba.granularity = name
		default:
			return nil, handlererrors.NewCommandErrorMsg(40245, "Unrecognized option to $bucketAuto: "+key)
		}
	}
	if ba.groupBy == nil || !hasBuckets {
		return nil, handlererrors.NewCommandErrorMsg(40246, "$bucketAuto requires 'groupBy' and 'buckets' to be specified")
	}
	if ba.buckets <= 0 {
		return nil, handlererrors.NewCommandErrorMsg(40243, "The $bucketAuto 'buckets' field must be greater than 0")
	}
	if len(ba.output) == 0 {
		acc, err := accumulators.NewAccumulatorContext(ctx, "$bucketAuto", "count", must.NotFail(types.NewDocument("$sum", int32(1))))
		if err != nil {
			return nil, err
		}
		ba.output = []groupBy{{outputField: "count", accumulator: acc}}
	}
	return ba, nil
}

func bucketAutoCount(value any) (int64, error) {
	if !windowStatisticsNumeric(value) {
		return 0, handlererrors.NewCommandErrorMsg(40241, "The $bucketAuto 'buckets' field must be a numeric value")
	}
	var count int64
	var err error
	if decimal, ok := value.(types.Decimal128); ok {
		number, parseErr := operators.DecimalOperand(decimal)
		if parseErr != nil {
			return 0, parseErr
		}
		count, err = number.Int64()
	} else {
		count, err = handlerparams.GetWholeNumberParam(value)
	}
	if err != nil || count < math.MinInt32 || count > math.MaxInt32 {
		return 0, handlererrors.NewCommandErrorMsg(40242, "The $bucketAuto 'buckets' field must be representable as a 32-bit integer")
	}
	return count, nil
}

// bucketValue pairs the evaluated groupBy value with its pipeline position.
type bucketValue struct {
	key      any
	value    any
	position int
}

// Process implements Stage interface.
func (b *bucketAuto) Process(ctx context.Context, iter types.DocumentsIterator, closer *iterator.MultiCloser) (types.DocumentsIterator, error) { //nolint:lll // for readability
	docs, err := iterator.ConsumeValues(iter)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	locale := aggregations.ReadCollation(ctx)
	pairs := make([]bucketValue, len(docs))

	for i, doc := range docs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		v, err := evalGroupBy(ctx, b.groupBy, doc)
		if err != nil {
			return nil, processGroupStageError(err)
		}

		if b.granularity != "" {
			if err := validateBucketGranularityValue(v); err != nil {
				return nil, err
			}
		}
		pairs[i] = bucketValue{key: locale.Key(v), value: v, position: i}
	}

	gosort.SliceStable(pairs, func(i, j int) bool {
		return types.CompareForAggregation(pairs[i].key, pairs[j].key) == types.Less
	})

	var res []*types.Document

	n := int(b.buckets)
	idx := 0
	var previousMax any
	approxSize := max(1, int(math.Round(float64(len(pairs))/float64(n))))

	for bkt := 0; bkt < n && idx < len(pairs); bkt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		end := idx + min(approxSize, len(pairs)-idx)
		if bkt == n-1 {
			end = len(pairs)
		}

		// documents with the same groupBy value must stay in the same bucket, so
		// extend the boundary while the next value equals the last included value.
		for end < len(pairs) && types.CompareForAggregation(pairs[end].key, pairs[end-1].key) == types.Equal {
			end++
		}

		min := pairs[idx].value

		var upper any
		switch {
		case b.granularity != "":
			if previousMax == nil {
				min, err = roundBucketBoundary(b.granularity, min, false)
				if err != nil {
					return nil, err
				}
			} else {
				min = previousMax
			}
			upper, err = roundBucketBoundary(b.granularity, pairs[end-1].value, true)
			if err != nil {
				return nil, err
			}
			for end < len(pairs) && types.CompareForAggregation(pairs[end].value, upper) == types.Less {
				end++
			}
			if end < len(pairs) && types.CompareForAggregation(upper, int32(0)) == types.Equal {
				upper, err = roundBucketBoundary(b.granularity, pairs[end].value, false)
				if err != nil {
					return nil, err
				}
			}
			previousMax = upper
		case end < len(pairs):
			upper = pairs[end].value
		default:
			upper = pairs[len(pairs)-1].value
		}

		bucketDocs := make([]*types.Document, end-idx)
		for i := idx; i < end; i++ {
			bucketDocs[i-idx] = docs[pairs[i].position]
		}

		id := must.NotFail(types.NewDocument("min", min, "max", upper))

		// The boundaries are final. Reuse this consumed part of pairs to
		// recover input order once, retaining bucketDocs for other outputs.
		var inputDocs []*types.Document
		for _, output := range b.output {
			if !accumulators.UsesBucketInputOrder(output.accumulator) {
				continue
			}
			members := pairs[idx:end]
			gosort.Slice(members, func(i, j int) bool { return members[i].position < members[j].position })
			inputDocs = make([]*types.Document, len(members))
			for i, member := range members {
				inputDocs[i] = docs[member.position]
			}
			break
		}
		doc, err := buildBucketOutput(ctx, id, bucketDocs, inputDocs, b.output)
		if err != nil {
			return nil, err
		}

		res = append(res, doc)

		idx = end
	}

	resIter := iterator.Values(iterator.ForSlice(res))
	closer.Add(resIter)

	return resIter, nil
}

// parseBucketOutput parses the output specification of $bucket / $bucketAuto into
// a slice of accumulators, reusing the $group accumulator machinery.
func parseBucketOutput(ctx context.Context, stage string, output *types.Document) ([]groupBy, error) {
	res := make([]groupBy, 0, output.Len())

	iter := output.Iterator()
	defer iter.Close()

	for {
		field, v, err := iter.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			break
		}

		if err != nil {
			return nil, lazyerrors.Error(err)
		}

		accumulator, err := accumulators.NewAccumulatorContext(ctx, stage, field, v)
		if err != nil {
			return nil, processGroupStageError(err)
		}

		if stage == "$bucketAuto" {
			if err := accumulators.ValidateBucketCount(ctx, accumulator, true); err != nil {
				return nil, err
			}
		}
		res = append(res, groupBy{
			outputField: field,
			accumulator: accumulator,
		})
	}

	return res, nil
}

// buildBucketOutput builds a single bucket output document with the given _id,
// applying every accumulator over the bucket's documents.
func buildBucketOutput(ctx context.Context, id any, docs, inputDocs []*types.Document, output []groupBy) (*types.Document, error) {
	doc := must.NotFail(types.NewDocument("_id", id))

	for _, acc := range output {
		// each accumulator consumes its own single-pass iterator.
		rows := docs
		if inputDocs != nil && accumulators.UsesBucketInputOrder(acc.accumulator) {
			rows = inputDocs
		}
		groupIter := iterator.Values(iterator.ForSlice(rows))

		out, err := accumulators.AccumulateGroup(ctx, acc.accumulator, groupIter, id)
		groupIter.Close()

		if err != nil {
			return nil, processGroupStageError(err)
		}

		doc.Set(acc.outputField, out)
	}

	return doc, nil
}

// evalGroupBy evaluates a groupBy expression (as used by $bucket and $bucketAuto)
// against a document, mirroring how $group evaluates its _id expression.
func evalGroupBy(ctx context.Context, groupBy any, doc *types.Document) (any, error) {
	switch groupBy := groupBy.(type) {
	case *types.Document:
		return evaluateGroupDocument(ctx, groupBy, doc)
	case string:
		expression, err := aggregations.NewExpression(groupBy, nil)
		if err != nil {
			var exprErr *aggregations.ExpressionError
			if errors.As(err, &exprErr) && exprErr.Code() == aggregations.ErrNotExpression {
				return groupBy, nil
			}

			return nil, err
		}

		val, err := expression.Evaluate(doc)
		if err != nil {
			// treat non-existent fields as null, like $group.
			return types.Null, nil
		}

		return val, nil
	default:
		return groupBy, nil
	}
}

// check interfaces
var (
	_ aggregations.Stage = (*bucket)(nil)
	_ aggregations.Stage = (*bucketAuto)(nil)
)
