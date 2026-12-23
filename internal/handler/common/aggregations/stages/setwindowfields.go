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

// setWindowFields represents $setWindowFields stage.
//
//	{ $setWindowFields: {
//		partitionBy: <expression>,
//		sortBy: { <field>: 1|-1, ... },
//		output: {
//			<outputField>: { <windowOperator>: <expression>, window: { documents: [<lower>, <upper>] } },
//			...
//		}
//	}}
//
// It partitions the input documents by the evaluated partitionBy value, sorts each
// partition by sortBy, and for each output field computes a window operator over a
// window of documents relative to the current document.
type setWindowFields struct {
	partitionBy any
	sortBy      *types.Document
	output      []windowOutput
	rankPath    []string
	rankOrder   types.SortType
}

// windowOutput represents a single field computed by a window operator.
type windowOutput struct {
	path       []string
	field      string
	op         string
	input      any // operand expression for accumulators
	selection  accumulators.Accumulator
	percentile *operators.PercentileSpec
	calculus   *windowCalculus
	statistics *windowStatistics
	scaler     *windowScaler
	shift      *shiftSpec  // set only when op is $shift
	window     *windowSpec // nil means the default (full partition) window
	// needsSort is true for operators that require a sortBy.
	needsSort bool
	// isRankKind is true for $rank/$denseRank/$documentNumber.
	isRankKind bool
}

// shiftSpec holds parsed arguments of the $shift window operator.
type shiftSpec struct {
	output any
	by     int64
	def    any
}

// windowBound represents one edge of a documents window.
type windowBound struct {
	unbounded bool
	offset    int
}

// windowSpec represents a document or value range window.
type windowSpec struct {
	lower      windowBound
	upper      windowBound
	rangeFrame *windowRangeSpec
}

// rankOperators are the window operators that assign a position within the sorted partition.
var rankOperators = map[string]struct{}{
	"$rank":           {},
	"$denseRank":      {},
	"$documentNumber": {},
}

// accumulatorWindowOperators are the supported window accumulators.
var accumulatorWindowOperators = map[string]struct{}{
	"$sum":        {},
	"$avg":        {},
	"$min":        {},
	"$max":        {},
	"$count":      {},
	"$push":       {},
	"$first":      {},
	"$last":       {},
	"$stdDevPop":  {},
	"$stdDevSamp": {},
}

// newSetWindowFields creates a new $setWindowFields stage.
func newSetWindowFields(ctx context.Context, stage *types.Document) (aggregations.Stage, error) {
	fields, err := common.GetRequiredParam[*types.Document](stage, "$setWindowFields")
	if err != nil {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrFailedToParse,
			"the $setWindowFields stage specification must be an object",
			"$setWindowFields (stage)",
		)
	}

	swf := new(setWindowFields)

	if partitionBy, err := fields.Get("partitionBy"); err == nil {
		swf.partitionBy = partitionBy
	}

	if sortByVal, err := fields.Get("sortBy"); err == nil {
		sortBy, ok := sortByVal.(*types.Document)
		if !ok {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrTypeMismatch,
				"'$setWindowFields.sortBy' must be an object",
				"$setWindowFields (stage)",
			)
		}

		swf.sortBy = sortBy
	}

	output, err := common.GetRequiredParam[*types.Document](fields, "output")
	if err != nil {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrFailedToParse,
			"'$setWindowFields.output' missing or must be an object",
			"$setWindowFields (stage)",
		)
	}

	paths := addedFieldValidator{spec: output, leaves: make(map[string]struct{}), descendants: make(map[string]string)}
	outIter := output.Iterator()
	defer outIter.Close()

	for {
		field, v, err := outIter.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			break
		}

		if err != nil {
			return nil, lazyerrors.Error(err)
		}

		if code, msg := aggregations.FieldPathError(field); msg != "" {
			return nil, handlererrors.NewCommandErrorMsg(code, msg)
		}
		if _, msg := paths.addLeaf(field); msg != "" {
			return nil, handlererrors.NewCommandErrorMsg(6307900, "$setWindowFields 'output' specification contains two conflicting paths")
		}
		out, err := parseWindowOutput(ctx, field, v, swf.sortBy.Len())
		if err != nil {
			return nil, err
		}

		if out.isRankKind && swf.sortBy.Len() != 1 {
			return nil, handlererrors.NewCommandErrorMsg(5371602,
				fmt.Sprintf("%s requires a top-level sortBy with exactly one field", out.op))
		}
		if out.isRankKind && out.op != "$documentNumber" && swf.rankPath == nil {
			key := swf.sortBy.Command()
			path, err := types.NewPathFromString(key)
			if err != nil {
				return nil, err
			}
			swf.rankPath = path.Slice()
			swf.rankOrder, err = common.GetSortType(key, must.NotFail(swf.sortBy.Get(key)))
			if err != nil {
				return nil, err
			}
		}

		if w := out.window; swf.sortBy == nil && w != nil && w.rangeFrame == nil && (!w.lower.unbounded || !w.upper.unbounded) {
			return nil, handlererrors.NewCommandErrorMsg(5339901, "Document-based bounds require a sortBy")
		}
		if out.needsSort && swf.sortBy == nil {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrFailedToParse,
				fmt.Sprintf("'%s' requires a sortBy", out.op),
				"$setWindowFields (stage)",
			)
		}

		if out.op == "$linearFill" {
			if _, err := common.GetSortType(swf.sortBy.Command(), must.NotFail(swf.sortBy.Get(swf.sortBy.Command()))); err != nil {
				return nil, err
			}
		}

		if out.window != nil && out.window.rangeFrame != nil {
			if err := out.window.rangeFrame.setSort(swf.sortBy); err != nil {
				return nil, err
			}
		}

		swf.output = append(swf.output, *out)
	}

	return swf, nil
}

