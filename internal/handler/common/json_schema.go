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
	"cmp"
	"context"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func schemaNumber(v any) bool {
	switch v.(type) {
	case int32, int64, float64, types.Decimal128:
		return true
	}
	return false
}

func schemaNaN(v any) bool {
	switch v := v.(type) {
	case float64:
		return math.IsNaN(v)
	case types.Decimal128:
		return v.IsNaN()
	}
	return false
}

// MongoDB converts both operands to Decimal128 before checking the
// remainder. Only BSON doubles round to 15 significant decimal digits.
// Keep integer and decimal operands exact, including subnormal decimals.
func schemaDecimal(v any) (*big.Rat, bool) {
	switch n := v.(type) {
	case int32:
		return new(big.Rat).SetInt64(int64(n)), true
	case int64:
		return new(big.Rat).SetInt64(n), true
	case float64:
		return new(big.Rat).SetString(strconv.FormatFloat(n, 'e', 14, 64))
	case types.Decimal128:
		return new(big.Rat).SetString(n.String())
	default:
		return nil, false
	}
}

// A nil value visits the schema for syntax checks only. BSON null has its
// own type. Check nested schemas even for absent fields and empty arrays.
func matchJSONSchema(ctx context.Context, raw, value any) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	schema, ok := raw.(*types.Document)
	if !ok {
		return false, handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch, "$jsonSchema must be an object")
	}
	obj, _ := value.(*types.Document)
	array, _ := value.(*types.Array)
	text, isString := value.(string)
	matched := true
	for _, key := range schema.Keys() {
		arg := must.NotFail(schema.Get(key))
		invalid := func(code handlererrors.ErrorCode) (bool, error) {
			return false, handlererrors.NewCommandErrorMsg(code, "Invalid $jsonSchema keyword: "+key)
		}
		flag, isBool := arg.(bool)
		list, isList := arg.(*types.Array)
		switch key {
		case "description", "title":
			if _, ok := arg.(string); !ok {
				return invalid(handlererrors.ErrTypeMismatch)
			}
		case "bsonType", "type", "required":
			if key != "required" {
				if schema.Has("type") && schema.Has("bsonType") {
					return invalid(handlererrors.ErrFailedToParse)
				}
				if !isList {
					list = must.NotFail(types.NewArray(arg))
				}
			} else if !isList {
				return invalid(handlererrors.ErrTypeMismatch)
			}
			if list.Len() == 0 {
				return invalid(handlererrors.ErrFailedToParse)
			}
			seen := map[string]bool{}
			found := false
			for i := range list.Len() {
				name, ok := must.NotFail(list.Get(i)).(string)
				if !ok {
					return invalid(handlererrors.ErrTypeMismatch)
				}
				if seen[name] {
					return invalid(handlererrors.ErrFailedToParse)
				}
				seen[name] = true
				if key == "required" {
					if obj != nil && !obj.Has(name) {
						matched = false
					}
					continue
				}
				if key == "type" {
					switch name {
					case "boolean":
						name = "bool"
					case "null", "number", "string", "object", "array":
					case "integer":
						return invalid(handlererrors.ErrFailedToParse)
					default:
						return invalid(handlererrors.ErrBadValue)
					}
				} else if _, err := handlerparams.ParseTypeCode(name); err != nil {
					return false, err
				}
				if value != nil && (name == handlerparams.AliasFromType(value) || name == "number" && schemaNumber(value)) {
					found = true
				}
			}
			if key != "required" && value != nil && !found {
				matched = false
			}
		case "properties", "dependencies":
			props, ok := arg.(*types.Document)
			if !ok {
				return invalid(handlererrors.ErrTypeMismatch)
			}
			for _, name := range props.Keys() {
				var child any
				if obj != nil {
					child, _ = obj.Get(name)
				}
				sub := must.NotFail(props.Get(name))
				if key == "dependencies" {
					if child != nil {
						child = obj
					}
					if fields, ok := sub.(*types.Array); ok {
						sub = must.NotFail(types.NewDocument("required", fields))
					}
				}
				pass, err := matchJSONSchema(ctx, sub, child)
				if err != nil {
					return false, err
				}
				if child != nil && !pass {
					matched = false
				}
			}
		case "patternProperties", "additionalProperties":
			// Process these together once, regardless of keyword order.
			if key == "additionalProperties" && schema.Has("patternProperties") {
				continue
			}
			pass, err := matchSchemaExtraProperties(ctx, schema, obj, nil)
			if err != nil {
				return false, err
			}
			matched = matched && pass
		case "items":
			if !isList {
				if _, err := matchJSONSchema(ctx, arg, nil); err != nil {
					return false, err
				}
				if array != nil {
					for i := range array.Len() {
						pass, err := matchJSONSchema(ctx, arg, must.NotFail(array.Get(i)))
						if err != nil {
							return false, err
						}
						matched = matched && pass
					}
				}
				break
			}
			for i := range list.Len() {
				var child any
				if array != nil && i < array.Len() {
					child = must.NotFail(array.Get(i))
				}
				pass, err := matchJSONSchema(ctx, must.NotFail(list.Get(i)), child)
				if err != nil {
					return false, err
				}
				if child != nil && !pass {
					matched = false
				}
			}
		case "additionalItems":
			if !isBool {
				if _, err := matchJSONSchema(ctx, arg, nil); err != nil {
					return false, err
				}
			}
			items, _ := schema.Get("items")
			if tuple, ok := items.(*types.Array); ok && array != nil {
				for i := tuple.Len(); i < array.Len(); i++ {
					if isBool {
						matched = matched && flag
						break
					}
					pass, err := matchJSONSchema(ctx, arg, must.NotFail(array.Get(i)))
					if err != nil {
						return false, err
					}
					matched = matched && pass
				}
			}
		case "minLength", "maxLength", "minItems", "maxItems", "minProperties", "maxProperties":
			limit, exact, ok := types.NumericInt64Ceiling(arg)
			if !ok || !exact || limit < 0 {
				return invalid(handlererrors.ErrFailedToParse)
			}
			var n int
			switch key[3:] {
			case "Length":
				if !isString {
					continue
				}
				n = utf8.RuneCountInString(text)
			case "Items":
				if array == nil {
					continue
				}
				n = array.Len()
			case "Properties":
				if obj == nil {
					continue
				}
				n = obj.Len()
			}
			if strings.HasPrefix(key, "min") {
				matched = matched && int64(n) >= limit
			} else {
				matched = matched && int64(n) <= limit
			}
		case "pattern":
			pattern, ok := arg.(string)
			if !ok {
				return invalid(handlererrors.ErrTypeMismatch)
			}
			if isString || value == nil {
				pass, err := filterFieldRegex(ctx, text, types.Regex{Pattern: pattern})
				if err != nil {
					return false, err
				}
				matched = matched && pass
			}
		case "exclusiveMinimum", "exclusiveMaximum":
			if !isBool {
				return invalid(handlererrors.ErrTypeMismatch)
			}
			if !schema.Has(strings.ToLower(key[9:])) {
				return invalid(handlererrors.ErrFailedToParse)
			}
		case "minimum", "maximum":
			if !schemaNumber(arg) {
				return invalid(handlererrors.ErrTypeMismatch)
			}
			if schemaNumber(value) {
				exclusive, _ := schema.Get("exclusive" + strings.ToUpper(key[:1]) + key[1:])
				// Range predicates only match NaN against NaN at an inclusive bound.
				if schemaNaN(value) || schemaNaN(arg) {
					matched = matched && exclusive != true && schemaNaN(value) && schemaNaN(arg)
					continue
				}
				cmp := types.Compare(value, arg)
				if cmp == types.Equal && exclusive == true || key == "minimum" && cmp == types.Less || key == "maximum" && cmp == types.Greater {
					matched = false
				}
			}
		case "multipleOf":
			if !schemaNumber(arg) {
				return invalid(handlererrors.ErrTypeMismatch)
			}
			divisor, ok := schemaDecimal(arg)
			if !ok {
				if types.Compare(arg, int32(0)) == types.Less && !schemaNaN(arg) {
					return invalid(handlererrors.ErrFailedToParse)
				}
				return invalid(handlererrors.ErrBadValue)
			}
			if divisor.Sign() <= 0 {
				return invalid(handlererrors.ErrFailedToParse)
			}
			if schemaNumber(value) {
				n, ok := schemaDecimal(value)
				matched = matched && ok && n.Quo(n, divisor).IsInt()
			}
		case "uniqueItems", "enum":
			if key == "uniqueItems" {
				if !isBool {
					return invalid(handlererrors.ErrTypeMismatch)
				}
				if !flag || array == nil {
					continue
				}
				list = array
			} else {
				if !isList {
					return invalid(handlererrors.ErrTypeMismatch)
				}
				if list.Len() == 0 {
					return invalid(handlererrors.ErrFailedToParse)
				}
			}
			values, duplicate := schemaSet(list)
			if duplicate >= 0 {
				if key == "enum" {
					return invalid(handlererrors.ErrFailedToParse)
				}
				matched = false
			}
			if key == "enum" && value != nil {
				_, found := slices.BinarySearchFunc(values, schemaOrderedValue(value), func(item schemaItem, target any) int {
					return int(types.CompareForAggregation(item.value, target))
				})
				matched = matched && found
			}
		case "not":
			pass, err := matchJSONSchema(ctx, arg, value)
			if err != nil {
				return false, err
			}
			matched = matched && !pass
		case "anyOf", "allOf", "oneOf":
			if !isList {
				return invalid(handlererrors.ErrTypeMismatch)
			}
			if list.Len() == 0 {
				return invalid(handlererrors.ErrBadValue)
			}
			count := 0
			for i := range list.Len() {
				pass, err := matchJSONSchema(ctx, must.NotFail(list.Get(i)), value)
				if err != nil {
					return false, err
				}
				if pass {
					count++
				}
			}
			if key == "anyOf" && count == 0 || key == "allOf" && count != list.Len() || key == "oneOf" && count != 1 {
				matched = false
			}
		default:
			return false, handlererrors.NewCommandErrorMsg(handlererrors.ErrFailedToParse, "Unknown $jsonSchema keyword: "+key)
		}
	}
	return matched, nil
}

