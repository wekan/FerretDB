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
	"encoding/binary"
	"math"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/vector"
)

func TestConversionBounds(t *testing.T) {
	t.Parallel()

	doc := types.MakeDocument(0)

	t.Run("SelectionBounds", func(t *testing.T) {
		assert.Equal(t, 0, BoundedArrayCount(math.MinInt64, 3))
		assert.Equal(t, 2, BoundedArrayCount(2, 3))
		assert.Equal(t, 3, BoundedArrayCount(math.MaxInt64, 3))
		assert.Equal(t, 0, BoundedArrayCount(math.MaxInt64, 0))
		values := []any{int32(2), int32(1)}
		assert.Equal(t, 2, RankArrayValues(values, math.MaxInt64, true).Len())
	})

	t.Run("UnsignedTimestampIncrement", func(t *testing.T) {
		for _, counter := range []uint32{0, 1, math.MaxUint32} {
			value := types.Timestamp(0xffffffff00000000 | uint64(counter))
			op := timestampPart{name: "$tsIncrement", arg: value}
			got, err := op.Process(doc)
			require.NoError(t, err)
			assert.Equal(t, int64(counter), got)
			text, err := coerceExpressionString(value)
			require.NoError(t, err)
			assert.Equal(t, value.Time().Local().Format("Jan _2 15:04:05")+":"+strconv.FormatUint(uint64(counter), 10), text)
		}
	})

	t.Run("SubstringByteBoundaries", func(t *testing.T) {
		for _, length := range []int64{-1, math.MaxInt64} {
			got, err := substrBytes("aé", 1, length)
			require.NoError(t, err)
			assert.Equal(t, "é", got)
		}
		_, err := substrBytes("aé", 1, 1)
		require.Error(t, err)
		_, err = substrBytes("aé", 2, 1)
		require.Error(t, err)
	})

	t.Run("SubstringLargeBounds", func(t *testing.T) {
		op, err := newSubstrBytesOp("abc", int64(math.MaxInt64), int64(math.MaxInt64))
		require.NoError(t, err)

		actual, err := op.Process(doc)
		require.NoError(t, err)
		assert.Equal(t, "", actual)
	})

	t.Run("SubstringFractionRejected", func(t *testing.T) {
		op, err := newSubstrCP("abc", 1.5, int32(1))
		require.NoError(t, err)

		_, err = op.Process(doc)
		var commandErr *handlererrors.CommandError
		require.ErrorAs(t, err, &commandErr)
		require.Equal(t, handlererrors.ErrorCode(34451), commandErr.Code())
	})

	t.Run("IndexLargeBounds", func(t *testing.T) {
		op, err := newIndexOfBytes("abc", "a", int64(math.MaxInt64), int64(math.MaxInt64))
		require.NoError(t, err)

		_, err = op.Process(doc)
		var commandErr *handlererrors.CommandError
		require.ErrorAs(t, err, &commandErr)
		require.Equal(t, handlererrors.ErrIndexOfArrayIntegralBound, commandErr.Code())
	})

	t.Run("ArrayElementLargeIndex", func(t *testing.T) {
		arr, err := types.NewArray(int32(1), int32(2))
		require.NoError(t, err)
		for _, idx := range []int64{math.MinInt64, math.MinInt32 - 1, math.MaxInt32 + 1, math.MaxInt64} {
			op, err := newArrayElemAt(arr, idx)
			require.NoError(t, err)
			_, err = op.Process(doc)
			var commandErr *handlererrors.CommandError
			require.ErrorAs(t, err, &commandErr)
			require.Equal(t, handlererrors.ErrorCode(28691), commandErr.Code())
		}

		for _, idx := range []int64{math.MinInt32, math.MaxInt32} {
			op, err := newArrayElemAt(arr, idx)
			require.NoError(t, err)
			actual, err := op.Process(doc)
			require.NoError(t, err)
			assert.Equal(t, types.Null, actual)
		}
	})

	t.Run("ArraySliceLargeCount", func(t *testing.T) {
		arr, err := types.NewArray(int32(1), int32(2))
		require.NoError(t, err)
		op, err := newSlice(arr, int64(math.MaxInt64))
		require.NoError(t, err)
		_, err = op.Process(doc)
		require.Error(t, err)

		op, err = newSlice(arr, int64(math.MaxInt32))
		require.NoError(t, err)

		actual, err := op.Process(doc)
		require.NoError(t, err)
		assert.Equal(t, 2, actual.(*types.Array).Len())
	})

	t.Run("RangeRejectsLargeArgument", func(t *testing.T) {
		op, err := newRange(int64(math.MaxInt64), int64(math.MaxInt64))
		require.NoError(t, err)

		_, err = op.Process(doc)
		require.Error(t, err)
	})

	t.Run("ArrayIndexLargeBounds", func(t *testing.T) {
		arr, err := types.NewArray(int32(1), int32(2))
		require.NoError(t, err)
		op, err := newIndexOfArray(arr, int32(1), int64(math.MaxInt64), int64(math.MaxInt64))
		require.NoError(t, err)

		_, err = op.Process(doc)
		var commandErr *handlererrors.CommandError
		require.ErrorAs(t, err, &commandErr)
		require.Equal(t, handlererrors.ErrIndexOfArrayIntegralBound, commandErr.Code())
	})

	t.Run("ConvertRejectsNonIntegralTypeCode", func(t *testing.T) {
		_, err := parseConvertTo(2.5)
		require.Error(t, err)
	})

	t.Run("ConvertRejectsOutOfRangeTypeCode", func(t *testing.T) {
		_, err := convertToCodeFromNumber(math.MaxInt64)
		require.Error(t, err)
	})

	t.Run("CheckedInt32Boundaries", func(t *testing.T) {
		min, err := checkedInt32(math.MinInt32)
		require.NoError(t, err)
		assert.Equal(t, int32(math.MinInt32), min)

		max, err := checkedInt32(math.MaxInt32)
		require.NoError(t, err)
		assert.Equal(t, int32(math.MaxInt32), max)

		_, err = checkedInt32(int64(math.MaxInt32) + 1)
		require.Error(t, err)
		_, err = checkedInt32(int64(math.MinInt32) - 1)
		require.Error(t, err)
	})

	t.Run("AggregationIndexDoesNotNarrow", func(t *testing.T) {
		assert.Equal(t, int32(math.MaxInt32), aggregationIndex(math.MaxInt32))
		if strconv.IntSize == 64 {
			large64 := int64(math.MaxInt32)
			large64++
			large := int(large64)
			assert.Equal(t, int64(math.MaxInt32)+1, aggregationIndex(large))
		}
	})

	t.Run("FilterLimitBounds", func(t *testing.T) {
		arr, err := types.NewArray(int32(1), int32(2))
		require.NoError(t, err)
		spec, err := types.NewDocument("input", arr, "cond", true, "limit", int64(math.MaxInt32))
		require.NoError(t, err)
		op, err := newFilter(spec)
		require.NoError(t, err)

		actual, err := op.Process(doc)
		require.NoError(t, err)
		assert.Equal(t, 2, actual.(*types.Array).Len())

		spec.Set("limit", int64(math.MaxInt64))
		op, err = newFilter(spec)
		require.NoError(t, err)
		_, err = op.Process(doc)
		var commandErr *handlererrors.CommandError
		require.ErrorAs(t, err, &commandErr)
		require.EqualValues(t, 327391, commandErr.Code())
	})

	t.Run("DateDoubleOverflowRejected", func(t *testing.T) {
		_, err := asInt("$dateFromParts", "year", float64(math.MaxInt64))
		require.Error(t, err)
	})

	t.Run("NativeIntOverflow", func(t *testing.T) {
		_, err := nativeInt("$dateFromParts", "year", math.MaxInt64)
		if strconv.IntSize == 32 {
			require.Error(t, err)
		} else {
			require.NoError(t, err)
		}
	})
}