// prepareWindowOperand validates syntax and optimizes constant subexpressions
// even when no documents reach the window.
func prepareWindowOperand(ctx context.Context, operand any) (any, error) {
	if err := operators.ValidateExpressionSyntax(ctx, operand); err != nil {
		return nil, err
	}
	input, err := operators.FoldPipelineExpressionContext(ctx, operand)
	if err != nil {
		return nil, pipelineOptimizationError(err)
	}
	return input, nil
}

// parseWindowOutput parses a single output field specification.
func parseWindowOutput(ctx context.Context, field string, v any, sortFields int) (*windowOutput, error) {
	spec, ok := v.(*types.Document)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrFailedToParse,
			fmt.Sprintf("The field '%s' must be an object", field),
			"$setWindowFields (stage)",
		)
	}

	var opName string

	var opValue any

	var windowValue any

	specIter := spec.Iterator()
	defer specIter.Close()

	opCount := 0

	for {
		k, val, err := specIter.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			break
		}

		if err != nil {
			return nil, lazyerrors.Error(err)
		}

		if k == "window" {
			windowValue = val
			continue
		}

		opName = k
		opValue = val
		opCount++
	}

	if opCount != 1 {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrFailedToParse,
			fmt.Sprintf("The field '%s' must specify exactly one window operator", field),
			"$setWindowFields (stage)",
		)
	}

	var windowDoc *types.Document
	if windowValue != nil {
		if isRankOperator(opName) {
			return nil, handlererrors.NewCommandErrorMsg(5371601, "Rank style window functions take no other arguments")
		}
		var ok bool
		windowDoc, ok = windowValue.(*types.Document)
		if !ok {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrFailedToParse, "'window' must be an object", "$setWindowFields (stage)")
		}
	}

	out := &windowOutput{
		path:  strings.Split(field, "."),
		field: field,
		op:    opName,
	}

	switch {
	case opName == "$shift":
		out.needsSort = true

		if windowDoc != nil {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrFailedToParse, "$shift does not accept a 'window' field")
		}
		shift, err := parseShift(ctx, opValue)
		if err != nil {
			return nil, err
		}

		out.shift = shift

	case isRankOperator(opName):
		arg, ok := opValue.(*types.Document)
		if !ok || arg.Len() != 0 {
			return nil, handlererrors.NewCommandErrorMsg(5371603, fmt.Sprintf("%s must be specified with '{}' as the value", opName))
		}
		out.isRankKind = true

	case opName == "$expMovingAvg" || opName == "$covariancePop" || opName == "$covarianceSamp":
		if opName == "$expMovingAvg" {
			if windowDoc != nil {
				return nil, rangeParseError("$expMovingAvg uses an implicit window")
			}
			if sortFields == 0 {
				return nil, rangeParseError("$expMovingAvg requires an explicit 'sortBy'")
			}
		}
		statistics, err := parseWindowStatistics(ctx, opName, opValue)
		if err != nil {
			return nil, err
		}
		window, err := parseWindow(ctx, windowDoc)
		if err != nil {
			return nil, err
		}
		statistics.input, err = operators.FoldPipelineExpressionContext(ctx, statistics.input)
		if err != nil {
			return nil, pipelineOptimizationError(err)
		}
		out.statistics, out.window = statistics, window

	case opName == "$minMaxScaler":
		window, err := parseWindow(ctx, windowDoc)
		if err != nil {
			return nil, err
		}
		out.window = window
		out.scaler, err = parseWindowScaler(ctx, opValue, window)
		if err != nil {
			return nil, err
		}
		out.needsSort = window != nil && window.rangeFrame == nil &&
			(!window.lower.unbounded || !window.upper.unbounded)

	case opName == "$derivative" || opName == "$integral":
		if sortFields != 1 {
			return nil, rangeParseError(opName + " requires exactly one sort field")
		}
		if opName == "$derivative" && windowDoc == nil {
			return nil, rangeParseError("$derivative requires an explicit window")
		}
		calculus, err := parseWindowCalculus(ctx, opName, opValue)
		if err != nil {
			return nil, err
		}
		window, err := parseWindow(ctx, windowDoc)
		if err != nil {
			return nil, err
		}
		calculus.input, err = operators.FoldPipelineExpressionContext(ctx, calculus.input)
		if err != nil {
			return nil, pipelineOptimizationError(err)
		}
		out.calculus, out.window = calculus, window

	case opName == "$linearFill" || opName == "$locf":
		if windowDoc != nil {
			return nil, rangeParseError(opName + " uses an implicit window")
		}
		if opName == "$linearFill" && sortFields != 1 {
			return nil, handlererrors.NewCommandErrorMsg(605001, "$linearFill requires exactly one sort field")
		}
		input, err := prepareWindowOperand(ctx, opValue)
		if err != nil {
			return nil, err
		}
		out.input = input

	case opName == "$addToSet" || opName == "$concatArrays" || opName == "$mergeObjects" || opName == "$setUnion":
		window, err := parseWindow(ctx, windowDoc)
		if err != nil {
			return nil, err
		}
		out.window = window
		out.input, err = prepareWindowOperand(ctx, opValue)
		if err != nil {
			return nil, err
		}
		if opName != "$mergeObjects" {
			out.selection, err = accumulators.NewAccumulatorContext(ctx, "$setWindowFields", field, must.NotFail(types.NewDocument(opName, out.input)))
			if err != nil {
				return nil, err
			}
		} else if window != nil {
			if window.rangeFrame != nil {
				if window.rangeFrame.lower != nil {
					return nil, windowRangeError("$mergeObjects requires an unbounded lower window bound")
				}
			} else {
				if !window.lower.unbounded {
					return nil, windowRangeError("$mergeObjects requires an unbounded lower window bound")
				}
				out.needsSort = !window.upper.unbounded
			}
		}

	case opName == "$median" || opName == "$percentile":
		window, err := parseWindow(ctx, windowDoc)
		if err != nil {
			return nil, err
		}
		out.window = window
		spec, err := operators.ParsePercentileSpecContext(ctx, opName, opValue)
		if err != nil {
			return nil, err
		}
		spec.Input, err = prepareWindowOperand(ctx, spec.Input)
		if err != nil {
			return nil, err
		}
		if window.removesRows() {
			out.percentile = spec
		} else {
			out.selection = accumulators.NewPercentileAccumulator(spec)
		}

	case isRankSelection(opName):
		selection, err := accumulators.NewWindowRankSelection(opName, opValue)
		if err != nil {
			return nil, err
		}
		window, err := parseWindow(ctx, windowDoc)
		if err != nil {
			return nil, err
		}
		selection.SetSliding(window.removesRows())
		out.selection, out.window = selection, window

	case isArraySelection(opName):
		selection, err := accumulators.NewWindowArraySelection(opName, opValue)
		if err != nil {
			return nil, err
		}
		window, err := parseWindow(ctx, windowDoc)
		if err != nil {
			return nil, err
		}
		selection.SetSliding(window.removesRows())
		out.selection, out.window = selection, window

	case isAccumulatorWindowOperator(opName):
		out.input = opValue

		window, err := parseWindow(ctx, windowDoc)
		if err != nil {
			return nil, err
		}

		out.window = window

	default:
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrFailedToParse,
			fmt.Sprintf("Unrecognized window operator: %s", opName),
			"$setWindowFields (stage)",
		)
	}

	// MongoDB sliding accumulators discard prior rows at the minimum
	// int32 offset. Endpoint selectors still use the actual frame.
	if w := out.window; w != nil && w.rangeFrame == nil && w.lower.offset == math.MinInt32 {
		switch out.op {
		case "$first", "$last", "$derivative":
		default:
			w.lower.offset = 0
		}
	}
	return out, nil
}

