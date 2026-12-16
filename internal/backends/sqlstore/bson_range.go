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

package sqlstore

import (
	"crypto/sha256"
	"encoding/binary"
	"time"

	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

var (
	bsonRangePrefix      = sha256.Sum256([]byte("ferretdb ordered bson v2"))
	bsonRangeCoverageKey = sha256.Sum256([]byte("ferretdb range coverage: bson v2"))
)

// bsonRangeKey stores a prefix of BSON comparison order. Changing the
// encoding requires new prefix and coverage identifiers so old keys cannot
// exclude a matching document.
func bsonRangeKey(value any, unbounded byte) []byte {
	var key [32]byte
	copy(key[:15], bsonRangePrefix[:])
	if value == nil {
		key[15] = unbounded
		return key[:]
	}
	key[15] = types.BSONTypeRank(value)
	w := rangeWriter{remaining: key[16:]}
	w.value(value)
	return key[:]
}

type rangeWriter struct{ remaining []byte }

func (w *rangeWriter) put(b byte) {
	if len(w.remaining) > 0 {
		w.remaining[0] = b
		w.remaining = w.remaining[1:]
	}
}

func (w *rangeWriter) write(data []byte) {
	w.remaining = w.remaining[copy(w.remaining, data):]
}

// Escape embedded zero bytes as 00 01, reserving 00 00 for end of text.
func (w *rangeWriter) text(s string) {
	for i := 0; i < len(s) && len(w.remaining) > 0; i++ {
		w.put(s[i])
		if s[i] == 0 {
			w.put(1)
		}
	}
	w.put(0)
	w.put(0)
}

func (w *rangeWriter) value(value any) {
	if len(w.remaining) == 0 {
		return
	}
	switch v := value.(type) {
	case *types.Document:
		it := v.Iterator()
		defer it.Close()
		for i := 0; i < v.Len() && len(w.remaining) > 0; i++ {
			name, elem, err := it.Next()
			must.NoError(err)
			w.put(types.BSONTypeRank(elem))
			w.text(name)
			w.value(elem)
		}
		w.put(0)
	case *types.Array:
		for i := 0; i < v.Len() && len(w.remaining) > 0; i++ {
			elem := must.NotFail(v.Get(i))
			w.put(types.BSONTypeRank(elem))
			w.value(elem)
		}
		w.put(0)
	case string:
		w.text(v)
	case types.Symbol:
		w.text(string(v))
	case types.Binary:
		w.write(binary.BigEndian.AppendUint32(nil, uint32(len(v.B))))
		w.put(byte(v.Subtype))
		w.write(v.B)
	case types.ObjectID:
		w.write(v[:])
	case bool:
		if v {
			w.put(1)
		} else {
			w.put(0)
		}
	case time.Time:
		w.write(dateRangeKey(v.UnixMilli())[24:])
	case types.Timestamp:
		w.write(binary.BigEndian.AppendUint64(nil, uint64(v)))
	case types.Regex:
		w.text(v.Pattern)
		w.text(v.Options)
	case types.JavaScript:
		w.text(string(v))
	case types.CodeWithScope:
		w.text(string(v.Code))
		w.value(v.Scope)
	case types.DBPointer:
		w.write(binary.BigEndian.AppendUint32(nil, uint32(len(v.Namespace))))
		w.text(v.Namespace)
		w.write(v.ID[:])
	case types.MinKeyType, types.MaxKeyType, types.NullType, types.UndefinedType:
	// The type rank fully determines the value.
	default:
		if key := numericRangeKey(v); key != nil {
			w.write(key[24:])
		}
		// A rounded number may tie with a different value. Appending a
		// sibling in that case could reverse the exact comparison.
		w.remaining = nil
	}
}