type schemaItem struct {
	value any
	index int
}

// schemaSet orders values for enum lookup and returns the first repeated
// position in the input, or -1. Break ties by position so that each group
// of equal values contributes its second occurrence, in original BSON form.
func schemaSet(list *types.Array) ([]schemaItem, int) {
	values := make([]schemaItem, list.Len())
	for i := range list.Len() {
		values[i] = schemaItem{schemaOrderedValue(must.NotFail(list.Get(i))), i}
	}
	slices.SortFunc(values, func(a, b schemaItem) int {
		if order := types.CompareForAggregation(a.value, b.value); order != types.Equal {
			return int(order)
		}
		return cmp.Compare(a.index, b.index)
	})
	first := -1
	for i := 1; i < len(values); i++ {
		if (first < 0 || values[i].index < first) && types.CompareForAggregation(values[i-1].value, values[i].value) == types.Equal {
			first = values[i].index
		}
	}
	return values, first
}

// JSON Schema equality ignores property order but retains array order.
func schemaOrderedValue(value any) any {
	switch v := value.(type) {
	case *types.Document:
		keys := v.Keys()
		slices.Sort(keys)
		out := types.MakeDocument(len(keys))
		for _, key := range keys {
			out.Set(key, schemaOrderedValue(must.NotFail(v.Get(key))))
		}
		return out
	case *types.Array:
		out := types.MakeArray(v.Len())
		for i := range v.Len() {
			out.Append(schemaOrderedValue(must.NotFail(v.Get(i))))
		}
		return out
	default:
		return value
	}
}

