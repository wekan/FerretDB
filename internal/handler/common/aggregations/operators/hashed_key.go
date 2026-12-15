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
// Operators are used in aggregation stages to filter and model data.
// This package contains all operators apart from the accumulation operators,
// which are stored and described in accumulators package.
//
// Accumulators that can be used outside of accumulation with different behaviour (like `$sum`),
// should be stored in both operators and accumulators packages.
package operators

import (
	"crypto/md5" // MongoDB hashed index keys use this digest as a checksum.
	"encoding/binary"
	"fmt"
	"hash"
	"math"

	"go.mongodb.org/mongo-driver/bson/bsontype"
	"go.mongodb.org/mongo-driver/x/bsonx/bsoncore"

	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/types"
)

type toHashedIndexKey struct {
	arg any
}

func newToHashedIndexKey(args ...any) (Operator, error) {
	if len(args) != 1 {
		return nil, newOperatorError(ErrArgsInvalidLen, "$toHashedIndexKey",
			fmt.Sprintf("Expression $toHashedIndexKey takes exactly 1 arguments. %d were passed in.", len(args)))
	}
	return &toHashedIndexKey{arg: args[0]}, nil
}

func (o *toHashedIndexKey) Process(doc *types.Document) (any, error) {
	value, err := evaluateExpression(o.arg, doc)
	if err != nil {
		return nil, err
	}
	if value == nil {
		value = types.Null
	}
	wrapped, err := types.NewDocument("value", value)
	if err != nil {
		return nil, err
	}
	wireDoc, err := bson.FromDocument(wrapped)
	if err != nil {
		return nil, err
	}
	raw, err := wireDoc.Encode()
	if err != nil {
		return nil, err
	}
	element, err := bsoncore.Document(raw).LookupErr("value")
	if err != nil {
		return nil, err
	}

	digest := md5.New()
	writeHashInt32(digest, 0) // Default index hash seed.
	if err := hashIndexValue(digest, element, nil); err != nil {
		return nil, err
	}
	return int64(binary.LittleEndian.Uint64(digest.Sum(nil))), nil
}

// These tags are the canonical MongoDB BSON sort ranks used by hashed indexes.
var hashTypeTags = map[bsontype.Type]int32{
	bsontype.Null: 5, bsontype.Double: 10, bsontype.Int32: 10, bsontype.Int64: 10,
	bsontype.String: 15, bsontype.EmbeddedDocument: 20, bsontype.Array: 25,
	bsontype.Binary: 30, bsontype.ObjectID: 35, bsontype.Boolean: 40,
	bsontype.DateTime: 45, bsontype.Timestamp: 47, bsontype.Regex: 50,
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
	case bsontype.EmbeddedDocument, bsontype.Array:
		// BSON arrays use their decimal positions as field names.
		elements, err := bsoncore.Document(value.Data).Elements()
		if err != nil {
			return err
		}
		for _, element := range elements {
			if err := hashIndexValue(digest, element.Value(), element.KeyBytes()); err != nil {
				return err
			}
		}
		writeHashInt32(digest, 0) // End-of-object tag has no field name.
	case bsontype.Double, bsontype.Int32, bsontype.Int64:
		var encoded [8]byte
		binary.LittleEndian.PutUint64(encoded[:], uint64(hashIndexNumber(value)))
		_, _ = digest.Write(encoded[:])
	default:
		_, _ = digest.Write(value.Data)
	}
	return nil
}

func hashIndexNumber(value bsoncore.Value) int64 {
	switch value.Type {
	case bsontype.Int32:
		return int64(value.Int32())
	case bsontype.Int64:
		return value.Int64()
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
