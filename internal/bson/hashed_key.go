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

// Package operators provides aggregation operators.
package bson

import (
	"crypto/md5" // MongoDB hashed index keys use this digest as a checksum.
	"encoding/binary"
	"fmt"
	"hash"
	"math"
	"math/big"

	"go.mongodb.org/mongo-driver/bson/bsontype"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/x/bsonx/bsoncore"

	"github.com/FerretDB/FerretDB/internal/types"
)

// HashedIndexKey computes the MongoDB hashed index key for a supported BSON
// value. A missing value is hashed as BSON null.
func HashedIndexKey(value any) (int64, error) {
	if value == nil {
		value = types.Null
	}
	wrapped, err := types.NewDocument("value", value)
	if err != nil {
		return 0, err
	}
	wireDoc, err := FromDocument(wrapped)
	if err != nil {
		return 0, err
	}
	raw, err := wireDoc.Encode()
	if err != nil {
		return 0, err
	}
	element, err := bsoncore.Document(raw).LookupErr("value")
	if err != nil {
		return 0, err
	}

	digest := md5.New()
	writeHashInt32(digest, 0) // Default index hash seed.
	if err := hashIndexValue(digest, element, nil); err != nil {
		return 0, err
	}
	return int64(binary.LittleEndian.Uint64(digest.Sum(nil))), nil
}

// These tags are the canonical MongoDB BSON sort ranks used by hashed indexes.
var hashTypeTags = map[bsontype.Type]int32{
	bsontype.MinKey: -1, bsontype.MaxKey: 127,
	bsontype.Undefined: 0, bsontype.Null: 5, bsontype.Double: 10, bsontype.Int32: 10, bsontype.Int64: 10, bsontype.Decimal128: 10,
	bsontype.String: 15, bsontype.Symbol: 15, bsontype.EmbeddedDocument: 20, bsontype.Array: 25,
	bsontype.Binary: 30, bsontype.ObjectID: 35, bsontype.Boolean: 40,
	bsontype.DateTime: 45, bsontype.Timestamp: 47, bsontype.Regex: 50, bsontype.DBPointer: 55, bsontype.JavaScript: 60, bsontype.CodeWithScope: 65,
}

func writeHashInt32(digest hash.Hash, value int32) {
	var encoded [4]byte
	binary.LittleEndian.PutUint32(encoded[:], uint32(value))
	_, _ = digest.Write(encoded[:])
}

func hashIndexValue(digest hash.Hash, value bsoncore.Value, name []byte) error {
	tag, ok := hashTypeTags[value.Type]
	if !ok {
		return fmt.Errorf("unsupported BSON type for index hashing: %s", value.Type)
	}
	writeHashInt32(digest, tag)
	if name != nil {
		_, _ = digest.Write(name)
		_, _ = digest.Write([]byte{0})
	}

	switch value.Type {
	case bsontype.CodeWithScope:
		code, scope, ok := value.CodeWithScopeOK()
		if !ok {
			return fmt.Errorf("invalid BSON Code with Scope")
		}
		_, _ = digest.Write([]byte(code))
		_, _ = digest.Write([]byte{0})
		return hashIndexDocument(digest, scope)
	case bsontype.EmbeddedDocument, bsontype.Array:
		return hashIndexDocument(digest, bsoncore.Document(value.Data))
	case bsontype.Double, bsontype.Int32, bsontype.Int64, bsontype.Decimal128:
		var encoded [8]byte
		binary.LittleEndian.PutUint64(encoded[:], uint64(hashIndexNumber(value)))
		_, _ = digest.Write(encoded[:])
	default:
		_, _ = digest.Write(value.Data)
	}
	return nil
}

// hashIndexDocument hashes each field in BSON order and then the end-of-object tag.
func hashIndexDocument(digest hash.Hash, doc bsoncore.Document) error {
	elements, err := doc.Elements()
	if err != nil {
		return err
	}
	for _, element := range elements {
		if err := hashIndexValue(digest, element.Value(), element.KeyBytes()); err != nil {
			return err
		}
	}
	writeHashInt32(digest, 0)
	return nil
}

func hashIndexNumber(value bsoncore.Value) int64 {
	switch value.Type {
	case bsontype.Int32:
		return int64(value.Int32())
	case bsontype.Int64:
		return value.Int64()
	case bsontype.Decimal128:
		return hashIndexDecimal(value.Decimal128())
	}
	number := value.Double()
	const upper = 0x1p63
	switch {
	case math.IsNaN(number):
		return 0
	case number == upper || number <= -upper:
		// Exactly 2^63 retains MongoDB's historical overflow result.
		return math.MinInt64
	case number > upper:
		return math.MaxInt64
	default:
		return int64(number)
	}
}

// MongoDB rounds Decimal128 ties to even, while doubles are truncated.
func hashIndexDecimal(number primitive.Decimal128) int64 {
	if number.IsNaN() {
		return 0
	}
	switch number.IsInf() {
	case -1:
		return math.MinInt64
	case 1:
		return math.MaxInt64
	}
	coefficient, exponent, _ := number.BigInt()
	sign := coefficient.Sign()
	if sign == 0 || exponent < -34 {
		return 0
	}
	if exponent <= 18 {
		if exponent < 0 {
			divisor := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(-exponent)), nil)
			var remainder big.Int
			coefficient.QuoRem(coefficient, divisor, &remainder)
			remainder.Abs(&remainder)
			remainder.Lsh(&remainder, 1)
			cmp := remainder.Cmp(divisor)
			if cmp > 0 || (cmp == 0 && coefficient.Bit(0) != 0) {
				coefficient.Add(coefficient, big.NewInt(int64(sign)))
			}
		} else if exponent > 0 {
			scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(exponent)), nil)
			coefficient.Mul(coefficient, scale)
		}
		if coefficient.IsInt64() {
			return coefficient.Int64()
		}
	}
	if sign < 0 {
		return math.MinInt64
	}
	return math.MaxInt64
}
