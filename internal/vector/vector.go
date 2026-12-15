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

// Package vector decodes BSON vectors and computes vector similarities.
package vector

import (
	"encoding/binary"
	"math"

	"github.com/FerretDB/FerretDB/internal/types"
)

// MaxDimensions limits the size of embeddings accepted by the aggregation engine.
const MaxDimensions = 4096

// Decode reads a finite numeric array or a BSON binary subtype 9 vector.
// Invalid data or a vector larger than MaxDimensions returns nil.
func Decode(value any) []float64 {
	return DecodeWithLimit(value, MaxDimensions)
}

// DecodeWithLimit validates a vector using the destination engine's dimension limit.
func DecodeWithLimit(value any, maxDimensions int) []float64 {
	switch value := value.(type) {
	case *types.Array:
		if value.Len() > maxDimensions {
			return nil
		}
		vec := make([]float64, value.Len())
		for i := range vec {
			component, _ := value.Get(i)
			switch n := component.(type) {
			case float64:
				vec[i] = n
			case int32:
				vec[i] = float64(n)
			case int64:
				vec[i] = float64(n)
			default:
				return nil
			}
			if math.IsInf(vec[i], 0) || math.IsNaN(vec[i]) {
				return nil
			}
		}
		return vec
	case types.Binary:
		if value.Subtype != types.BinaryVector || len(value.B) < 2 {
			return nil
		}
		vec, err := ParseBinary(value.B)
		if err != nil || vec.Len() > maxDimensions || vec.Len() == 0 && value.B[1] != 0 {
			return nil
		}
		result := make([]float64, vec.Len())
		for i := range result {
			switch n := vec.At(i, binary.LittleEndian).(type) {
			case int32:
				result[i] = float64(n)
			case float64:
				if math.IsInf(n, 0) || math.IsNaN(n) {
					return nil
				}
				result[i] = n
			case bool:
				if n {
					result[i] = 1
				}
			}
		}
		return result
	}
	return nil
}

// Normalize scales v in place to unit length and reports whether it is nonzero.
func Normalize(v []float64) bool {
	var scale float64
	for _, n := range v {
		scale = max(scale, math.Abs(n))
	}
	if scale == 0 {
		return false
	}

	var magnitude float64
	for i := range v {
		v[i] /= scale
		magnitude += v[i] * v[i]
	}
	magnitude = math.Sqrt(magnitude)
	for i := range v {
		v[i] /= magnitude
	}
	return true
}

// DotProduct returns the dot product of two vectors of equal length.
func DotProduct(a, b []float64) float64 {
	var result float64
	for i, n := range a {
		result += n * b[i]
	}
	return result
}

// Cosine returns the cosine similarity of two vectors of equal length.
// It normalizes the supplied slices in place.
func Cosine(a, b []float64) float64 {
	if !Normalize(a) || !Normalize(b) {
		return 0
	}
	return min(1, max(-1, DotProduct(a, b)))
}

// Euclidean returns the Euclidean distance between vectors of equal length.
func Euclidean(a, b []float64) float64 {
	var distance float64
	for i, n := range a {
		distance = math.Hypot(distance, n-b[i])
	}
	return distance
}
