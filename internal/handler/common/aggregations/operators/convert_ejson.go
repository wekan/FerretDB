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

package operators

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

type ejsonExpression struct {
	input, relaxed, onError any
	serialize               bool
}

func newEJSONExpression(name string, validate func(any) error) newOperatorFunc {
	return func(args ...any) (Operator, error) {
		spec, ok := args[0].(*types.Document)
		if !ok {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrFailedToParse,
				name+" expects an object of named arguments but found: "+handlerparams.AliasFromType(args[0]))
		}
		op := &ejsonExpression{serialize: name == "$serializeEJSON"}
		for _, key := range spec.Keys() {
			value := must.NotFail(spec.Get(key))
			switch {
			case key == "input":
				op.input = value
			case key == "onError":
				op.onError = value
			case key == "relaxed" && op.serialize:
				op.relaxed = value
			default:
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrFailedToParse, name+" found an unknown argument: "+key)
			}
			if validate != nil {
				if err := validate(value); err != nil {
					return nil, err
				}
			}
		}
		if op.input == nil {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrFailedToParse, "Missing 'input' parameter to "+name)
		}
		return op, nil
	}
}

func (o *ejsonExpression) Process(doc *types.Document) (any, error) {
	return missingAsNull(o.processWithContext(context.Background(), doc))
}

func (o *ejsonExpression) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	input, err := EvaluateExpressionContext(ctx, o.input, doc)
	if err != nil {
		return nil, err
	}
	relaxed := true
	if o.relaxed != nil {
		value, err := EvaluateExpressionPreservingMissingContext(ctx, o.relaxed, doc)
		if err != nil {
			return nil, err
		}
		var ok bool
		relaxed, ok = value.(bool)
		if !ok {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue,
				"Unexpected value for relaxed: "+expressionDiagnostic(value))
		}
	}

	result, err := transformEJSON(input, o.serialize, relaxed, 0)
	// Subtract the BSON document header, terminator, type byte, and key "0".
	if err == nil && bson.DocumentSize(ejsonDocument("0", result))-8 > types.MaxDocumentLen {
		err = fmt.Errorf("result exceeds maximum BSON size")
	}
	if err != nil {
		if o.onError != nil {
			return EvaluateExpressionPreservingMissingContext(ctx, o.onError, doc)
		}
		return nil, handlererrors.NewCommandErrorMsg(conversionFailure, err.Error())
	}
	return result, nil
}

func ejsonDocument(fields ...any) *types.Document {
	return must.NotFail(types.NewDocument(fields...))
}

func transformEJSON(input any, serialize, relaxed bool, depth int) (any, error) {
	switch input := input.(type) {
	case *types.Document:
		if depth >= mongoDefaultBSONDepth {
			return nil, fmt.Errorf("result exceeds maximum BSON nesting depth")
		}
		if !serialize && input.Len() == 2 && input.Has("$code") && input.Has("$scope") {
			code, _ := input.Get("$code")
			source, ok := code.(string)
			if !ok {
				return nil, fmt.Errorf("$code must be a string")
			}
			rawScope, _ := input.Get("$scope")
			if _, ok := rawScope.(*types.Document); !ok {
				return nil, fmt.Errorf("$scope must be an object")
			}
			scope, err := transformEJSON(rawScope, false, relaxed, depth+1)
			if err != nil {
				return nil, err
			}
			document, ok := scope.(*types.Document)
			if !ok {
				return nil, fmt.Errorf("$scope must deserialize to an object")
			}
			return types.CodeWithScope{Code: types.JavaScript(source), Scope: document}, nil
		}
		result := types.MakeDocument(input.Len())
		for _, key := range input.Keys() {
			value := must.NotFail(input.Get(key))
			if !serialize && isEJSONWrapper(key) {
				if result.Len() != 0 || input.Len() != 1 {
					return nil, fmt.Errorf("%s must be the only field in its Extended JSON wrapper", key)
				}
				return parseEJSONWrapper(key, value)
			}
			converted, err := transformEJSON(value, serialize, relaxed, depth+1)
			if err != nil {
				return nil, err
			}
			result.Set(key, converted)
		}
		return result, nil
	case *types.Array:
		if depth >= mongoDefaultBSONDepth {
			return nil, fmt.Errorf("result exceeds maximum BSON nesting depth")
		}
		result := types.MakeArray(input.Len())
		for i := range input.Len() {
			value, err := transformEJSON(must.NotFail(input.Get(i)), serialize, relaxed, depth+1)
			if err != nil {
				return nil, err
			}
			result.Append(value)
		}
		return result, nil
	case types.CodeWithScope:
		if !serialize {
			return nil, fmt.Errorf("Extended JSON cannot contain BSON-only type %s", handlerparams.AliasFromType(input))
		}
		if depth >= mongoDefaultBSONDepth {
			return nil, fmt.Errorf("result exceeds maximum BSON nesting depth")
		}
		scope, err := transformEJSON(input.Scope, true, relaxed, depth+1)
		if err != nil {
			return nil, err
		}
		return ejsonDocument("$code", string(input.Code), "$scope", scope), nil
	default:
		if !serialize {
			switch input.(type) {
			case string, bool, int32, int64, float64, types.NullType:
				return input, nil
			default:
				return nil, fmt.Errorf("Extended JSON cannot contain BSON-only type %s", handlerparams.AliasFromType(input))
			}
		}
		if _, ok := input.(types.DBPointer); ok && depth >= mongoDefaultBSONDepth-2 {
			return nil, fmt.Errorf("result exceeds maximum BSON nesting depth")
		}
		result := serializeEJSONScalar(input, relaxed)
		if doc, ok := result.(*types.Document); ok {
			// Scalar wrappers have at most two levels, for example $binary.
			_, nested := must.NotFail(doc.Get(doc.Command())).(*types.Document)
			if depth >= mongoDefaultBSONDepth || depth == mongoDefaultBSONDepth-1 && nested {
				return nil, fmt.Errorf("result exceeds maximum BSON nesting depth")
			}
		}
		return result, nil
	}
}