// isRankOperator reports whether op is a rank/position window operator.
func isRankOperator(op string) bool {
	_, ok := rankOperators[op]
	return ok
}

// isAccumulatorWindowOperator reports whether op is a supported window accumulator.
func isAccumulatorWindowOperator(op string) bool {
	_, ok := accumulatorWindowOperators[op]
	return ok
}

// parseShift parses the $shift operator arguments.
func parseShift(ctx context.Context, v any) (*shiftSpec, error) {
	fail := func(message string) (*shiftSpec, error) {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrFailedToParse, message, "$setWindowFields (stage)")
	}
	doc, ok := v.(*types.Document)
	if !ok {
		return fail("Argument to $shift must be an object")
	}
	shift := &shiftSpec{def: types.Null}
	iter := doc.Iterator()
	defer iter.Close()
	for range doc.Len() {
		key, arg, err := iter.Next()
		if err != nil {
			return nil, err
		}
		switch key {
		case "output":
			if err := operators.ValidateExpressionSyntax(ctx, arg); err != nil {
				return nil, err
			}
			shift.output = arg
		case "by":
			by, ok := windowOffset(arg)
			if !ok {
				return fail("'$shift:by' field must be an integer")
			}
			shift.by = by
		case "default":
			if arg == "$$REMOVE" {
				shift.def = nil
				continue
			}
			folded, constant, err := operators.ParseConstantExpression(ctx, arg)
			if err != nil {
				return nil, err
			}
			if !constant {
				return fail("'$shift:default' expression must yield a constant value.")
			}
			shift.def, err = operators.EvaluateExpressionPreservingMissingContext(ctx, folded, types.MakeDocument(0))
			if err != nil {
				return nil, err
			}
		default:
			return fail("Unknown argument in $shift")
		}
	}
	if !doc.Has("output") {
		return fail("$shift requires an 'output' expression.")
	}
	if !doc.Has("by") {
		return fail("$shift requires 'by' as an integer value.")
	}
	return shift, nil
}

