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
	"log/slog"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
)

// ParseValidation checks collection options before any metadata change.
func ParseValidation(doc *types.Document) (backends.ValidationOptions, error) {
	var result backends.ValidationOptions
	if doc.Has("validator") {
		filter, err := GetRequiredParam[*types.Document](doc, "validator")
		if err != nil {
			return result, err
		}
		if err := ValidateMatchFilter(filter); err != nil {
			return result, err
		}
		if err := ValidateGraphLookupFilter(filter); err != nil {
			return result, err
		}
		data, err := sjson.Marshal(filter)
		if err != nil {
			return result, err
		}
		result.Validator = string(data)
	}
	if doc.Has("validationLevel") {
		level, err := GetRequiredParam[string](doc, "validationLevel")
		if err != nil {
			return result, err
		}
		switch level {
		case "off", "moderate", "strict":
			result.Level = level
		default:
			return result, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "Unknown validationLevel: "+level)
		}
	}
	if doc.Has("validationAction") {
		action, err := GetRequiredParam[string](doc, "validationAction")
		if err != nil {
			return result, err
		}
		switch action {
		case "error", "warn":
			result.Action = action
		default:
			return result, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "Unknown validationAction: "+action)
		}
	}
	return result, nil
}

type bypassKey struct{}

// WithValidationBypass carries the previously authorized option to nested writes.
func WithValidationBypass(ctx context.Context, doc *types.Document) context.Context {
	v, _ := doc.Get("bypassDocumentValidation")
	if v == nil {
		return ctx
	}
	bypass, _ := handlerparams.GetBoolOptionalParam("bypassDocumentValidation", v)
	if _, ok := v.(types.Decimal128); ok {
		bypass = types.NumericEqualityKey(v) != "0"
	}
	if bypass {
		return context.WithValue(ctx, bypassKey{}, true)
	}
	return ctx
}

type documentRule struct {
	filter                           *types.Document
	moderate, warn, traceExpressions bool
}

func loadRule(ctx context.Context, options backends.ValidationOptions) (documentRule, error) {
	if options.Validator == "" || options.Level == "off" || ctx.Value(bypassKey{}) == true {
		return documentRule{}, nil
	}
	filter, err := sjson.Unmarshal([]byte(options.Validator))
	if err != nil {
		return documentRule{}, err
	}
	return documentRule{filter: filter, moderate: options.Level == "moderate", warn: options.Action == "warn",
		traceExpressions: !repeatableClause(filter)}, nil
}

func (r documentRule) check(ctx context.Context, doc, old *types.Document) (handlererrors.ErrorCode, error) {
	if r.filter == nil {
		return 0, nil
	}
	checkCtx := ctx
	var trace *validationTrace
	if r.traceExpressions {
		trace = &validationTrace{results: make(map[validationClause]validationResult)}
		checkCtx = context.WithValue(ctx, validationTraceKey{}, trace)
	}
	ok, err := FilterDocumentContext(checkCtx, doc, r.filter)
	if err == nil && ok {
		return 0, nil
	}
	if r.moderate && old != nil {
		if trace != nil {
			ctx = context.WithValue(ctx, validationTraceKey{}, &validationTrace{results: make(map[validationClause]validationResult)})
		}
		if valid, e := FilterDocumentContext(ctx, old, r.filter); e == nil && !valid {
			return 0, nil
		}
	}
	if r.warn {
		slog.WarnContext(ctx, "Document would fail validation")
		return 0, nil
	}
	if trace != nil {
		trace.replay = true
	}
	return handlererrors.ErrDocumentValidationFailure, validationFailure(checkCtx, r.filter, doc)
}
