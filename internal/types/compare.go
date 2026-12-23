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

package types

import (
	"bytes"
	"fmt"
	"math"
	"math/big"
	"time"

	"golang.org/x/exp/constraints"

	"github.com/FerretDB/FerretDB/internal/util/must"
)

//go:generate ../../bin/stringer -linecomment -type CompareResult

// CompareResult represents the result of a comparison.
type CompareResult int8

// Values match results of comparison functions such as bytes.Compare.
// They do not match MongoDB SortType values where 1 means ascending order and -1 means descending.
const (
	Equal   CompareResult = 0  // ==
	Less    CompareResult = -1 // <
	Greater CompareResult = 1  // >
)

// Compare compares any BSON values in the same way as MongoDB does it for filtering.
//
// It converts types as needed; that may result in different types being equal.
// For that reason, it typically should not be used in tests.
//
// Compare and contrast with test helpers in testutil package.
func Compare(docValue, filterValue any) CompareResult {
	assertType(docValue)
	assertType(filterValue)

	switch docValue := docValue.(type) {
	case *Document:
		if filterDoc, ok := filterValue.(*Document); ok {
			return compareDocuments(docValue, filterDoc, Compare)
		}

		return compareTypeOrder(docValue, filterValue)
	case *Array:
		return compareArray(docValue, filterValue)
	default:
		return compareScalars(docValue, filterValue)
	}
}

// CompareForAggregation compares BSON values as complete values in BSON type
// order. Unlike query comparison, it never treats an array as its elements
// when comparing it with a scalar.
func CompareForAggregation(a, b any) CompareResult {
	if result := compareTypeOrder(a, b); result != Equal {
		return result
	}
	switch a := a.(type) {
	case *Document:
		return compareDocuments(a, b.(*Document), CompareForAggregation)
	case *Array:
		other := b.(*Array)
		for i := 0; i < min(a.Len(), other.Len()); i++ {
			if result := CompareForAggregation(must.NotFail(a.Get(i)), must.NotFail(other.Get(i))); result != Equal {
				return result
			}
		}
		return compareOrdered(a.Len(), other.Len())
	default:
		return compareScalars(a, b)
	}
}

// compareScalars compares BSON scalar values.
func compareScalars(v1, v2 any) CompareResult {
	assertType(v1)
	assertType(v2)

	if !isScalar(v1) || !isScalar(v2) {
		return compareTypeOrder(v1, v2)
	}

	if _, ok := v1.(Decimal128); ok {
		return compareDecimalNumber(v1, v2)
	}
	if _, ok := v2.(Decimal128); ok {
		return compareDecimalNumber(v1, v2)
	}

	switch v1 := v1.(type) {
	case float64:
		switch v2 := v2.(type) {
		case float64:
			if math.IsNaN(v1) {
				if math.IsNaN(v2) {
					return Equal
				}
				return Less
			}
			if math.IsNaN(v2) {
				return Greater
			}
			return compareOrdered(v1, v2)
		case int32:
			return compareNumbers(v1, int64(v2))
		case int64:
			return compareNumbers(v1, v2)
		default:
			return compareTypeOrder(v1, v2)
		}

	case string:
		switch v := v2.(type) {
		case string:
			return compareOrdered(v1, v)
		case Symbol:
			return compareOrdered(v1, string(v))
		default:
			return compareTypeOrder(v1, v2)
		}
	case CodeWithScope:
		v, ok := v2.(CodeWithScope)
		if !ok {
			return compareTypeOrder(v1, v2)
		}
		if order := compareOrdered(v1.Code, v.Code); order != Equal {
			return order
		}
		return CompareForAggregation(v1.Scope, v.Scope)
	case DBPointer:
		v, ok := v2.(DBPointer)
		if !ok {
			return compareTypeOrder(v1, v2)
		}
		if order := compareOrdered(len(v1.Namespace), len(v.Namespace)); order != Equal {
			return order
		}
		if order := compareOrdered(v1.Namespace, v.Namespace); order != Equal {
			return order
		}
		return compareScalars(v1.ID, v.ID)
	case JavaScript:
		if v, ok := v2.(JavaScript); ok {
			return compareOrdered(v1, v)
		}
		return compareTypeOrder(v1, v2)
	case Symbol:
		return compareScalars(string(v1), v2)

	case Binary:
		v, ok := v2.(Binary)
		if !ok {
			return compareTypeOrder(v1, v2)
		}
		v1l, v2l := len(v1.B), len(v.B)
		if v1l != v2l {
			return compareOrdered(v1l, v2l)
		}

		if v1.Subtype != v.Subtype {
			return compareOrdered(v1.Subtype, v.Subtype)
		}

		return CompareResult(bytes.Compare(v1.B, v.B))

	case ObjectID:
		v, ok := v2.(ObjectID)
		if !ok {
			return compareTypeOrder(v1, v2)
		}

		return CompareResult(bytes.Compare(v1[:], v[:]))

	case bool:
		v, ok := v2.(bool)
		if !ok {
			return compareTypeOrder(v1, v2)
		}

		if v1 == v {
			return Equal
		}

		if v {
			return Less
		}
		return Greater

	case time.Time:
		v, ok := v2.(time.Time)
		if !ok {
			return compareTypeOrder(v1, v2)
		}

		return compareOrdered(v1.UnixMilli(), v.UnixMilli())

	case NullType, UndefinedType, MinKeyType, MaxKeyType:
		return compareTypeOrder(v1, v2)

	case Regex:
		v, ok := v2.(Regex)
		if ok {
			if result := compareOrdered(v1.Pattern, v.Pattern); result != Equal {
				return result
			}
			return compareOrdered(v1.Options, v.Options)
		}

		return compareTypeOrder(v1, v2)

	case int32:
		switch v := v2.(type) {
		case float64:
			return compareInvert(compareNumbers(v, int64(v1)))
		case int32:
			return compareOrdered(v1, v)
		case int64:
			return compareOrdered(int64(v1), v)
		default:
			return compareTypeOrder(v1, v2)
		}

	case Timestamp:
		v, ok := v2.(Timestamp)
		if ok {
			return compareOrdered(v1, v)
		}

		return compareTypeOrder(v1, v2)

	case int64:
		switch v := v2.(type) {
		case float64:
			return compareInvert(compareNumbers(v, v1))
		case int32:
			return compareOrdered(v1, int64(v))
		case int64:
			return compareOrdered(v1, v)
		default:
			return compareTypeOrder(v1, v2)
		}
	}

	panic("not reached")
}

