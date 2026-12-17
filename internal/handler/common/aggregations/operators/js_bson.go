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
	stdcmp "cmp"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"time"

	"github.com/dop251/goja"
	"go.mongodb.org/mongo-driver/bson/primitive"

	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// A dynamic object keeps the BSON payload private. Only actual wrappers
// round trip as BSON, even if a plain object inherits their prototype.
type jsBSON struct {
	vm    *goja.Runtime
	name  string
	value any
}

func (b *jsBSON) Get(key string) goja.Value {
	switch v := b.value.(type) {
	case types.ObjectID:
		switch key {
		case "str":
			return b.vm.ToValue(hex.EncodeToString(v[:]))
		case "isObjectId":
			return b.vm.ToValue(true)
		}
	case types.Binary:
		switch key {
		case "len":
			return b.vm.ToValue(len(v.B))
		case "type":
			return b.vm.ToValue(int(v.Subtype))
		}
	case types.Timestamp:
		switch key {
		case "t":
			return b.vm.ToValue(v.Time().Unix())
		case "i":
			return b.vm.ToValue(v.Increment())
		}
	case int64:
		switch key {
		case "top":
			return b.vm.ToValue(uint32(v >> 32))
		case "bottom":
			return b.vm.ToValue(uint32(v))
		case "floatApprox":
			return b.vm.ToValue(float64(v))
		case "exactValueString":
			return b.vm.ToValue(strconv.FormatInt(v, 10))
		}
	}
	return nil
}

func (b *jsBSON) Set(key string, v goja.Value) bool {
	ts, ok := b.value.(types.Timestamp)
	if !ok {
		return false
	}
	switch key {
	case "t":
		b.value = types.Timestamp(uint64(jsTimestampPart(b.vm, v))<<32 | uint64(ts.Increment()))
	case "i":
		b.value = types.NewTimestamp(ts.Time(), jsTimestampPart(b.vm, v))
	default:
		return false
	}
	return true
}
func (b *jsBSON) Has(key string) bool    { return b.Get(key) != nil }
func (b *jsBSON) Delete(key string) bool { return !b.Has(key) }
func (b *jsBSON) Keys() []string {
	if b.name == "Timestamp" {
		return []string{"t", "i"}
	}
	return nil
}

func bsonWrapper(v goja.Value) *jsBSON {
	if obj, ok := v.(*goja.Object); ok && obj.ExportType() == reflect.TypeFor[*jsBSON]() {
		return obj.Export().(*jsBSON)
	}
	return nil
}

type jsBSONError struct {
	code    int32
	message string
}

func (e *jsBSONError) Error() string { return e.message }

func bsonFailure(vm *goja.Runtime, code int32, msg string) {
	panic(vm.NewGoError(&jsBSONError{code, msg}))
}

func jsTimestampPart(vm *goja.Runtime, v goja.Value) uint32 {
	if !goja.IsNumber(v) {
		bsonFailure(vm, 2, "Timestamp components must be numbers")
	}
	n := v.ToFloat()
	if math.IsNaN(n) || n < 0 || n > math.MaxUint32 {
		bsonFailure(vm, 2, "Timestamp components must fit in an unsigned 32-bit integer")
	}
	return uint32(n)
}

func (in JSInput) wrap(name string, value any) *goja.Object {
	obj := in.vm.NewDynamicObject(&jsBSON{vm: in.vm, name: name, value: value})
	must.NoError(obj.SetPrototype(in.prototypes[name]))
	return obj
}