// windowOffset accepts exact signed 32-bit offsets, including Decimal128.
func windowOffset(v any) (int64, bool) {
	var n int64
	var err error
	if d, ok := v.(types.Decimal128); ok {
		number, e := operators.DecimalOperand(d)
		if e != nil {
			return 0, false
		}
		n, err = number.Int64()
	} else {
		n, err = handlerparams.GetWholeNumberParam(v)
	}
	return n, err == nil && n >= math.MinInt32 && n <= math.MaxInt32
}

// parseWindow parses a documents-based window specification. A nil windowDoc means the
// default window covering the whole partition.
func parseWindow(ctx context.Context, windowDoc *types.Document) (*windowSpec, error) {
	if windowDoc == nil {
		return nil, nil
	}

	if windowDoc.Has("range") {
		frame, err := parseRangeWindow(ctx, windowDoc)
		if err != nil {
			return nil, err
		}
		return &windowSpec{rangeFrame: frame}, nil
	}
	if windowDoc.Len() != 1 {
		return nil, windowRangeError("a documents window accepts only 'documents'")
	}

	documentsVal, err := windowDoc.Get("documents")
	if err != nil {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrFailedToParse,
			"window must contain a 'documents' array",
			"$setWindowFields (stage)",
		)
	}

	arr, ok := documentsVal.(*types.Array)
	if !ok || arr.Len() != 2 {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrFailedToParse,
			"'documents' window must be an array of two elements",
			"$setWindowFields (stage)",
		)
	}

	lower, err := parseWindowBound(ctx, must.NotFail(arr.Get(0)))
	if err != nil {
		return nil, err
	}

	upper, err := parseWindowBound(ctx, must.NotFail(arr.Get(1)))
	if err != nil {
		return nil, err
	}

	if !lower.unbounded && !upper.unbounded && lower.offset > upper.offset {
		return nil, handlererrors.NewCommandErrorMsg(5339900, fmt.Sprintf("Lower bound must not exceed upper bound: [%d, %d]", lower.offset, upper.offset))
	}
	return &windowSpec{lower: lower, upper: upper}, nil
}

// windowBoundValue folds numeric expressions after literal keywords have
// been handled. An expression cannot produce a boundary keyword.
func windowBoundValue(ctx context.Context, v any) (any, error) {
	if _, ok := v.(*types.Document); ok {
		folded, constant, err := operators.ParseConstantExpression(ctx, v)
		if err != nil {
			return nil, err
		}
		if !constant {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrFailedToParse, "Window bounds expression must be a constant.")
		}
		v, err = operators.EvaluateExpressionContext(ctx, folded, types.MakeDocument(0))
		if err != nil {
			return nil, err
		}
	}
	return v, nil
}

// parseWindowBound parses one window boundary value.
func parseWindowBound(ctx context.Context, v any) (windowBound, error) {
	if s, ok := v.(string); ok {
		switch s {
		case "unbounded":
			return windowBound{unbounded: true}, nil
		case "current":
			return windowBound{offset: 0}, nil
		default:
			return windowBound{}, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrFailedToParse,
				fmt.Sprintf("Window bounds must be 'unbounded', 'current', or a number, got %q", s),
				"$setWindowFields (stage)",
			)
		}
	}

	v, err := windowBoundValue(ctx, v)
	if err != nil {
		return windowBound{}, err
	}
	n, ok := windowOffset(v)
	if !ok || n < math.MinInt || n > math.MaxInt {
		return windowBound{}, handlererrors.NewCommandErrorMsg(handlererrors.ErrFailedToParse, "Numeric document-based bounds must be an integer")
	}
	return windowBound{offset: int(n)}, nil
}

// Process implements Stage interface.
func (s *setWindowFields) Process(ctx context.Context, iter types.DocumentsIterator, closer *iterator.MultiCloser) (types.DocumentsIterator, error) { //nolint:lll // for readability
	keyFor, err := windowPartitionKey(ctx, s.partitionBy)
	if err != nil {
		return nil, err
	}
	var docs []*types.Document

	iter = iterator.WithContext(ctx, iter)
	for {
		_, doc, err := iter.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			break
		}

		if err != nil {
			return nil, lazyerrors.Error(err)
		}

		docs = append(docs, doc)
	}

	partitions, err := partitionWindowRows(ctx, docs, keyFor)
	if err != nil {
		return nil, err
	}

	var res []*types.Document

	for _, part := range partitions {
		if s.sortBy != nil {
			if err = common.SortDocuments(ctx, part, s.sortBy); err != nil {
				return nil, lazyerrors.Error(err)
			}
		}

		if err = s.computePartition(ctx, part); err != nil {
			return nil, err
		}

		res = append(res, part...)
	}

	resIter := iterator.Values(iterator.ForSlice(res))
	closer.Add(resIter)

	return resIter, nil
}