func TestLongConversionLimits(t *testing.T) {
	t.Parallel()
	const limit = float64(1 << 63)
	_, err := handlerparams.GetWholeNumberParam(limit)
	require.ErrorIs(t, err, handlerparams.ErrLongExceededPositive)
	for _, value := range []float64{limit, math.Nextafter(-limit, math.Inf(-1)), math.NaN(), math.Inf(1), math.Inf(-1)} {
		_, err := asInt("$dateAdd", "amount", value)
		require.Error(t, err)
		_, err = coerceNumericLong(value)
		require.Error(t, err)
	}
	for value, want := range map[float64]int64{-limit: math.MinInt64, math.Nextafter(limit, 0): math.MaxInt64 - 1023} {
		got, err := asInt("$dateAdd", "amount", value)
		require.NoError(t, err)
		assert.Equal(t, want, got)
		got, err = coerceNumericLong(value)
		require.NoError(t, err)
		assert.Equal(t, want, got)
	}
	_, err = asInt("$dateAdd", "amount", -1.75)
	require.Error(t, err)
	got, err := coerceNumericLong(-1.75)
	require.NoError(t, err)
	assert.Equal(t, int64(-1), got)
	assert.Equal(t, "-1000.0", types.FormatAnyValue(-1000.0))
	assert.Equal(t, "-0.0", types.FormatAnyValue(math.Copysign(0, -1)))
}

