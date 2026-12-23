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
	"fmt"
	"math"
	"time"
)

//go:generate ../../bin/stringer -linecomment -type compareTypeOrderResult
//go:generate ../../bin/stringer -linecomment -type SortType

// compareTypeOrderResult represents the comparison order of data types.
type compareTypeOrderResult uint8

const (
	_ compareTypeOrderResult = iota
	minKeyDataType
	undefinedDataType
	nullDataType
	nanDataType
	numbersDataType
	stringDataType
	documentDataType
	arrayDataType
	binDataType
	objectIDDataType
	booleanDataType
	dateDataType
	timestampDataType
	regexDataType
	dbPointerDataType
	javaScriptDataType
	codeWithScopeDataType
	maxKeyDataType
)

// BSONTypeRank returns the comparison group used by CompareForAggregation.
// Shared SQL range keys persist these ranks. Changes to their numbering
// require a new range prefix and coverage marker.
func BSONTypeRank(value any) byte {
	return byte(detectDataType(value))
}

// detectDataType returns a sequence for build-in type.
//
// It panics if the value is not a valid BSON type.
func detectDataType(value any) compareTypeOrderResult {
	assertType(value)

	switch value := value.(type) {
	case *Document:
		return documentDataType
	case *Array:
		return arrayDataType
	case float64:
		if math.IsNaN(value) {
			return nanDataType
		}
		return numbersDataType
	case Decimal128:
		if value.IsNaN() {
			return nanDataType
		}
		return numbersDataType
	case string, Symbol:
		return stringDataType
	case Binary:
		return binDataType
	case ObjectID:
		return objectIDDataType
	case bool:
		return booleanDataType
	case time.Time:
		return dateDataType
	case MinKeyType:
		return minKeyDataType
	case MaxKeyType:
		return maxKeyDataType
	case UndefinedType:
		return undefinedDataType
	case NullType:
		return nullDataType
	case DBPointer:
		return dbPointerDataType
	case CodeWithScope:
		return codeWithScopeDataType
	case JavaScript:
		return javaScriptDataType
	case Regex:
		return regexDataType
	case int32:
		return numbersDataType
	case Timestamp:
		return timestampDataType
	case int64:
		return numbersDataType
	default:
		panic(fmt.Sprintf("value cannot be defined, value is %[1]v, data type of value is %[1]T", value))
	}
}

// SortType represents sort type for $sort aggregation.
type SortType int8

const (
	// Ascending is used for sort in ascending order.
	Ascending SortType = 1

	// Descending is used for sort in descending order.
	Descending SortType = -1
)

// CompareOrder detects the data type for two values and compares them.
// When the types are equal, it compares their values using Compare.
// This is used by update operator $max.
func CompareOrder(a, b any, order SortType) CompareResult {
	if a == nil {
		panic("CompareOrder: a is nil")
	}
	if b == nil {
		panic("CompareOrder: b is nil")
	}
	if order != Ascending && order != Descending {
		panic(fmt.Sprintf("CompareOrder: order is %v", order))
	}

	result := compareTypeOrder(a, b)
	if result != Equal {
		return result
	}

	return Compare(a, b)
}

// CompareOrderForSort detects the data type for two values and compares them.
// If a or b is array, the minimum element of each array
// is used for Ascending sort, and maximum element for
// Descending sort. Hence, an array is used
// for type comparison and value comparison.
// Empty Array is smaller than Null.
//
// This is used by sort operation.
func CompareOrderForSort(a, b any, order SortType) CompareResult {
	if a == nil {
		panic("CompareOrderForSort: a is nil")
	}

	if b == nil {
		panic("CompareOrderForSort: b is nil")
	}

	if order != Ascending && order != Descending {
		panic(fmt.Sprintf("CompareOrder: order is %v", order))
	}

	return CompareSortKeys(SelectSortKey(a, order), SelectSortKey(b, order), order)
}

// SelectSortKey returns the value used to sort a field. Arrays contribute the
// minimum or maximum element, and an empty array contributes a nil sort key.
func SelectSortKey(value any, order SortType) any {
	if array, ok := value.(*Array); ok {
		if array.Len() == 0 {
			return nil
		}
		return getComparisonElementFromArray(array, order)
	}
	return value
}

// CompareSortKeys compares extracted sort keys without expanding arrays again.
// A nil key denotes an empty array, which sorts like BSON undefined.
// Missing fields are represented by BSON null.
func CompareSortKeys(a, b any, order SortType) CompareResult {
	if a == nil {
		a = UndefinedType{}
	}
	if b == nil {
		b = UndefinedType{}
	}
	result := compareTypeOrder(a, b)
	if result == Equal {
		result = Compare(a, b)
	}
	if order == Descending {
		return compareInvert(result)
	}
	return result
}

// CompareOrderForOperator detects the data type for two values and compares them.
// If a is an array, the array is filtered by the same type as
// b type.
// It is used by $gt, $gte, $lt and $lte comparison.
func CompareOrderForOperator(a, b any, order SortType) CompareResult {
	if a == nil {
		panic("CompareOrderForOperator: a is nil")
	}

	if b == nil {
		panic("CompareOrderForOperator: b is nil")
	}

	if order != Ascending && order != Descending {
		panic(fmt.Sprintf("CompareOrder: order is %v", order))
	}

	// MinKey and MaxKey bounds cross type brackets. An array itself is
	// inside the bounds, but a direct element can also equal the endpoint.
	switch b.(type) {
	case MinKeyType, MaxKeyType:
		result := compareTypeOrder(a, b)
		if arr, ok := a.(*Array); ok && (order == Ascending && result == Greater || order == Descending && result == Less) {
			for i := range arr.Len() {
				item, _ := arr.Get(i)
				if compareTypeOrder(item, b) == Equal {
					return Equal
				}
			}
		}
		return result
	}

	arrA, isAArray := a.(*Array)
	arrB, isBArray := b.(*Array)

	if isAArray && !isBArray {
		// if only a is array, filter the array by
		// only keeping the same type as b.
		arrA = arrA.FilterArrayByType(b)
	}

	if isAArray && arrA.Len() == 0 && isBArray && arrB.Len() == 0 {
		return Equal
	}

	if !isAArray && isBArray && arrB.Len() == 0 {
		// empty array is the lowest on the sort order.
		if order == Ascending {
			return Greater
		}

		return Less
	}

	if isAArray && !isBArray {
		a = getComparisonElementFromArray(arrA, order)
	}

	if result := compareTypeOrder(a, b); result != Equal {
		if order == Ascending {
			return Greater
		}

		return Less
	}

	return Compare(a, b)
}

// compareTypeOrder detects the data type for two values and compares them.
func compareTypeOrder(a, b any) CompareResult {
	aType := detectDataType(a)
	bType := detectDataType(b)

	switch {
	case aType < bType:
		return Less
	case aType > bType:
		return Greater
	default:
		return Equal
	}
}

// getComparisonElementFromArray gets an element use for
// comparison according to the sort order.
// For Ascending order minimum element is retrieved, and
// for descending order maximum element is retrieved.
func getComparisonElementFromArray(arr *Array, order SortType) any {
	if arr.Len() == 0 {
		return arr
	}

	if order == Ascending {
		return arr.Min()
	}

	if order == Descending {
		return arr.Max()
	}

	panic("unsupported sort type")
}