func serializeEJSONScalar(input any, relaxed bool) any {
	switch value := input.(type) {
	case int32:
		if !relaxed {
			return ejsonDocument("$numberInt", strconv.FormatInt(int64(value), 10))
		}
	case int64:
		if !relaxed {
			return ejsonDocument("$numberLong", strconv.FormatInt(value, 10))
		}
	case float64:
		switch {
		case math.IsNaN(value):
			return ejsonDocument("$numberDouble", "NaN")
		case math.IsInf(value, 1):
			return ejsonDocument("$numberDouble", "Infinity")
		case math.IsInf(value, -1):
			return ejsonDocument("$numberDouble", "-Infinity")
		case !relaxed:
			format := byte('f')
			if abs := math.Abs(value); abs != 0 && (abs < 1e-4 || abs >= 1e16) {
				format = 'e'
			}
			return ejsonDocument("$numberDouble", strconv.FormatFloat(value, format, -1, 64))
		}
	case types.Decimal128:
		if value.IsNaN() {
			return ejsonDocument("$numberDecimal", "NaN")
		}
		return ejsonDocument("$numberDecimal", value.String())
	case types.DBPointer:
		return ejsonDocument("$dbPointer", ejsonDocument("$ref", value.Namespace, "$id",
			ejsonDocument("$oid", hex.EncodeToString(value.ID[:]))))
	case types.ObjectID:
		return ejsonDocument("$oid", hex.EncodeToString(value[:]))
	case time.Time:
		if relaxed && value.UnixMilli() >= 0 && value.UTC().Year() <= 9999 {
			return ejsonDocument("$date", value.UTC().Format("2006-01-02T15:04:05.000Z"))
		}
		return ejsonDocument("$date", ejsonDocument("$numberLong", strconv.FormatInt(value.UnixMilli(), 10)))
	case types.Binary:
		if value.Subtype == types.BinaryUUID && len(value.B) == 16 {
			return ejsonDocument("$uuid", uuid.UUID(value.B).String())
		}
		return ejsonDocument("$binary", ejsonDocument("base64", base64.StdEncoding.EncodeToString(value.B),
			"subType", strconv.FormatUint(uint64(value.Subtype), 16)))
	case types.Regex:
		return ejsonDocument("$regularExpression", ejsonDocument("pattern", value.Pattern, "options", value.Options))
	case types.JavaScript:
		return ejsonDocument("$code", string(value))
	case types.Symbol:
		return ejsonDocument("$symbol", string(value))
	case types.MinKeyType:
		return ejsonDocument("$minKey", int32(1))
	case types.MaxKeyType:
		return ejsonDocument("$maxKey", int32(1))
	case types.UndefinedType:
		return ejsonDocument("$undefined", true)
	case types.Timestamp:
		return ejsonDocument("$timestamp", ejsonDocument("t", value.Time().Unix(), "i", int64(value.Increment())))
	}
	return input
}

func isEJSONWrapper(key string) bool {
	switch key {
	case "$numberInt", "$numberLong", "$numberDouble", "$numberDecimal", "$oid", "$date", "$timestamp",
		"$binary", "$uuid", "$regularExpression", "$minKey", "$maxKey", "$undefined", "$dbPointer",
		"$ref", "$id", "$code", "$scope", "$symbol":
		return true
	}
	return false
}