func TestVectorConversionLimits(t *testing.T) {
	t.Parallel()
	encode := func(values ...any) ([]byte, error) {
		input, err := types.NewArray(values...)
		require.NoError(t, err)
		result, err := encodeConversionVector(input, int32(types.BinaryVector), binary.LittleEndian)
		return result.B, err
	}
	bits, err := encode(true, int32(0), int32(1), false, false, false, false, true, true)
	require.NoError(t, err)
	assert.Equal(t, []byte{vector.PackedBits, 7, 0xa1, 0x80}, bits)
	ints, err := encode(int32(-128), 127.0, -1.0)
	require.NoError(t, err)
	assert.Equal(t, []byte{vector.Int8, 0, 0x80, 0x7f, 0xff}, ints)
	for n := int32(math.MinInt8); n <= math.MaxInt8; n++ {
		got, err := encode(int32(-1), n, float64(n))
		require.NoError(t, err)
		assert.Equal(t, []byte{vector.Int8, 0, 0xff, byte(n), byte(n)}, got)
	}
	for _, n := range []int32{math.MinInt32, -129, 128, math.MaxInt32} {
		for _, prefix := range []any{int32(-1), 0.5} {
			got, err := encode(prefix, n)
			require.Error(t, err)
			assert.Nil(t, got)
		}
	}
	for _, n := range []float64{
		-129, 128, -0.5, math.Nextafter(-128, -129), math.Nextafter(127, 128),
		-0x1p63, 0x1p63, 0x1p64, math.NaN(), math.Inf(-1), math.Inf(1),
	} {
		floats, err := encode(int32(-1), n)
		require.NoError(t, err)
		assert.Equal(t, vector.Float32, floats[0])
	}
	_, err = encode(true, int32(-1))
	require.Error(t, err)
}

func TestVectorLayoutBounds(t *testing.T) {
	t.Parallel()
	const limit = types.MaxDocumentLen - 2
	for _, tc := range []struct {
		kind        byte
		count, size int
	}{
		{vector.PackedBits, limit * 8, limit + 2},
		{vector.Int8, limit, limit + 2},
		{vector.Float32, limit / 4, 2 + limit/4*4},
	} {
		size, padding, ok := vectorLayout(tc.kind, tc.count)
		require.True(t, ok)
		assert.Equal(t, tc.size, size)
		assert.Zero(t, padding)
		for _, n := range []int{-1, tc.count + 1, math.MaxInt} {
			_, _, ok := vectorLayout(tc.kind, n)
			assert.False(t, ok)
		}
	}
}

