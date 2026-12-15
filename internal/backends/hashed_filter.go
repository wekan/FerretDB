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

package backends

import (
	"math"
	"strings"
	"time"

	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// HashedEqualityValues returns bounded scalar equality operands for index lookups.
func HashedEqualityValues(filter *types.Document, field string) []any {
	if strings.HasPrefix(field, "$") {
		return nil
	}
	if value, err := filter.Get(field); err == nil {
		if values := hashedEqualityOperands(value); len(values) != 0 {
			return values
		}
	}
	conjunction, _ := filter.Get("$and")
	if branches, ok := conjunction.(*types.Array); ok {
		for i := 0; i < branches.Len(); i++ {
			branch, ok := must.NotFail(branches.Get(i)).(*types.Document)
			if !ok {
				continue
			}
			if values := HashedEqualityValues(branch, field); len(values) != 0 {
				return values
			}
		}
	}
	return nil
}

func hashedEqualityOperands(value any) []any {
	spec, ok := value.(*types.Document)
	if !ok {
		return []any{value}
	}
	if spec.Len() != 1 {
		return nil
	}
	switch spec.Command() {
	case "$eq":
		return []any{must.NotFail(spec.Get("$eq"))}
	case "$in":
		arr, ok := must.NotFail(spec.Get("$in")).(*types.Array)
		if !ok || arr.Len() > 128 {
			return nil
		}
		values := make([]any, arr.Len())
		for i := range values {
			values[i] = must.NotFail(arr.Get(i))
		}
		return values
	default:
		return nil
	}
}

// WithoutHashedIndexFields removes the indexed fields from separate SQL
// pushdown. The complete filter remains authoritative in the command handler.
func WithoutHashedIndexFields(filter *types.Document, fields []string) *types.Document {
	if len(fields) == 0 {
		return filter
	}
	residual := filter.DeepCopy()
	removeHashedIndexFields(residual, fields)
	return residual
}

func removeHashedIndexFields(filter *types.Document, fields []string) {
	for _, field := range fields {
		filter.Remove(field)
	}

	value, _ := filter.Get("$and")
	branches, ok := value.(*types.Array)
	if !ok {
		return
	}
	residual := types.MakeArray(branches.Len())
	for i := 0; i < branches.Len(); i++ {
		value := must.NotFail(branches.Get(i))
		if branch, ok := value.(*types.Document); ok {
			removeHashedIndexFields(branch, fields)
			if branch.Len() == 0 {
				continue
			}
		}
		residual.Append(value)
	}
	if residual.Len() == 0 {
		filter.Remove("$and")
	} else {
		filter.Set("$and", residual)
	}
}

// ScalarEqualityHash returns a hash suitable for BSON equality candidates.
func ScalarEqualityHash(value any) (int64, bool) {
	switch v := value.(type) {
	case float64:
		if math.IsNaN(v) {
			return 0, false
		}
	case int32, int64, string, bool, time.Time, types.NullType, types.ObjectID, types.Binary, types.Timestamp:
	default:
		// In particular, regex operands and composite values can compare by
		// rules other than byte equality, so their hash is unsafe for pruning.
		return 0, false
	}
	hash, err := bson.HashedIndexKey(value)
	return hash, err == nil
}

// AppendNumericEqualityJSON appends all SJSON spellings for a finite BSON
// number. Equal integers and doubles can have different encodings, especially
// near the int64 limits. Both signed zero spellings are included.
func AppendNumericEqualityJSON(args []any, value any) ([]any, bool) {
	var integer int64
	var floating float64
	switch v := value.(type) {
	case int32:
		integer, floating = int64(v), float64(v)
	case int64:
		integer, floating = v, float64(v)
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return args, false
		}
		if v < -0x1p63 || v >= 0x1p63 || math.Trunc(v) != v {
			return append(args, string(must.NotFail(sjson.MarshalSingleValue(v)))), true
		}
		integer, floating = int64(v), v
	default:
		return args, false
	}

	encoded := string(must.NotFail(sjson.MarshalSingleValue(integer)))
	args = append(args, encoded)
	if integer == 0 {
		return append(args, "-0"), true
	}
	if floating < 0x1p63 && int64(floating) == integer {
		if alternate := string(must.NotFail(sjson.MarshalSingleValue(floating))); alternate != encoded {
			args = append(args, alternate)
		}
	}
	return args, true
}