// compareInvert swaps Less and Greater, keeping Equal.
func compareInvert(res CompareResult) CompareResult {
	switch res {
	case Equal:
		return Equal
	case Less:
		return Greater
	case Greater:
		return Less
	}

	panic("not reached")
}

// compareOrdered compares BSON values of the same type using ==, <, > operators.
func compareOrdered[T constraints.Ordered](a, b T) CompareResult {
	switch {
	case a == b:
		return Equal
	case a < b:
		return Less
	case a > b:
		return Greater
	default:
		panic("unsupported order")
	}
}

// compareNumbers compares BSON numbers.
func compareNumbers(a float64, b int64) CompareResult {
	if math.IsNaN(a) {
		return Less
	}
	bigA := new(big.Float).SetFloat64(a).SetPrec(100000)
	bigB := new(big.Float).SetInt64(b).SetPrec(100000)

	return CompareResult(bigA.Cmp(bigB))
}

// compareDecimalNumber avoids rounding decimal values through binary floating point.
func compareDecimalNumber(a, b any) CompareResult {
	if result := compareTypeOrder(a, b); result != Equal || detectDataType(a) != numbersDataType {
		return result
	}
	if aNaN, bNaN := numberIsNaN(a), numberIsNaN(b); aNaN || bNaN {
		switch {
		case aNaN && bNaN:
			return Equal
		case aNaN:
			return Less
		default:
			return Greater
		}
	}
	x, xInf := finiteNumber(a)
	y, yInf := finiteNumber(b)
	if xInf != 0 || yInf != 0 {
		return compareOrdered(xInf, yInf)
	}
	return CompareResult(x.Cmp(y))
}

func numberIsNaN(value any) bool {
	switch value := value.(type) {
	case float64:
		return math.IsNaN(value)
	case Decimal128:
		return value.IsNaN()
	default:
		return false
	}
}

// NumericEqualityKey returns a canonical representation shared by BSON
// numbers that compare equal, including across BSON numeric types.
func NumericEqualityKey(value any) string {
	if numberIsNaN(value) {
		return "NaN"
	}
	n, inf := finiteNumber(value)
	switch inf {
	case -1:
		return "-Inf"
	case 1:
		return "+Inf"
	default:
		return n.RatString()
	}
}

// NumericEqualityAlternatives returns the integer and double forms that
// can equal a BSON number in storage. Large equal integers and doubles
// can serialize differently. Callers must also retain encoded decimals.
func NumericEqualityAlternatives(value any) []any {
	switch v := value.(type) {
	case int32:
		return []any{v}
	case int64:
		if v >= -int64(MaxSafeDouble) && v <= int64(MaxSafeDouble) {
			return []any{v}
		}
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || math.Abs(v) <= MaxSafeDouble {
			return []any{v}
		}
	case Decimal128:
		if v.IsNaN() {
			return []any{math.NaN()}
		}
		if sign := v.IsInf(); sign != 0 {
			return []any{math.Inf(sign)}
		}
	}
	n, _ := finiteNumber(value)
	var forms []any
	if n.IsInt() && n.Num().IsInt64() {
		i := n.Num().Int64()
		forms = append(forms, i)
		if i >= -int64(MaxSafeDouble) && i <= int64(MaxSafeDouble) {
			return forms
		}
	}
	if f, exact := n.Float64(); exact {
		forms = append(forms, f)
	}
	return forms
}

