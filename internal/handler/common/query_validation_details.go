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
	"slices"
	"strconv"
	"strings"

	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// Multiple predicates on one field share the surrounding implicit AND.
// Regex options modify the regex and never consume a separate clause index.
func splitFieldClauses(key string, predicates *types.Document) []any {
	count := predicates.Len()
	if predicates.Has("$options") && predicates.Has("$regex") {
		count--
	}
	if count < 2 || !strings.HasPrefix(predicates.Keys()[0], "$") {
		return nil
	}
	children := make([]any, 0, count)
	for _, name := range predicates.Keys() {
		if name == "$options" {
			continue
		}
		child := must.NotFail(types.NewDocument(name, must.NotFail(predicates.Get(name))))
		if name == "$regex" && predicates.Has("$options") {
			child.Set("$options", must.NotFail(predicates.Get("$options")))
		}
		children = append(children, must.NotFail(types.NewDocument(key, child)))
	}
	return children
}

// A rejected validator normally reports failed predicates. Negations
// instead explain the matching children that caused rejection.
func describeQuery(ctx context.Context, doc, filter *types.Document, matched bool, depth int) *types.Document {
	if depth >= 16 || ctx.Err() != nil || filter.Len() == 0 {
		return nil
	}
	if filter.Len() > 1 {
		children := types.MakeArray(filter.Len())
		for _, key := range filter.Keys() {
			arg := must.NotFail(filter.Get(key))
			if predicates, ok := arg.(*types.Document); ok && !strings.HasPrefix(key, "$") {
				if parts := splitFieldClauses(key, predicates); parts != nil {
					children.Append(parts...)
					continue
				}
			}
			child := must.NotFail(types.NewDocument(key, arg))
			// Implicit conjunctions split the original predicate into new documents.
			if trace, _ := ctx.Value(validationTraceKey{}).(*validationTrace); trace != nil {
				if result, ok := trace.results[validationClause{filter, key}]; ok {
					trace.results[validationClause{child, key}] = result
				}
			}
			children.Append(child)
		}
		return describeLogical(ctx, doc, "$and", children, matched, depth)
	}
	key := filter.Keys()[0]
	arg := must.NotFail(filter.Get(key))
	detail := must.NotFail(types.NewDocument("operatorName", key))
	switch key {
	case "$and", "$or", "$nor":
		children, ok := arg.(*types.Array)
		if !ok {
			return nil
		}
		return describeLogical(ctx, doc, key, children, matched, depth)
	case "$expr", "$sampleRate":
		trace, _ := ctx.Value(validationTraceKey{}).(*validationTrace)
		if trace == nil {
			return nil
		}
		result, ok := trace.results[validationClause{filter, key}]
		if !ok {
			return nil
		}
		detail.Set("specifiedAs", filter)
		if result.err != nil {
			detail.Set("reason", "failed to evaluate aggregation expression")
			var ce *handlererrors.CommandError
			if errors.As(result.err, &ce) {
				detail.Set("details", must.NotFail(types.NewDocument("code", int32(ce.Code()), "codeName", ce.Code().WireName(), "errmsg", ce.Err().Error())))
			}
			return detail
		}
		reason := "expression did not match"
		if matched {
			reason = "expression did match"
		}
		detail.Set("reason", reason)
		if result.value != nil {
			detail.Set("expressionResult", result.value)
		}
		return detail
	case "$jsonSchema":
		schema, ok := arg.(*types.Document)
		if !ok {
			return nil
		}
		copySchemaAnnotations(schema, detail)
		if matched {
			detail.Set("reason", "schema matched")
			return detail
		}
		rules := failedSchemaRules(ctx, schema, doc, depth)
		if rules.Len() == 0 {
			return nil
		}
		detail.Set("schemaRulesNotSatisfied", rules)
		return detail
	}
	if strings.HasPrefix(key, "$") {
		return nil
	}
	op := "$eq"
	if predicates, ok := arg.(*types.Document); ok && predicates.Len() > 0 && strings.HasPrefix(predicates.Keys()[0], "$") {
		op = predicates.Keys()[0]
		if children := splitFieldClauses(key, predicates); children != nil {
			clauses := must.NotFail(types.NewArray(children...))
			return describeLogical(ctx, doc, "$and", clauses, matched, depth)
		}
		if predicates.Has("$regex") {
			op = "$regex"
		}
		if op == "$not" {
			sub := must.NotFail(types.NewDocument(key, must.NotFail(predicates.Get(op))))
			nested := describeQuery(ctx, doc, sub, !matched, depth+1)
			if nested == nil {
				return nil
			}
			return must.NotFail(types.NewDocument("operatorName", op, "details", nested))
		}
	} else if _, ok := arg.(types.Regex); ok {
		op = "$regex"
	}
	return describeField(doc, filter, key, op, matched)
}

// During diagnostic replay an exception explains a rejection under either
// polarity. Keep it distinct from skipped clauses and ordinary false results.
var errValidationExpression = errors.New("recorded validation expression error")

