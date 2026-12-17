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

func validationFailure(ctx context.Context, filter, doc *types.Document) error {
	info := types.MakeDocument(2)
	if id, err := doc.Get("_id"); err == nil {
		info.Set("failingDocumentId", id)
	}
	failure := &handlererrors.ValidationFailure{Info: info}
	raw, _ := filter.Get("$jsonSchema")
	schema, ok := raw.(*types.Document)
	if !ok || filter.Len() != 1 {
		return failure
	}
	details := must.NotFail(types.NewDocument("operatorName", "$jsonSchema"))
	copySchemaAnnotations(schema, details)
	rules := failedSchemaRules(ctx, schema, doc, 0)
	if rules.Len() > 0 {
		details.Set("schemaRulesNotSatisfied", rules)
		if bson.DocumentSize(details) <= 64*1024 {
			info.Set("details", details)
		}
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

// Reuse the matcher for independent constraints so diagnostics follow the
// same numeric comparisons and BSON type semantics as the write decision.
func failedSchemaRules(ctx context.Context, schema *types.Document, value any, depth int) *types.Array {
	rules := types.MakeArray(0)
	if depth >= 16 {
		return rules
	}
	obj, _ := value.(*types.Document)
	for _, key := range schema.Keys() {
		if ctx.Err() != nil {
			break
		}
		arg := must.NotFail(schema.Get(key))
		detail := must.NotFail(types.NewDocument("operatorName", key))
		switch key {
		case "required":
			if obj == nil {
				continue
			}
			missing := types.MakeArray(0)
			list := arg.(*types.Array)
			for i := 0; i < list.Len(); i++ {
				name := must.NotFail(list.Get(i)).(string)
				if !obj.Has(name) {
					missing.Append(name)
				}
			}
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
		case "type", "bsonType", "minimum", "maximum", "multipleOf", "pattern", "enum", "minLength", "maxLength", "minItems", "maxItems", "minProperties", "maxProperties", "uniqueItems":
			spec := must.NotFail(types.NewDocument(key, arg))
			if key == "minimum" || key == "maximum" {
				exclusive := "exclusiveMinimum"
				if key == "maximum" {
					exclusive = "exclusiveMaximum"
				}
				if v, err := schema.Get(exclusive); err == nil {
					spec.Set(exclusive, v)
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
				detail.Set("consideredType", handlerparams.AliasFromType(value))
			case "pattern":
				reason = "regular expression did not match"
			case "enum":
				reason = "value was not found in enum"
			case "multipleOf":
				reason = "considered value is not a multiple of the specified value"
			case "uniqueItems":
				reason = "found a duplicate item"
			}
			detail.Set("reason", reason)
			detail.Set("consideredValue", value)
		default:
			continue
		}
		rules.Append(detail)
	}
	return rules
}