// windowPartitionKey checks constant keys before consuming the source.
func windowPartitionKey(ctx context.Context, partitionBy any) (func(*types.Document) (any, error), error) {
	if partitionBy == nil {
		return nil, nil
	}
	expr, constant, err := operators.FoldConstantExpressionContext(ctx, partitionBy)
	if err != nil {
		return nil, err
	}
	locale := aggregations.ReadCollation(ctx)
	keyFor := func(doc *types.Document) (any, error) {
		value, err := operators.EvaluateExpressionContext(ctx, expr, doc)
		if err != nil {
			return nil, err
		}
		if _, array := value.(*types.Array); array {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch, "An expression used to partition cannot evaluate to value of type array")
		}
		return locale.Key(value), nil
	}
	if constant {
		if _, err := keyFor(types.MakeDocument(0)); err != nil {
			return nil, err
		}
		return nil, nil
	}
	return keyFor, nil
}

// partitionWindowRows orders partitions by collated BSON key, preserving input
// order within each partition until the stage applies its sortBy.
func partitionWindowRows(ctx context.Context, docs []*types.Document, keyFor func(*types.Document) (any, error)) ([][]*types.Document, error) {
	if keyFor == nil {
		return [][]*types.Document{docs}, nil
	}
	type row struct {
		key any
		doc *types.Document
	}
	rows := make([]row, len(docs))
	for i, doc := range docs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		key, err := keyFor(doc)
		if err != nil {
			return nil, err
		}
		rows[i] = row{key, doc}
	}
	slices.SortStableFunc(rows, func(a, b row) int {
		if ctx.Err() != nil {
			return 0
		}
		return int(types.CompareForAggregation(a.key, b.key))
	})
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var parts [][]*types.Document
	start := 0
	for i, r := range rows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if i > 0 && types.CompareForAggregation(rows[i-1].key, r.key) != types.Equal {
			parts = append(parts, docs[start:i:i])
			start = i
		}
		docs[i] = r.doc
	}
	if start < len(docs) {
		parts = append(parts, docs[start:])
	}
	return parts, nil
}

// partitionDocuments groups by private comparison keys so densifying
// can reuse the original BSON values for output.
func partitionDocuments(ctx context.Context, docs []*types.Document, keyFor func(*types.Document) (any, error)) ([][]*types.Document, error) {
	locale := aggregations.ReadCollation(ctx)
	var keys []any
	var parts [][]*types.Document

	for _, doc := range docs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		key, err := keyFor(doc)
		if err != nil {
			return nil, err
		}

		key = locale.Key(key)
		idx := -1

		for i, k := range keys {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if types.CompareForAggregation(key, k) == types.Equal {
				idx = i
				break
			}
		}

		if idx == -1 {
			keys = append(keys, key)
			parts = append(parts, []*types.Document{doc})

			continue
		}

		parts[idx] = append(parts[idx], doc)
	}

	return parts, nil
}

// computePartition computes all output fields for a single sorted partition and sets
// them on the documents.
func (s *setWindowFields) computePartition(ctx context.Context, part []*types.Document) error {
	// Every output reads the original partition, even if a sibling output
	// overwrites a field referenced by the window.
	outputs := make([]*types.Document, len(part))
	for i := range outputs {
		if err := ctx.Err(); err != nil {
			return err
		}
		outputs[i] = types.MakeDocument(len(s.output))
	}
	for _, out := range s.output {
		switch {
		case out.isRankKind:
			if err := s.computeRank(ctx, part, outputs, out); err != nil {
				return err
			}

		case out.op == "$shift":
			if err := s.computeShift(ctx, part, outputs, out); err != nil {
				return err
			}

		case out.op == "$linearFill" || out.op == "$locf":
			if err := s.computeFill(ctx, part, outputs, out); err != nil {
				return err
			}

		case out.calculus != nil:
			if err := s.computeCalculus(ctx, part, outputs, out); err != nil {
				return err
			}

		case out.op == "$min" || out.op == "$max":
			if err := computeWindowExtremum(ctx, part, outputs, out); err != nil {
				return err
			}

		case out.op == "$mergeObjects":
			if err := computeWindowMergeObjects(ctx, part, outputs, out); err != nil {
				return err
			}

		case out.scaler != nil:
			if err := computeWindowScaler(ctx, part, outputs, out); err != nil {
				return err
			}

		case out.percentile != nil:
			if err := computeWindowPercentile(ctx, part, outputs, out); err != nil {
				return err
			}

		case out.statistics != nil:
			if err := computeWindowStatistics(ctx, part, outputs, out); err != nil {
				return err
			}

		default:
			if err := s.computeAccumulator(ctx, part, outputs, out); err != nil {
				return err
			}
		}
	}

	for i, doc := range part {
		if err := ctx.Err(); err != nil {
			return err
		}
		// An output may refer to a nested object in any input row. Copy only
		// after computing all results so dotted assignments cannot mutate it.
		result := doc.DeepCopy()
		for _, out := range s.output {
			value, err := outputs[i].Get(out.field)
			if err != nil {
				// A missing shift fallback removes even a preexisting field.
				if out.shift != nil && out.shift.def == nil {
					common.SetAggregationField(result, out.path, nil)
				}
				continue
			}
			if len(out.path) == 1 {
				result.Set(out.field, value)
			} else {
				common.SetAggregationField(result, out.path, value)
			}
		}
		part[i] = result
	}
	return nil
}