func describeLogical(ctx context.Context, doc *types.Document, op string, children *types.Array, matched bool, depth int) *types.Document {
	if op == "$nor" {
		matched = !matched
	}
	var size int64
	clauses := types.MakeArray(0)
	for i := range children.Len() {
		child, ok := must.NotFail(children.Get(i)).(*types.Document)
		if !ok || ctx.Err() != nil {
			return nil
		}
		if ctx.Value(validationTraceKey{}) == nil && !repeatableClause(child) {
			continue
		}
		pass, err := FilterDocumentContext(ctx, doc, child)
		if !errors.Is(err, errValidationExpression) && (err != nil || pass != matched) {
			continue
		}
		nested := describeQuery(ctx, doc, child, matched, depth+1)
		if nested != nil {
			size += bson.DocumentSize(nested)
			if size > maxValidationDetailsSize {
				return nil
			}
			clauses.Append(must.NotFail(types.NewDocument("index", int32(i), "details", nested)))
		}
	}
	if clauses.Len() == 0 {
		return nil
	}
	key := "clausesNotSatisfied"
	if matched {
		key = "clausesSatisfied"
	}
	return must.NotFail(types.NewDocument("operatorName", op, key, clauses))
}

// MongoDB limits the values reported for each predicate independently.
// This sample is taken after matching, never during the write decision.
const maxConsideredValues = 10

type validationSample struct {
	values                     *types.Array
	found, truncated, geometry bool
}

func isValidationGeometry(v any) bool {
	if doc, ok := v.(*types.Document); ok && doc.Has("type") {
		var shape geoIntersectionShape
		return shape.addGeoJSON(doc, false)
	}
	_, _, ok := geoPosition(v, true)
	return ok
}

// Walk in path order and stop at the first unreported value. Empty
// arrays establish that the path exists but contribute no scalar values.
func sampleValidationValues(doc *types.Document, path types.Path, op string) validationSample {
	sample := validationSample{values: types.MakeArray(0)}
	whole := op == "$all" || op == "$size" || op == "$elemMatch"
	geo := op == "$geoWithin" || op == "$within" || op == "$geoIntersects"
	add := func(v any) {
		if sample.values.Len() == maxConsideredValues {
			sample.truncated = true
			return
		}
		sample.values.Append(v)
		if geo && !sample.geometry {
			sample.geometry = isValidationGeometry(v)
		}
	}
	var visit func(any, []string, bool)
	visit = func(value any, parts []string, indexed bool) {
		if len(parts) == 0 {
			sample.found = true
			if op == "$exists" {
				return
			}
			if array, ok := value.(*types.Array); ok && !whole && !indexed {
				// A legacy coordinate pair is a point even though the
				// diagnostic displays the coordinates separately.
				if geo && sample.values.Len() < maxConsideredValues && !sample.geometry {
					sample.geometry = isValidationGeometry(array)
				}
				for i := 0; i < array.Len() && !sample.truncated; i++ {
					add(must.NotFail(array.Get(i)))
				}
			} else {
				add(value)
			}
			return
		}
		part := parts[0]
		field := func(d *types.Document) {
			if v, err := d.Get(part); err == nil {
				visit(v, parts[1:], false)
			}
		}
		switch v := value.(type) {
		case *types.Document:
			field(v)
		case *types.Array:
			index, err := strconv.Atoi(part)
			if err != nil || strconv.Itoa(index) != part {
				index = -1
			}
			for i := range v.Len() {
				item := must.NotFail(v.Get(i))
				// A numeric component matches both document fields and
				// an array slot. Fields precede the slot at the same offset.
				if d, ok := item.(*types.Document); ok {
					field(d)
				}
				if i == index && !sample.truncated {
					visit(item, parts[1:], true)
				}
				if sample.truncated || op == "$exists" && sample.found {
					return
				}
			}
		}
	}
	visit(doc, path.Slice(), false)
	return sample
}

