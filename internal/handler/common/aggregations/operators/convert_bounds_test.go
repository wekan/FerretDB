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
	"math"
	"strconv"
	"testing"

	"github.com/FerretDB/FerretDB/internal/types"
)

func TestConversionBoundariesAndQuoting(t *testing.T) {
	for _, v := range []float64{-0x1p63, math.Nextafter(0x1p63, 0)} {
		if got, err := doubleToInt64(v, "long"); err != nil || float64(got) != v {
			t.Fatalf("%v: %v, %v", v, got, err)
		}
	}
	for _, v := range []float64{math.Nextafter(-0x1p63, math.Inf(-1)), 0x1p63, math.NaN()} {
		if _, err := doubleToInt64(v, "long"); err == nil {
			t.Fatalf("accepted %v", v)
		}
	}
	got, err := convertCompositeString(types.DBPointer{Namespace: `a"b`})
	if err != nil || got != strconv.Quote(`DBRef("a\"b", 000000000000000000000000)`) {
		t.Fatalf("%s, %v", got, err)
	}
	if s := quotedBinaryDiagnostic(types.Binary{B: []byte{255}}); s != `'BinData(0, "FF")'` {
		t.Fatal(s)
	}
	if s := quotedBinaryDiagnostic(types.Binary{Subtype: 8, B: []byte{255}}); s != "'BinData(8, <redacted>)'" {
		t.Fatal(s)
	}
}

func TestConversionPayloadAndBinaryDelimiters(t *testing.T) {
	for text, bits := range map[string]uint64{
		"NaN(0x7ffffffffffff)":      0x7fffffffffffffff,
		"NaN(0x8000000000000)":      0x7ff8000000000000,
		"-NaN(0xffffffffffffffff)":  0xffffffffffffffff,
		"NaN(18446744073709551616)": 0x7ff8000000000000,
	} {
		v, err := parseDoubleString(text)
		if err != nil || math.Float64bits(v) != bits {
			t.Fatalf("%s: got %#x, %v", text, math.Float64bits(v), err)
		}
		if _, err := doubleToInt64(v, "long"); err == nil {
			t.Fatalf("accepted %s as a long", text)
		}
	}
	for _, v := range []float64{-1.75, 1.75} {
		if got, err := doubleToInt64(v, "long"); err != nil || float64(got) != math.Trunc(v) {
			t.Fatalf("%v: %v, %v", v, got, err)
		}
	}
	input := types.Binary{B: []byte{0x27, 0x22, 0x5c, 0x0a}}
	if got := quotedBinaryDiagnostic(input); got != `'BinData(0, "27225C0A")'` {
		t.Fatal(got)
	}
}