// All matching patterns apply, including to explicitly named properties.
// Only unmatched, unnamed fields are subject to additionalProperties.
// When provided, report receives each failed constraint in schema order.
func matchSchemaExtraProperties(ctx context.Context, schema, obj *types.Document,
	report func(name string, pattern *string, sub *types.Document),
) (bool, error) {
	props, _ := schema.Get("properties")
	known, _ := props.(*types.Document)
	extra, _ := schema.Get("additionalProperties")
	allow, isBool := extra.(bool)
	if extra != nil && !isBool {
		if _, err := matchJSONSchema(ctx, extra, nil); err != nil {
			return false, err
		}
	}
	covered := map[string]bool{}
	matched := true
	if raw, _ := schema.Get("patternProperties"); raw != nil {
		patterns, ok := raw.(*types.Document)
		if !ok {
			return false, handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch, "patternProperties must be an object")
		}
		for _, pattern := range patterns.Keys() {
			sub := must.NotFail(patterns.Get(pattern))
			if _, err := matchJSONSchema(ctx, sub, nil); err != nil {
				return false, err
			}
			regex := types.Regex{Pattern: pattern}
			re, err := regex.Compile()
			if err != nil {
				return false, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, err.Error())
			}
			for _, name := range obj.Keys() {
				ok, err := re.MatchStringContext(ctx, name)
				if err != nil {
					return false, err
				}
				if !ok {
					continue
				}
				covered[name] = true
				pass, err := matchJSONSchema(ctx, sub, must.NotFail(obj.Get(name)))
				if err != nil {
					return false, err
				}
				if !pass && report != nil {
					report(name, &pattern, sub.(*types.Document))
				}
				matched = matched && pass
			}
		}
	}
	if extra == nil || allow {
		return matched, nil
	}
	for _, name := range obj.Keys() {
		if covered[name] || known != nil && known.Has(name) {
			continue
		}
		if isBool {
			if report == nil {
				return false, nil
			}
			report(name, nil, nil)
			matched = false
			continue
		}
		pass, err := matchJSONSchema(ctx, extra, must.NotFail(obj.Get(name)))
		if err != nil {
			return false, err
		}
		if !pass && report != nil {
			report(name, nil, extra.(*types.Document))
		}
		matched = matched && pass
	}
	return matched, nil
}
