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
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// HashedEqualityValues returns bounded scalar equality operands for index lookups.
func HashedEqualityValues(filter *types.Document, field string) []any {
	if strings.HasPrefix(field, "$") {
		return nil
	}
	value, err := filter.Get(field)
	if err != nil {
		return nil
	}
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