func (s *setWindowFields) computeFill(ctx context.Context, part, outputs []*types.Document, out windowOutput) error {
	var positions []any
	if out.op == "$linearFill" {
		var err error
		positions, err = linearFillPositions(ctx, part, s.sortBy.Command())
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
	}
	values := make([]any, len(part))
	for i, doc := range part {
		if err := ctx.Err(); err != nil {
			return err
		}
		value, err := operators.EvaluateExpressionContext(ctx, out.input, doc)
		if err != nil {
			return err
		}
		values[i] = value
	}
	if err := fillSeries(ctx, values, positions); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	for i, value := range values {
		outputs[i].Set(out.field, value)
	}
	return nil
}

// computeRank computes $rank, $denseRank and $documentNumber for a sorted partition.
func (s *setWindowFields) computeRank(ctx context.Context, part, outputs []*types.Document, out windowOutput) error {
	locale := aggregations.ReadCollation(ctx)
	var rank, dense int32
	var previous any

	for i, doc := range part {
		if err := ctx.Err(); err != nil {
			return err
		}
		if out.op == "$documentNumber" {
			outputs[i].Set(out.field, int32(i+1))
			continue
		}

		value := rankFieldValue(doc, s.rankPath)
		if value == nil {
			value = types.Null
		}
		key := types.SelectSortKey(locale.Key(value), s.rankOrder)
		tie := i > 0 && types.CompareSortKeys(previous, key, s.rankOrder) == types.Equal
		previous = key
		switch out.op {
		case "$rank":
			if i == 0 || !tie {
				rank = int32(i + 1)
			}

			outputs[i].Set(out.field, rank)

		case "$denseRank":
			if i == 0 {
				dense = 1
			} else if !tie {
				dense++
			}

			outputs[i].Set(out.field, dense)
		}
	}
	return nil
}

// rankFieldValue evaluates the aggregation field path used by rank. Array
// traversal preserves nested results and skips missing fields, unlike sorting.
func rankFieldValue(doc *types.Document, parts []string) any {
	value, err := doc.Get(parts[0])
	if err != nil || len(parts) == 1 {
		return value
	}

	remaining := parts[1:]
	switch v := value.(type) {
	case *types.Document:
		return rankFieldValue(v, remaining)
	case *types.Array:
		result := types.MakeArray(v.Len())
		for i := range v.Len() {
			if child, ok := must.NotFail(v.Get(i)).(*types.Document); ok {
				if element := rankFieldValue(child, remaining); element != nil {
					result.Append(element)
				}
			}
		}
		return result
	default:
		return nil
	}
}

// computeShift computes the $shift window operator for a sorted partition.
func (s *setWindowFields) computeShift(ctx context.Context, part, outputs []*types.Document, out windowOutput) error {
	spec := out.shift

	for i := range part {
		if err := ctx.Err(); err != nil {
			return err
		}
		target := int64(i) + spec.by
		var value any
		if target >= 0 && target < int64(len(part)) {
			v, found, err := evaluateOperand(ctx, spec.output, part[target])
			if err != nil {
				return err
			}
			if found {
				value = v
			}
		}
		if value == nil {
			if spec.def == nil {
				continue
			}
			value = types.CopyValue(spec.def)
		}
		outputs[i].Set(out.field, value)
	}

	return nil
}

// computeWindowMergeObjects consumes each newly included row once. Its lower
// bound is always unbounded, so merged fields never need to be removed.
func computeWindowMergeObjects(ctx context.Context, part, outputs []*types.Document, out windowOutput) error {
	sortValues, err := frameSortValues(ctx, part, out.window)
	if err != nil {
		return err
	}
	merged := types.MakeDocument(0)
	snapshot := merged.DeepCopy()
	next := 0
	for i := range part {
		if err := ctx.Err(); err != nil {
			return err
		}
		lo, hi, err := frameBounds(i, len(part), out.window, sortValues)
		if err != nil {
			return err
		}
		if lo <= hi && next <= hi {
			for ; next <= hi; next++ {
				if err := ctx.Err(); err != nil {
					return err
				}
				value, err := operators.EvaluateExpressionContext(ctx, out.input, part[next])
				if err != nil {
					return err
				}
				if err := operators.MergeObjectInto(ctx, merged, value, 40400); err != nil {
					return err
				}
			}
			snapshot = merged.DeepCopy()
		}
		outputs[i].Set(out.field, snapshot)
	}
	return nil
}

