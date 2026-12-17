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

	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

const maxValidationDetailsSize = 64 * 1024

func validationFailure(ctx context.Context, filter, doc *types.Document) error {
	info := types.MakeDocument(2)
	if id, err := doc.Get("_id"); err == nil {
		info.Set("failingDocumentId", id)
	}
	failure := &handlererrors.ValidationFailure{Info: info}
	details := describeQuery(ctx, doc, filter, false, 0)
	if details != nil && bson.DocumentSize(details) <= maxValidationDetailsSize {
		info.Set("details", details)
	}
	return failure
}

func copySchemaAnnotations(schema, out *types.Document) {
	for _, key := range []string{"title", "description"} {
		if v, err := schema.Get(key); err == nil {
			out.Set(key, v)
		}
	}
}

// MongoDB builds the schema matcher in keyword groups, independent of
// BSON input order. The order here is for reporting only. Bounds include
// their exclusivity flags and both property restrictions share one pass.
var schemaFailureOrder = [...]string{
	"pattern", "maxLength", "minLength", "multipleOf", "maximum", "minimum",
	"minItems", "maxItems", "uniqueItems", "items", "additionalItems",
	"properties", "additionalProperties", "patternProperties", "required",
	"minProperties", "maxProperties", "dependencies",
	"allOf", "anyOf", "oneOf", "not", "enum", "type", "bsonType",
}

// Reuse the matcher for independent constraints so diagnostics follow the
// same numeric comparisons and BSON type semantics as the write decision.
func failedSchemaRules(ctx context.Context, schema *types.Document, value any, depth int) *types.Array {
	rules := types.MakeArray(0)
	if depth >= 16 {
		return rules
	}
	obj, _ := value.(*types.Document)
	for _, key := range schemaFailureOrder {
		if !schema.Has(key) {
			continue
		}
		if ctx.Err() != nil {
			break
		}
		arg := must.NotFail(schema.Get(key))
		detail := must.NotFail(types.NewDocument("operatorName", key))
		switch key {
		case "anyOf", "allOf", "oneOf":
			if !describeBranches(ctx, detail, key, arg.(*types.Array), value, depth) {
				continue
			}
		case "not":
			if pass, err := matchJSONSchema(ctx, arg, value); err != nil || !pass {
				continue
			}
			detail.Set("reason", "child expression matched")
		case "items", "additionalItems":
			array, ok := value.(*types.Array)
			if !ok || !describeItems(ctx, detail, schema, key, array, depth) {
				continue
			}
		case "dependencies":
			if obj == nil {
				continue
			}
			failed := types.MakeArray(0)
			deps := arg.(*types.Document)
			for _, name := range deps.Keys() {
				if !obj.Has(name) {
					continue
				}
				entry := must.NotFail(types.NewDocument("conditionalProperty", name))
				switch dep := must.NotFail(deps.Get(name)).(type) {
				case *types.Array:
					missing := missingProperties(obj, dep)
					if missing.Len() == 0 {
						continue
					}
					entry.Set("missingProperties", missing)
				case *types.Document:
					nested := failedSchemaRules(ctx, dep, obj, depth+1)
					if nested.Len() == 0 {
						continue
					}
					entry.Set("details", nested)
				}
				failed.Append(entry)
			}
			if failed.Len() == 0 {
				continue
			}
			detail.Set("failingDependencies", failed)
		case "patternProperties", "additionalProperties":
			if obj != nil && (key == "patternProperties" || !schema.Has("patternProperties")) {
				describeExtraProperties(ctx, schema, obj, depth, rules)
			}
			continue
		case "required":
			if obj == nil {
				continue
			}
			missing := missingProperties(obj, arg.(*types.Array))
			if missing.Len() == 0 {
				continue
			}
			detail.Set("specifiedAs", must.NotFail(types.NewDocument(key, arg)))
			detail.Set("missingProperties", missing)
		case "properties":
			if obj == nil {
				continue
			}
			props := arg.(*types.Document)
			bad := types.MakeArray(0)
			for _, name := range props.Keys() {
				child, err := obj.Get(name)
				if err != nil {
					continue
				}
				sub := must.NotFail(props.Get(name)).(*types.Document)
				nested := failedSchemaRules(ctx, sub, child, depth+1)
				if nested.Len() == 0 {
					continue
				}
				entry := must.NotFail(types.NewDocument("propertyName", name, "details", nested))
				copySchemaAnnotations(sub, entry)
				bad.Append(entry)
			}
			if bad.Len() == 0 {
				continue
			}
			detail.Set("propertiesNotSatisfied", bad)
		case "uniqueItems":
			array, ok := value.(*types.Array)
			if !ok || arg != true {
				continue
			}
			_, duplicate := schemaSet(array)
			if duplicate < 0 {
				continue
			}
			detail.Set("specifiedAs", must.NotFail(types.NewDocument(key, arg)))
			detail.Set("reason", "found a duplicate item")
			detail.Set("consideredValue", array)
			detail.Set("duplicatedValue", must.NotFail(array.Get(duplicate)))
		case "type", "bsonType", "minimum", "maximum", "multipleOf", "pattern", "enum", "minLength", "maxLength", "minItems", "maxItems", "minProperties", "maxProperties":
			spec := must.NotFail(types.NewDocument(key, arg))
			if key == "minimum" || key == "maximum" {
				exclusive := "exclusiveMinimum"
				if key == "maximum" {
					exclusive = "exclusiveMaximum"
				}
				if v, _ := schema.Get(exclusive); v == true {
					spec.Set(exclusive, true)
				}
			}
			if pass, err := matchJSONSchema(ctx, spec, value); pass || err != nil {
				continue
			}
			detail.Set("specifiedAs", spec)
			reason := "comparison failed"
			switch key {
			case "type", "bsonType":
				reason = "type did not match"
			case "minLength", "maxLength":
				reason = "specified string length was not satisfied"
			case "minItems", "maxItems":
				reason = "array did not match specified length"
			case "minProperties", "maxProperties":
				reason = "specified number of properties was not satisfied"
			case "pattern":
				reason = "regular expression did not match"
			case "enum":
				reason = "value was not found in enum"
			case "multipleOf":
				reason = "considered value is not a multiple of the specified value"
			}
			detail.Set("reason", reason)
			// Object size errors report only the count, never the object's contents.
			if key == "minProperties" || key == "maxProperties" {
				detail.Set("numberOfProperties", int32(obj.Len()))
			} else {
				detail.Set("consideredValue", value)
				switch key {
				case "type", "bsonType":
					detail.Set("consideredType", handlerparams.AliasFromType(value))
				case "minItems", "maxItems":
					detail.Set("numberOfItems", int32(value.(*types.Array).Len()))
				}
			}
		default:
			continue
		}
		rules.Append(detail)
	}
	return rules
}