func (in JSInput) construct(name string, call goja.ConstructorCall) any {
	vm := in.vm
	a := call.Argument(0)
	n := len(call.Arguments)
	switch name {
	case "ObjectId":
		if n == 0 {
			return types.NewObjectID()
		}
		s := a.String()
		if len(s) != 24 {
			bsonFailure(vm, 10448, "invalid object id: length")
		}
		var id types.ObjectID
		if _, err := hex.Decode(id[:], []byte(s)); err != nil {
			bsonFailure(vm, 10430, "invalid object id: not hex")
		}
		return id
	case "BinData":
		if n != 2 || !goja.IsNumber(a) {
			bsonFailure(vm, 2, "BinData requires a numeric subtype and base64 string")
		}
		sub := a.ToFloat()
		if math.IsNaN(sub) || sub < 0 || sub > 255 {
			bsonFailure(vm, 2, "invalid BinData subtype or arguments")
		}
		encoded, ok := gojaString(call.Argument(1))
		if !ok {
			bsonFailure(vm, 2, "BinData data must be a String")
		}
		data, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			bsonFailure(vm, 10270, "invalid base64")
		}
		return types.Binary{B: data, Subtype: types.BinarySubtype(sub)}
	case "Timestamp":
		if n == 0 {
			return types.Timestamp(0)
		}
		if n != 2 {
			bsonFailure(vm, 2, "Timestamp needs 0 or 2 arguments")
		}
		return types.Timestamp(uint64(jsTimestampPart(vm, a))<<32 | uint64(jsTimestampPart(vm, call.Argument(1))))
	case "NumberInt":
		if n > 1 {
			bsonFailure(vm, 2, "NumberInt takes 0 or 1 arguments")
		}
		if n == 0 {
			return int32(0)
		}
		return int32(a.ToInteger())
	case "NumberLong":
		if n == 0 {
			return int64(0)
		}
		if n == 3 {
			return int64(uint64(uint32(call.Argument(1).ToInteger()))<<32 | uint64(uint32(call.Argument(2).ToInteger())))
		}
		if n != 1 {
			bsonFailure(vm, 2, "invalid NumberLong arguments")
		}
		if other := bsonWrapper(a); other != nil && other.name == name {
			return other.value
		}
		if s, ok := gojaString(a); ok {
			value, err := strconv.ParseInt(s, 10, 64)
			if err != nil {
				bsonFailure(vm, 2, "could not convert string to long long")
			}
			return value
		}
		f := a.ToFloat()
		if math.Trunc(f) != f || f < math.MinInt64 || f >= 1<<63 {
			bsonFailure(vm, 2, "number passed to NumberLong must be representable as an int64_t")
		}
		return int64(f)
	case "NumberDecimal":
		if n > 1 {
			bsonFailure(vm, 2, "NumberDecimal takes 0 or 1 arguments")
		}
		s := "0"
		if n > 0 {
			if other := bsonWrapper(a); other != nil {
				switch v := other.value.(type) {
				case types.Decimal128:
					return v
				case int32, int64:
					// Keep all digits even outside the safe JavaScript integer range.
					s = fmt.Sprint(v)
				default:
					bsonFailure(vm, 2, "Unable to write Decimal128 value.")
				}
			} else if str, ok := gojaString(a); ok {
				s = str
			} else if goja.IsNumber(a) {
				f := a.ToFloat()
				if f == 0 {
					s = strconv.FormatFloat(f, 'f', 0, 64)
				} else {
					s = strconv.FormatFloat(f, 'e', 14, 64)
				}
			} else {
				bsonFailure(vm, 2, "Unable to write Decimal128 value.")
			}
		}
		d, err := primitive.ParseDecimal128(s)
		if err != nil {
			bsonFailure(vm, 2, "Input is not a valid Decimal128 value.")
		}
		return d
	}
	panic("unknown BSON constructor")
}

func gojaString(v goja.Value) (string, bool) {
	s, ok := v.(goja.String)
	if !ok {
		return "", false
	}
	return s.String(), true
}

