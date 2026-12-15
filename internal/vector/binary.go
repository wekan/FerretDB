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

package vector

import (
	"encoding/binary"
	"math"
)

// BSON vector element type tags.
const (
	Int8       byte = 0x03
	PackedBits byte = 0x10
	Float32    byte = 0x27
)

// BinaryView exposes validated BSON vector data without allocating components.
type BinaryView struct {
	payload []byte
	count   int
	kind    byte
}

// BinaryError describes an invalid subtype 9 payload.
type BinaryError struct {
	Code    int32
	message string
}

func (e *BinaryError) Error() string { return e.message }

// ParseBinary validates a vector payload and counts its components.
func ParseBinary(data []byte) (BinaryView, *BinaryError) {
	if len(data) == 0 {
		return BinaryView{}, nil
	}
	if len(data) < 2 {
		return BinaryView{}, &BinaryError{10506601, "Invalid BSON vector length"}
	}
	kind, padding, payload := data[0], int(data[1]), data[2:]
	switch kind {
	case PackedBits, Int8, Float32:
	default:
		return BinaryView{}, &BinaryError{10506600, "Invalid BSON vector element type"}
	}
	if padding > 7 || padding != 0 && kind != PackedBits {
		return BinaryView{}, &BinaryError{10506606, "Invalid padding for BSON vector"}
	}
	view := BinaryView{kind: kind, payload: payload}
	switch kind {
	case PackedBits:
		if len(payload) != 0 {
			view.count = len(payload)*8 - padding
		}
	case Int8:
		view.count = len(payload)
	case Float32:
		if len(payload)%4 != 0 {
			return BinaryView{}, &BinaryError{10506602, "Invalid BSON float32 vector length"}
		}
		view.count = len(payload) / 4
	}
	return view, nil
}

// Len returns the number of vector components.
func (v BinaryView) Len() int { return v.count }

// At returns a BSON boolean, int32, or double, depending on the vector element type.
func (v BinaryView) At(i int, order binary.ByteOrder) any {
	switch v.kind {
	case PackedBits:
		return v.payload[i/8]&(1<<uint(7-i%8)) != 0
	case Int8:
		return int32(int8(v.payload[i]))
	default:
		return float64(math.Float32frombits(order.Uint32(v.payload[i*4:])))
	}
}