func TestQuotedDiagnostics(t *testing.T) {
	t.Parallel()
	const value = "a'\\\n\""
	const quoted = "'a\\'\\\\\\n\\\"'"
	assert.Equal(t, "'plain'", quoteDiagnostic("plain"))
	assert.Equal(t, "\"a'\\\\\\n\\\"\"", types.FormatAnyValue(value))
	assert.Equal(t, quoted+" contains an invalid character for a variable name: '\\''", VariableNameErrorMessage(value, true))
	assert.Contains(t, VariableNameErrorMessage("$"+value, true), "'$"+quoted[1:])
	doc, err := types.NewDocument("$"+value, int32(1))
	require.NoError(t, err)
	_, err = NewOperator(doc)
	require.ErrorContains(t, err, "Unrecognized expression '$"+quoted[1:])
	for _, convert := range []func(any) (any, error){
		toIntValueConv, toLongValueConv, toDoubleValueConv, toObjectIDValueConv, toDateValueConv, toDecimalValueConv,
	} {
		_, err := convert(value)
		require.ErrorContains(t, err, quoted)
		assert.NotContains(t, err.Error(), "\n")
	}
}

func TestConversionDiagnosticEscaping(t *testing.T) {
	t.Parallel()
	for _, convert := range []func(any) (any, error){toIntValueConv, toLongValueConv, toDoubleValueConv, toDecimalValueConv} {
		_, err := convert("0x12\n34")
		require.ErrorContains(t, err, `0x12\n34`)
		assert.NotContains(t, err.Error(), "\n")
	}
	_, err := toObjectIDValueConv("0123456789abcdef0123456\n")
	require.ErrorContains(t, err, `Invalid character found in hex string: \n`)
	assert.NotContains(t, err.Error(), "\n")
}

func TestSetFieldQuotedDiagnostic(t *testing.T) {
	t.Parallel()
	const field = "$field' {$literal: 'value"

	spec, err := types.NewDocument(
		"field", field,
		"input", types.MakeDocument(0),
		"value", int32(1),
	)
	require.NoError(t, err)

	_, err = parseSetField("$setField", spec, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), quoteDiagnostic(field)+" is a field path reference")
	assert.Contains(t, err.Error(), "{$literal: "+quoteDiagnostic(field)+"}")
	assert.NotContains(t, err.Error(), field)
}

func TestDateBinSizeQuotedDiagnostic(t *testing.T) {
	t.Parallel()
	const value = "1' OR '1'='1"

	_, err := dateBinSize(value)
	require.Error(t, err)
	assert.Contains(t, err.Error(), quoteDiagnostic(types.FormatAnyValue(value)))
	assert.NotContains(t, err.Error(), value)
}

func TestDoubleToInt64Bounds(t *testing.T) {
	t.Parallel()

	const limit = float64(1 << 63)
	for input, want := range map[float64]int64{
		-limit:                   math.MinInt64,
		math.Nextafter(limit, 0): math.MaxInt64 - 1023,
		-1.75:                    -1,
	} {
		got, err := doubleToInt64(input, "long")
		require.NoError(t, err)
		assert.Equal(t, want, got)
	}

	payload, err := parseDoubleString("NaN(0xffffffffffffffff)")
	require.NoError(t, err)
	require.True(t, math.IsNaN(payload))

	for _, input := range []float64{payload, limit, math.Nextafter(-limit, math.Inf(-1)), math.Inf(1), math.Inf(-1)} {
		_, err := toLongValueConv(input)
		require.Error(t, err, "long: %v", input)
		_, err = toDateValueConv(input)
		require.Error(t, err, "date: %v", input)
	}
}

func TestBinaryConversionDiagnostics(t *testing.T) {
	t.Parallel()
	for _, b := range []types.Binary{
		{Subtype: types.BinaryEncrypted, B: []byte{0xff}},
		{Subtype: 8, B: []byte{0xff}},
		{B: make([]byte, 1025)},
	} {
		scope, err := types.NewDocument("data", b)
		require.NoError(t, err)
		scoped := types.CodeWithScope{Code: "return data", Scope: scope}
		require.Contains(t, expressionDiagnostic(scoped), "<redacted>")
		text, err := convertCompositeString(scoped)
		require.NoError(t, err)
		require.NotContains(t, text, "<redacted>")
		_, err = decodeBinary(b, "uuid")
		require.ErrorContains(t, err, "<redacted>")
		require.NotContains(t, err.Error(), "FF")
	}
	_, err := encodeBinary("bad\n", types.BinaryUUID, "uuid")
	require.ErrorContains(t, err, `bad\n`)
	require.NotContains(t, err.Error(), "\n")
}