// NumericInt64Ceiling returns the least int64 greater than or equal to
// a finite BSON numeric value, and whether that value was already integral.
func NumericInt64Ceiling(value any) (result int64, integral, ok bool) {
	switch value := value.(type) {
	case int32:
		return int64(value), true, true
	case int64:
		return value, true, true
	case float64, Decimal128:
		if numberIsNaN(value) {
			return 0, false, false
		}
		n, inf := finiteNumber(value)
		if inf != 0 {
			return 0, false, false
		}
		var ceiling, remainder big.Int
		ceiling.QuoRem(n.Num(), n.Denom(), &remainder)
		if remainder.Sign() > 0 {
			ceiling.Add(&ceiling, big.NewInt(1))
		}
		if ceiling.IsInt64() {
			return ceiling.Int64(), remainder.Sign() == 0, true
		}
	}
	return 0, false, false
}

func finiteNumber(value any) (*big.Rat, int) {
	switch value := value.(type) {
	case Decimal128:
		if inf := value.IsInf(); inf != 0 {
			return nil, inf
		}
		coefficient, exponent, err := value.BigInt()
		if err != nil {
			panic(err) // NaN and infinity are handled before decoding finite values.
		}
		power := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(max(exponent, -exponent))), nil)
		if exponent >= 0 {
			return new(big.Rat).SetInt(coefficient.Mul(coefficient, power)), 0
		}
		return new(big.Rat).SetFrac(coefficient, power), 0
	case float64:
		switch {
		case math.IsInf(value, -1):
			return nil, -1
		case math.IsInf(value, 1):
			return nil, 1
		default:
			return new(big.Rat).SetFloat64(value), 0
		}
	case int32:
		return new(big.Rat).SetInt64(int64(value)), 0
	case int64:
		return new(big.Rat).SetInt64(value), 0
	default:
		panic(fmt.Sprintf("not a number: %T", value))
	}
}

// compareArrays compares indices of a filter array according to indices of a document array;
// returns Equal when an array equals to filter array;
// returns Less when an index of the document array is less than the index of the filter array;
// returns Greater when an index of the document array is greater than the index of the filter array.
func compareArrays(docArr, filterArr *Array) CompareResult {
	if filterArr.Len() == 0 && docArr.Len() == 0 {
		return Equal
	}

	if filterArr.Len() > 0 && docArr.Len() == 0 {
		return Less
	}

	if filterArr.Len() == 0 {
		return Greater
	}

	for i := 0; i < docArr.Len(); i++ {
		docValue := must.NotFail(docArr.Get(i))

		filterValue, err := filterArr.Get(i)
		if err != nil {
			if docArr.Len() > filterArr.Len() {
				return Greater
			}

			continue
		}

		orderResult := CompareOrder(docValue, filterValue, Ascending)
		if orderResult != Equal {
			return orderResult
		}

		iterationResult := Compare(docValue, filterValue)
		if iterationResult != Equal {
			return iterationResult
		}
	}

	if docArr.Len() < filterArr.Len() {
		return Less
	}

	return Equal
}

// compareDocuments compares documents recursively by
// comparing them in the order of types, field names and field values.
func compareDocuments(a, b *Document, compare func(any, any) CompareResult) CompareResult {
	if a.Len() == 0 && b.Len() == 0 {
		return Equal
	}

	if a.Len() == 0 && b.Len() > 0 {
		return Less
	}

	if b.Len() == 0 {
		return Greater
	}

	aKeys := a.Keys()
	bKeys := b.Keys()
	bValues := b.Values()
	aValues := a.Values()

	for i, aKey := range aKeys {
		if b.Len() == i {
			return Greater
		}

		// compare type
		if result := compareTypeOrder(aValues[i], bValues[i]); result != Equal {
			return result
		}

		// compare keys
		if result := compareScalars(aKey, bKeys[i]); result != Equal {
			return result
		}

		// compare values
		if result := compare(aValues[i], bValues[i]); result != Equal {
			return result
		}
	}

	if a.Len() < b.Len() {
		return Less
	}

	return Equal
}

// compareArray compares array to any value.
func compareArray(as *Array, b any) CompareResult {
	assertType(b)

	if bs, ok := b.(*Array); ok {
		return compareArrays(as, bs)
	}

	var result CompareResult
	var comparable bool

	for i := 0; i < as.Len(); i++ {
		a := must.NotFail(as.Get(i))

		result = compareTypeOrder(a, b)
		if result != Equal {
			continue
		}

		result = Compare(a, b)
		if result == Equal {
			return result
		}
		comparable = true
	}

	if !comparable {
		// This happens upon empty array or array only containing
		// different type. Nothing which can be compared was in the array
		// hence the array is less than the value a.
		return Less
	}

	// result is not `Equal` just return the result
	// from the previous iteration.
	return result
}