func parseEJSONWrapper(key string, value any) (any, error) {
	text, stringValue := value.(string)
	switch key {
	case "$code":
		if stringValue {
			return types.JavaScript(text), nil
		}
	case "$symbol":
		if stringValue {
			return types.Symbol(text), nil
		}
	case "$minKey":
		if value == int32(1) {
			return types.MinKeyType{}, nil
		}
	case "$maxKey":
		if value == int32(1) {
			return types.MaxKeyType{}, nil
		}
	case "$undefined":
		if flag, ok := value.(bool); ok && flag {
			return types.UndefinedType{}, nil
		}
	case "$numberInt":
		n, err := parseEJSONInteger(text, 32)
		if stringValue && err == nil {
			return int32(n), nil
		}
	case "$numberLong":
		if stringValue {
			return parseEJSONInteger(text, 64)
		}
	case "$numberDouble":
		switch text {
		case "NaN":
			return math.NaN(), nil
		case "Infinity":
			return math.Inf(1), nil
		case "-Infinity":
			return math.Inf(-1), nil
		}
		n, err := strconv.ParseFloat(text, 64)
		if stringValue && err == nil && !math.IsNaN(n) && !math.IsInf(n, 0) && !strings.ContainsRune(text, '_') {
			return n, nil
		}
	case "$numberDecimal":
		n, err := parseDecimalConversion(text)
		if stringValue && err == nil && (!n.IsNaN() || text == "NaN") &&
			(n.IsInf() == 0 || text == "Infinity" || text == "-Infinity") {
			return n, nil
		}
	case "$oid":
		if stringValue {
			return toObjectIDValueConv(text)
		}
	case "$dbPointer":
		ref, id, pair := ejsonPair(value, "$ref", "$id")
		namespace, isString := ref.(string)
		oid, isDocument := id.(*types.Document)
		if pair && isString && isDocument && oid.Len() == 1 && oid.Has("$oid") {
			encoded, _ := oid.Get("$oid")
			objectID, err := parseEJSONWrapper("$oid", encoded)
			if err == nil {
				return types.DBPointer{Namespace: namespace, ID: objectID.(types.ObjectID)}, nil
			}
		}
	case "$uuid":
		if len(text) == 36 {
			if id, err := uuid.Parse(text); err == nil {
				return types.Binary{Subtype: types.BinaryUUID, B: id[:]}, nil
			}
		}
	case "$date":
		if stringValue {
			return time.Parse(time.RFC3339Nano, text)
		}
		if doc, ok := value.(*types.Document); ok && doc.Len() == 1 && doc.Has("$numberLong") {
			n, err := parseEJSONWrapper("$numberLong", must.NotFail(doc.Get("$numberLong")))
			if err == nil {
				return time.UnixMilli(n.(int64)).UTC(), nil
			}
		}
	case "$binary":
		first, second, ok := ejsonPair(value, "base64", "subType")
		data, isString := first.(string)
		subtype, isSubtype := second.(string)
		if ok && isString && isSubtype && (len(subtype) == 1 || len(subtype) == 2) {
			if len(subtype) == 1 {
				subtype = "0" + subtype
			}
			tag, tagErr := hex.DecodeString(subtype)
			b, dataErr := base64.StdEncoding.DecodeString(data)
			if tagErr == nil && dataErr == nil && !strings.ContainsAny(data, "\r\n") {
				return types.Binary{Subtype: types.BinarySubtype(tag[0]), B: b}, nil
			}
		}
	case "$timestamp":
		first, second, ok := ejsonPair(value, "t", "i")
		t, tOK := ejsonInteger(first)
		i, iOK := ejsonInteger(second)
		if ok && tOK && iOK {
			return types.Timestamp(uint64(uint32(t))<<32 | uint64(uint32(i))), nil
		}
	case "$regularExpression":
		first, second, ok := ejsonPair(value, "pattern", "options")
		pattern, pOK := first.(string)
		options, oOK := second.(string)
		if ok && pOK && oOK && !strings.ContainsRune(pattern, 0) && !strings.ContainsRune(options, 0) {
			return types.Regex{Pattern: pattern, Options: options}, nil
		}
	default:
		return nil, fmt.Errorf("Extended JSON wrapper %s has no supported BSON representation", key)
	}
	return nil, fmt.Errorf("invalid Extended JSON wrapper %s", key)
}

func ejsonPair(value any, first, second string) (any, any, bool) {
	doc, ok := value.(*types.Document)
	if !ok || doc.Len() != 2 {
		return nil, nil, false
	}
	a, firstErr := doc.Get(first)
	b, secondErr := doc.Get(second)
	return a, b, firstErr == nil && secondErr == nil
}

// MongoDB accepts decimal, a leading zero for octal, and 0x for hexadecimal.
func parseEJSONInteger(text string, bits int) (int64, error) {
	unsigned := strings.ToLower(strings.TrimLeft(text, "+-"))
	if strings.ContainsRune(text, '_') || strings.HasPrefix(unsigned, "0b") ||
		strings.HasPrefix(unsigned, "0o") {
		return 0, fmt.Errorf("invalid Extended JSON integer")
	}
	return strconv.ParseInt(text, 0, bits)
}

func ejsonInteger(value any) (int64, bool) {
	switch value := value.(type) {
	case int32:
		return int64(value), true
	case int64:
		return value, true
	default:
		return 0, false
	}
}