// computeAccumulator computes a window accumulator (over the default or documents window)
// for a sorted partition.
func (s *setWindowFields) computeAccumulator(ctx context.Context, part, outputs []*types.Document, out windowOutput) error {
	sortValues, err := frameSortValues(ctx, part, out.window)
	if err != nil {
		return err
	}
	if out.window.removesRows() {
		switch out.op {
		case "$sum", "$avg":
			return computeSlidingNumeric(ctx, part, outputs, out, sortValues, &aggregations.SlidingTotal{}, out.op == "$avg")
		case "$stdDevPop", "$stdDevSamp":
			return computeSlidingNumeric(ctx, part, outputs, out, sortValues, &aggregations.SlidingDeviation{}, out.op == "$stdDevSamp")
		}
	}
	var frame accumulators.WindowFrame
	if out.window != nil && (out.selection != nil || out.op == "$push") {
		frame = accumulators.NewWindowFrame(out.selection, out.input, len(part))
	}
	var fullPartition any
	for i := range part {
		if err := ctx.Err(); err != nil {
			return err
		}
		lo, hi, err := frameBounds(i, len(part), out.window, sortValues)
		if err != nil {
			return err
		}

		var windowDocs []*types.Document
		if lo <= hi {
			windowDocs = part[lo : hi+1]
		}

		whole := len(windowDocs) == len(part) && (out.selection != nil || out.op == "$push")
		var value any
		switch {
		case whole && fullPartition != nil:
			value = fullPartition
		case frame != nil:
			value, err = frame(ctx, lo, windowDocs)
		case out.selection != nil:
			it := iterator.Values(iterator.ForSlice(windowDocs))
			value, err = accumulators.AccumulateGroup(ctx, out.selection, it, nil)
		default:
			value, err = computeWindowValue(ctx, out.op, out.input, windowDocs, out.window)
		}
		if err != nil {
			return err
		}
		if whole {
			fullPartition = value
		}
		outputs[i].Set(out.field, value)
	}

	return nil
}

type slidingNumeric interface {
	Add(any)
	Remove(any)
	Result(bool) any
}

// computeSlidingNumeric evaluates each entering operand once and removes the
// same value when it expires. Both bounds advance in partition order.
func computeSlidingNumeric(ctx context.Context, part, outputs []*types.Document, out windowOutput, sortValues []any, total slidingNumeric, variant bool) error {
	values := make([]any, len(part))
	first, next := 0, 0
	for i := range part {
		if err := ctx.Err(); err != nil {
			return err
		}
		lo, hi, err := frameBounds(i, len(part), out.window, sortValues)
		if err != nil {
			return err
		}
		// MongoDB adds entering rows before removing expired ones.
		// The order affects rounding of the second central moment.
		if lo <= hi {
			next = max(next, lo)
			for ; next <= hi; next++ {
				if err := ctx.Err(); err != nil {
					return err
				}
				v, found, err := evaluateOperand(ctx, out.input, part[next])
				if err != nil {
					return err
				}
				if found {
					values[next] = v
					total.Add(v)
				}
			}
		}
		for first < next && (first < lo || lo > hi) {
			if err := ctx.Err(); err != nil {
				return err
			}
			total.Remove(values[first])
			values[first] = nil
			first++
		}
		outputs[i].Set(out.field, total.Result(variant))
	}
	return nil
}

func frameSortValues(ctx context.Context, part []*types.Document, spec *windowSpec) ([]any, error) {
	if spec == nil || spec.rangeFrame == nil {
		return nil, nil
	}
	return spec.rangeFrame.sortValues(ctx, part)
}

func frameBounds(i, length int, spec *windowSpec, sortValues []any) (int, int, error) {
	if sortValues != nil {
		return spec.rangeFrame.bounds(sortValues, i)
	}
	lo, hi := windowRange(i, length, spec)
	return lo, hi, nil
}

// windowRange returns the inclusive [lo, hi] index range of the window for the document
// at index i in a partition of the given length. A nil spec means the whole partition.
func windowRange(i, length int, spec *windowSpec) (int, int) {
	if spec == nil {
		return 0, length - 1
	}

	lo := 0
	if !spec.lower.unbounded {
		lo = i + min(spec.lower.offset, length-i)
	}

	hi := length - 1
	if !spec.upper.unbounded {
		hi = i + min(spec.upper.offset, length-1-i)
	}

	if lo < 0 {
		lo = 0
	}

	if hi > length-1 {
		hi = length - 1
	}

	return lo, hi
}

// removesRows reports whether the lower bound of a window advances.
func (w *windowSpec) removesRows() bool {
	if w == nil {
		return false
	}
	if w.rangeFrame != nil {
		return w.rangeFrame.lower != nil
	}
	return !w.lower.unbounded
}