// Determine which branches matched before expanding failures. A matching
// alternative can make all other branch failures irrelevant.
func describeBranches(ctx context.Context, detail *types.Document, key string, branches *types.Array, value any, depth int) bool {
	matches := types.MakeArray(0)
	var failed []int
	for i := range branches.Len() {
		pass, err := matchJSONSchema(ctx, must.NotFail(branches.Get(i)), value)
		if err != nil || pass && key == "anyOf" {
			return false
		}
		if pass {
			matches.Append(int32(i))
		} else {
			failed = append(failed, i)
		}
	}
	if key == "oneOf" && matches.Len() > 0 {
		if matches.Len() == 1 {
			return false
		}
		detail.Set("reason", "more than one subschema matched")
		detail.Set("matchingSchemaIndexes", matches)
		return true
	}
	bad := types.MakeArray(len(failed))
	for _, i := range failed {
		if ctx.Err() != nil {
			return false
		}
		sub := must.NotFail(branches.Get(i)).(*types.Document)
		entry := must.NotFail(types.NewDocument("index", int32(i)))
		copySchemaAnnotations(sub, entry)
		if nested := failedSchemaRules(ctx, sub, value, depth+1); nested.Len() > 0 {
			entry.Set("details", nested)
		}
		bad.Append(entry)
	}
	if bad.Len() == 0 {
		return false
	}
	detail.Set("schemasNotSatisfied", bad)
	return true
}