func describeField(doc, filter *types.Document, key, op string, matched bool) *types.Document {
	path, err := types.NewPathFromString(key)
	if err != nil {
		return nil
	}
	sample := sampleValidationValues(doc, path, op)
	detail := must.NotFail(types.NewDocument("operatorName", op, "specifiedAs", filter))
	if op == "$all" {
		predicate := must.NotFail(filter.Get(key)).(*types.Document)
		if operands, ok := must.NotFail(predicate.Get(op)).(*types.Array); ok && operands.Len() == 0 {
			detail.Set("reason", "expression always evaluates to false")
			return detail
		}
	}
	if op == "$exists" {
		reason := "path does not exist"
		if sample.found {
			reason = "path does exist"
		}
		detail.Set("reason", reason)
		return detail
	}
	if !sample.found {
		detail.Set("reason", "field was missing")
		return detail
	}
	var reason string
	var expected []string
	switch op {
	case "$all", "$size", "$elemMatch":
		if op != "$all" {
			expected = []string{"array"}
		}
		switch op {
		case "$all":
			reason = "array did not contain all specified values"
			if matched {
				reason = "array did contain all specified values"
			}
		case "$size":
			reason = "array length was not equal to given size"
			if matched {
				reason = "array length was equal to given size"
			}
		case "$elemMatch":
			reason = "array did not satisfy the child predicate"
			if matched {
				reason = "array did satisfy the child predicate"
			}
		}
	case "$geoWithin", "$within", "$geoIntersects":
		switch {
		case !matched && !sample.geometry:
			reason = "could not find a valid geometry at the given path"
		case op == "$geoIntersects" && matched:
			reason = "at least one of considered geometries intersected the expression’s geometry"
		case op == "$geoIntersects":
			reason = "none of the considered geometries intersected the expression’s geometry"
		case matched:
			reason = "at least one of considered geometries was contained within the expression’s geometry"
		default:
			reason = "none of the considered geometries were contained within the expression’s geometry"
		}
	case "$mod":
		expected = []string{"decimal", "double", "int", "long"}
		reason = "$mod did not evaluate to expected remainder"
		if matched {
			reason = "$mod did evaluate to expected remainder"
		}
	case "$bitsAllClear", "$bitsAnyClear", "$bitsAllSet", "$bitsAnySet":
		expected = []string{"binData", "decimal", "double", "int", "long"}
		reason = "bitwise operator failed to match"
		if matched {
			reason = "bitwise operator matched successfully"
		}

	case "$gt", "$gte", "$lt", "$lte", "$eq", "$ne":
		reason = "comparison failed"
		if matched != (op == "$ne") {
			reason = "comparison succeeded"
		}
	case "$in", "$nin":
		reason = "no matching value found in array"
		if matched != (op == "$nin") {
			reason = "matching value found in array"
		}
	case "$type":
		reason = "type did not match"
		if matched {
			reason = "type did match"
		}
	case "$regex":
		expected = []string{"regex", "string", "symbol"}
		reason = "regular expression did not match"
		if matched {
			reason = "regular expression did match"
		}
	default:
		return nil
	}
	detail.Set("reason", reason)
	considered := sample.values
	if considered.Len() == 1 {
		v := must.NotFail(considered.Get(0))
		detail.Set("consideredValue", v)
	} else {
		detail.Set("consideredValues", considered)
		if sample.truncated {
			detail.Set("consideredValuesTruncated", true)
		}
	}
	if op == "$type" || len(expected) > 0 {
		describeConsideredTypes(detail, considered, expected)
	}
	return detail
}

// A mixed array fails on the predicate itself if any candidate has a
// compatible type. Only report a type mismatch when none are eligible.
func describeConsideredTypes(detail *types.Document, values *types.Array, expected []string) {
	aliases := make([]string, 0, 4)
	for i := range values.Len() {
		alias := handlerparams.AliasFromType(must.NotFail(values.Get(i)))
		if slices.Contains(expected, alias) {
			return
		}
		if !slices.Contains(aliases, alias) {
			aliases = append(aliases, alias)
		}
	}
	setTypes := func(key string, names []string) {
		if len(names) == 1 {
			detail.Set(key, names[0])
			return
		}
		list := types.MakeArray(len(names))
		for _, name := range names {
			list.Append(name)
		}
		detail.Set(key+"s", list)
	}
	slices.Sort(aliases)
	if len(aliases) > 0 {
		setTypes("consideredType", aliases)
	}
	if len(expected) > 0 {
		detail.Set("reason", "type did not match")
		setTypes("expectedType", expected)
	}
}

// Diagnostic evaluation must not sample a second time or execute an
// expression whose result could differ from the original write decision.
func repeatableClause(filter *types.Document) bool {
	for _, key := range filter.Keys() {
		switch key {
		case "$expr", "$sampleRate", "$where":
			return false
		case "$and", "$or", "$nor":
			children, ok := must.NotFail(filter.Get(key)).(*types.Array)
			if !ok {
				return false
			}
			for i := range children.Len() {
				child, ok := must.NotFail(children.Get(i)).(*types.Document)
				if !ok || !repeatableClause(child) {
					return false
				}
			}
		}
	}
	return true
}

// A validation trace belongs to one post-image. Clause identity includes
// the parent filter because separate branches may have identical operands.
type validationTraceKey struct{}
type validationClause struct {
	filter *types.Document
	key    string
}
type validationResult struct {
	value any
	err   error
}
type validationTrace struct {
	results map[validationClause]validationResult
	replay  bool
}

func (t *validationTrace) evaluate(ctx context.Context, doc, filter *types.Document, key string, arg any) (bool, error) {
	clause := validationClause{filter, key}
	if t.replay {
		result, ok := t.results[clause]
		if !ok {
			return false, errors.New("validation clause was short-circuited")
		}
		if result.err != nil {
			return false, errValidationExpression
		}
		return operators.IsTruthy(result.value), nil
	}
	var result validationResult
	if key == "$expr" {
		// Evaluate the actual document once. A preliminary evaluation with
		// no document reports valid field operands as missing.
		result.value, result.err = operators.EvaluateExpressionPreservingMissingContext(ctx, arg, doc)
	} else {
		result.value, result.err = filterOperator(ctx, doc, key, arg)
	}
	t.results[clause] = result
	return result.err == nil && operators.IsTruthy(result.value), result.err
}