func (in *JSInput) installBSON() {
	vm := in.vm
	in.prototypes = make(map[string]*goja.Object)
	for name, methods := range map[string][]string{
		"ObjectId":      {"valueOf", "equals", "getTimestamp"},
		"BinData":       {"base64", "hex", "subtype", "length"},
		"Timestamp":     {"getTime", "getInc", "toStringIncomparable"},
		"NumberLong":    {"valueOf", "toNumber", "compare"},
		"NumberInt":     {"valueOf", "toNumber"},
		"NumberDecimal": {"equals"},
	} {
		ctor := vm.ToValue(func(call goja.ConstructorCall) *goja.Object { return in.wrap(name, in.construct(name, call)) })
		proto := ctor.ToObject(vm).Get("prototype").ToObject(vm)
		in.prototypes[name] = proto
		must.NoError(vm.Set(name, ctor))
		for _, method := range append(methods, "toString", "tojson", "toJSON") {
			fn := vm.ToValue(func(call goja.FunctionCall) goja.Value {
				b := bsonWrapper(call.This)
				if b == nil || b.name != name {
					panic(vm.NewTypeError("incompatible BSON receiver"))
				}
				return in.bsonMethod(b, method, call.Argument(0))
			})
			must.NoError(proto.DefineDataProperty(method, fn, goja.FLAG_TRUE, goja.FLAG_TRUE, goja.FLAG_FALSE))
		}
	}
}

func (in JSInput) bsonMethod(b *jsBSON, method string, arg goja.Value) goja.Value {
	vm := in.vm
	var text string
	var json any
	switch v := b.value.(type) {
	case types.ObjectID:
		s := hex.EncodeToString(v[:])
		switch method {
		case "valueOf":
			return vm.ToValue(s)
		case "equals":
			other := bsonWrapper(arg)
			return vm.ToValue(other != nil && other.value == v)
		case "getTimestamp":
			return must.NotFail(in.Value(time.Unix(int64(binary.BigEndian.Uint32(v[:4])), 0)))
		}
		text = fmt.Sprintf("ObjectId(%q)", s)
		json = must.NotFail(types.NewDocument("$oid", s))
	case types.Binary:
		switch method {
		case "hex":
			return vm.ToValue(hex.EncodeToString(v.B))
		case "length":
			return b.Get("len")
		case "subtype":
			return b.Get("type")
		}
		s := base64.StdEncoding.EncodeToString(v.B)
		if method == "base64" {
			return vm.ToValue(s)
		}
		text = fmt.Sprintf("BinData(%d,%q)", v.Subtype, s)
		json = must.NotFail(types.NewDocument("$binary", s, "$type", fmt.Sprintf("%02d", v.Subtype)))
	case types.Timestamp:
		switch method {
		case "getTime":
			return b.Get("t")
		case "getInc":
			return b.Get("i")
		}
		text = fmt.Sprintf("Timestamp(%d, %d)", v.Time().Unix(), v.Increment())
		json = must.NotFail(types.NewDocument("$timestamp", must.NotFail(types.NewDocument("t", float64(v.Time().Unix()), "i", float64(v.Increment())))))
	case int64:
		switch method {
		case "valueOf", "toNumber":
			return vm.ToValue(float64(v))
		case "compare":
			other := bsonWrapper(arg)
			if other == nil || other.name != b.name {
				bsonFailure(vm, 2, "NumberLong.compare() argument must be a NumberLong")
			}
			return vm.ToValue(stdcmp.Compare(v, other.value.(int64)))
		}
		s := strconv.FormatInt(v, 10)
		json = must.NotFail(types.NewDocument("$numberLong", s))
		if v <= math.MinInt32 || v > math.MaxInt32 {
			s = strconv.Quote(s)
		}
		text = "NumberLong(" + s + ")"
	case int32:
		if method == "valueOf" || method == "toNumber" {
			return vm.ToValue(v)
		}
		text = fmt.Sprintf("NumberInt(%d)", v)
		json = v
	case types.Decimal128:
		if method == "equals" {
			other := bsonWrapper(arg)
			return vm.ToValue(other != nil && other.name == b.name && types.CompareForAggregation(v, other.value) == types.Equal)
		}
		text = fmt.Sprintf("NumberDecimal(%q)", v.String())
		json = must.NotFail(types.NewDocument("$numberDecimal", v.String()))
	}
	if method == "toJSON" {
		return must.NotFail(in.Value(json))
	}
	return vm.ToValue(text)
}