// Tuple schemas report each failing position. A uniform schema reports
// the first failing element, retaining its original index in the array.
func describeItems(ctx context.Context, detail, schema *types.Document, key string, array *types.Array, depth int) bool {
	items, _ := schema.Get("items")
	tuple, _ := items.(*types.Array)
	start := 0
	if key == "additionalItems" {
		if tuple == nil || tuple.Len() >= array.Len() {
			return false
		}
		start = tuple.Len()
		items = must.NotFail(schema.Get(key))
		if allow, ok := items.(bool); ok {
			if allow {
				return false
			}
			extra := types.MakeArray(array.Len() - start)
			for i := start; i < array.Len(); i++ {
				extra.Append(must.NotFail(array.Get(i)))
			}
			detail.Set("specifiedAs", must.NotFail(types.NewDocument(key, false)))
			detail.Set("reason", "found additional items")
			detail.Set("additionalItems", extra)
			return true
		}
		tuple = nil
	}
	bad := types.MakeArray(0)
	for i := start; i < array.Len(); i++ {
		if tuple != nil {
			if i >= tuple.Len() {
				break
			}
			items = must.NotFail(tuple.Get(i))
		}
		sub := items.(*types.Document)
		child := must.NotFail(array.Get(i))
		pass, err := matchJSONSchema(ctx, sub, child)
		if err != nil {
			return false
		}
		if pass {
			continue
		}
		entry := detail
		if tuple != nil {
			entry = types.MakeDocument(2)
		}
		copySchemaAnnotations(sub, entry)
		entry.Set("itemIndex", int32(i))
		if nested := failedSchemaRules(ctx, sub, child, depth+1); nested.Len() > 0 {
			entry.Set("details", nested)
		}
		if tuple == nil {
			reason := "At least one item did not match the sub-schema"
			if key == "additionalItems" {
				reason = "At least one additional item did not match the sub-schema"
			}
			detail.Set("reason", reason)
			return true
		}
		bad.Append(entry)
	}
	if bad.Len() == 0 {
		return false
	}
	detail.Set("details", bad)
	return true
}

func missingProperties(obj *types.Document, list *types.Array) *types.Array {
	missing := types.MakeArray(0)

	for i := 0; i < list.Len(); i++ {
		name := must.NotFail(list.Get(i)).(string)
		if !obj.Has(name) {
			missing.Append(name)
		}
	}
	return missing
}

// Collect both kinds of errors in one matcher pass. An empty regex is a
// valid pattern, so only a nil pattern denotes an additional property.
func describeExtraProperties(ctx context.Context, schema, obj *types.Document, depth int, rules *types.Array) {
	// One field may fail every pattern. Stop expanding the cross product
	// once the resulting details would exceed the reply limit.
	var patternBytes int64
	patterns := types.MakeArray(0)
	extras := types.MakeArray(0)
	var additional *types.Document
	_, err := matchSchemaExtraProperties(ctx, schema, obj, func(name string, pattern *string, sub *types.Document) {
		if sub == nil {
			extras.Append(name)
			return
		}
		if patternBytes > maxValidationDetailsSize || pattern == nil && additional != nil {
			return
		}
		child := must.NotFail(obj.Get(name))
		nested := failedSchemaRules(ctx, sub, child, depth+1)
		if pattern != nil {
			entry := must.NotFail(types.NewDocument("propertyName", name, "regexMatched", *pattern, "details", nested))
			copySchemaAnnotations(sub, entry)
			patternBytes += bson.DocumentSize(entry)
			patterns.Append(entry)
			return
		}
		additional = must.NotFail(types.NewDocument("operatorName", "additionalProperties",
			"reason", "at least one additional property did not match the subschema",
			"failingProperty", name, "details", nested))
		copySchemaAnnotations(sub, additional)
	})
	if err != nil {
		return
	}
	if extras.Len() > 0 {
		spec := must.NotFail(types.NewDocument("additionalProperties", false))
		additional = must.NotFail(types.NewDocument("operatorName", "additionalProperties", "specifiedAs", spec, "additionalProperties", extras))
	}
	if additional != nil {
		rules.Append(additional)
	}
	if patterns.Len() > 0 {
		rules.Append(must.NotFail(types.NewDocument("operatorName", "patternProperties", "details", patterns)))
	}
}