// computeWindowValue applies a window accumulator over the documents in the window.
func computeWindowValue(ctx context.Context, op string, input any, windowDocs []*types.Document, frame *windowSpec) (any, error) {
	switch op {
	case "$count":
		return int32(len(windowDocs)), nil

	case "$first":
		if len(windowDocs) == 0 {
			return types.Null, nil
		}

		v, found, err := evaluateOperand(ctx, input, windowDocs[0])
		if err != nil {
			return nil, err
		}
		if !found {
			return types.Null, nil
		}

		return v, nil

	case "$last":
		if len(windowDocs) == 0 {
			return types.Null, nil
		}

		v, found, err := evaluateOperand(ctx, input, windowDocs[len(windowDocs)-1])
		if err != nil {
			return nil, err
		}
		if !found {
			return types.Null, nil
		}

		return v, nil

	case "$push":
		arr := types.MakeArray(len(windowDocs))

		for _, doc := range windowDocs {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			v, found, err := evaluateOperand(ctx, input, doc)
			if err != nil {
				return nil, err
			}
			if found {
				arr.Append(v)
			}
		}

		return arr, nil
	}

	values, err := collectOperandValues(ctx, input, windowDocs)
	if err != nil {
		return nil, err
	}

	switch op {
	case "$sum", "$avg":
		var total aggregations.NumericTotal
		for _, value := range values {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			total.Add(value)
		}
		if op == "$avg" {
			return total.Average(), nil
		}
		return total.Sum(), nil

	case "$stdDevPop":
		return aggregations.WindowStandardDeviation(ctx, values, false, frame.removesRows())

	case "$stdDevSamp":
		return aggregations.WindowStandardDeviation(ctx, values, true, frame.removesRows())
	}

	return types.Null, nil
}

// collectOperandValues evaluates the input expression for each document in the window,
// skipping documents where the value does not exist.
func collectOperandValues(ctx context.Context, input any, windowDocs []*types.Document) ([]any, error) {
	values := make([]any, 0, len(windowDocs))

	for _, doc := range windowDocs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		v, found, err := evaluateOperand(ctx, input, doc)
		if err != nil {
			return nil, err
		}
		if found {
			values = append(values, v)
		}
	}

	return values, nil
}

// computeWindowExtremum keeps candidates in best-first order. A newer
// candidate that beats an older one will also expire no earlier.
func computeWindowExtremum(ctx context.Context, part, outputs []*types.Document, out windowOutput) error {
	sortValues, err := frameSortValues(ctx, part, out.window)
	if err != nil {
		return err
	}
	locale := aggregations.ReadCollation(ctx)
	sliding := out.window.removesRows()
	maximum := out.op == "$max"
	type candidate struct {
		index      int
		value, key any
	}
	var queue []candidate
	previousLo, previousHi := 0, -1
	for i := range part {
		if err := ctx.Err(); err != nil {
			return err
		}
		lo, hi, err := frameBounds(i, len(part), out.window, sortValues)
		if err != nil {
			return err
		}
		// Calendar offsets and mixed numeric precision can move a range
		// boundary backwards. Rebuild when expired rows may re-enter.
		if lo < previousLo || hi < previousHi {
			clear(queue)
			queue = queue[:0]
			previousHi = lo - 1
		}
		for len(queue) > 0 && queue[0].index < lo {
			queue[0] = candidate{}
			queue = queue[1:]
		}
		for j := max(lo, previousHi+1); j <= hi; j++ {
			if err := ctx.Err(); err != nil {
				return err
			}
			v, found, err := evaluateOperand(ctx, out.input, part[j])
			if err != nil {
				return err
			}
			if !found || operators.IsNullish(v) {
				continue
			}
			key := locale.Key(v)
			for len(queue) > 0 {
				last := len(queue) - 1
				cmp := types.CompareForAggregation(key, queue[last].key)
				// Sliding maxima take the last equal value. Other extrema
				// keep the first, preserving its original BSON type.
				if maximum && cmp == types.Less || !maximum && cmp == types.Greater || cmp == types.Equal && !(maximum && sliding) {
					break
				}
				queue[last] = candidate{}
				queue = queue[:last]
			}
			if sliding || len(queue) == 0 {
				queue = append(queue, candidate{j, v, key})
			}
		}
		previousLo, previousHi = lo, hi
		var result any = types.Null
		if len(queue) > 0 {
			result = queue[0].value
		}
		outputs[i].Set(out.field, result)
	}
	return nil
}

// toFloat64 converts a numeric value to float64.
func toFloat64(v any) (float64, bool) {
	switch v := v.(type) {
	case float64:
		return v, true
	case int32:
		return float64(v), true
	case int64:
		return float64(v), true
	default:
		return 0, false
	}
}

// evaluateOperand evaluates an operand expression against a document.
// It returns the evaluated value and whether the value exists.
func evaluateOperand(ctx context.Context, expr any, doc *types.Document) (any, bool, error) {
	value, err := operators.EvaluateExpressionPreservingMissingContext(ctx, expr, doc)
	return value, value != nil, err
}

// check interfaces
var (
	_ aggregations.Stage = (*setWindowFields)(nil)
)
