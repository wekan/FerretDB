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
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func TestSparseElementMembership(t *testing.T) {
	t.Parallel()
	doc := func(key string, value any) *types.Document { return must.NotFail(types.NewDocument(key, value)) }
	elem := func(key string, value any) *types.Document { return doc(key, doc("$elemMatch", value)) }
	either := func(left, right *types.Document) *types.Document {
		return doc("$or", must.NotFail(types.NewArray(left, right)))
	}
	fields := []string{"orders.lines.sku", "orders.2fa", "orders.0.sku", "orders.01", "orders.1", "outside"}
	require.True(t, SparseFilterImpliesMembership(elem("orders", doc("0", types.Null)), []string{"orders.0"}))
	line := elem("lines", doc("sku", "A"))
	for _, tc := range []struct {
		name  string
		child *types.Document
		want  bool
	}{
		{"nested array", line, true},
		{"relative disjunction", either(line, doc("2fa", false)), true},
		{"unrelated root field", either(line, doc("outside", false)), false},
		{"literal leading zero", doc("01", "A"), true},
		{"inner slot alone", doc("1", "A"), false},
		{"missing sibling", must.NotFail(types.NewDocument("1", "A", "tag", types.Null)), false},
		{"required sibling", must.NotFail(types.NewDocument("1", "A", "tag", true)), true},
		{"required sibling applies across logical branches", must.NotFail(types.NewDocument("tag", true, "$or", must.NotFail(types.NewArray(doc("1", "A"), line)))), true},
		{"nested zero loses outer proof", elem("0", doc("sku", "A")), false},
		{"numeric child", doc("0.sku", "A"), false},
		{"nested missing", elem("lines", doc("sku", types.Null)), false},
		{"negated nested null", elem("lines", doc("sku", doc("$ne", types.Null))), false},
		{"scalar comparison", doc("$gt", int32(1)), false},
	} {
		require.Equal(t, tc.want, SparseFilterImpliesMembership(elem("orders", tc.child), fields), tc.name)
	}
}
