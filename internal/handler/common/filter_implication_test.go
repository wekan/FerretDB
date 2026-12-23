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

package common

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func TestFilterImplies(t *testing.T) {
	t.Parallel()
	field := func(test any) *types.Document {
		return must.NotFail(types.NewDocument("value", test))
	}
	term := func(op string, value any) *types.Document {
		return must.NotFail(types.NewDocument(op, value))
	}
	in := func(values ...any) *types.Document {
		return term("$in", must.NotFail(types.NewArray(values...)))
	}
	mixed := field(term("$type", must.NotFail(types.NewArray("string", int64(16)))))
	tests := []struct {
		name           string
		query, partial *types.Document
		implies        bool
	}{
		{"inclusive query cannot imply strict lower bound", field(term("$gte", int32(7))), field(term("$gt", int32(7))), false},
		{"strict query implies inclusive bound", field(term("$gt", int32(7))), field(term("$gte", int32(7))), true},
		{"same bound across numeric types", field(term("$lte", float64(7))), field(term("$lte", int64(7))), true},
		{"opposite bounds", field(term("$gt", int32(7))), field(term("$lte", int32(7))), false},
		{"unrelated BSON types", field(term("$gt", "7")), field(term("$gt", int32(7))), false},
		{"all alternatives imply range", field(in(int32(8), int32(9))), field(term("$gt", int32(7))), true},
		{"one alternative violates range", field(in(int32(7), int32(9))), field(term("$gt", int32(7))), false},
		{"equality implies membership", field(int32(7)), field(in(int32(5), int32(7))), true},
		{"regex membership requires a value", field(in(types.Regex{Pattern: "^a"})), field(term("$exists", int32(1))), true},
		{"negated null membership requires a value", field(term("$not", in(types.Null))), field(term("$exists", true)), true},
		{"negated numeric membership accepts missing", field(term("$not", in(int32(2)))), field(term("$exists", true)), false},
		{"dotted negation can match empty array", term("a.b", term("$ne", types.Null)), term("a.b", term("$exists", true)), false},
		{"dotted negated membership can match empty array", term("a.b", term("$not", in(types.Null))), term("a.b", term("$exists", true)), false},
		{"dotted size requires a value", term("a.b", term("$size", int32(0))), term("a.b", term("$exists", true)), true},
		{"non-null equality implies existence", field(int32(7)), field(term("$exists", true)), true},
		{"same scalar at different paths does not imply equality", field(int32(7)), term("other", int32(7)), false},
		{"array branch operators must match", field(in(term("nested", int32(7)))), field(in(term("other", int32(7)))), false},
		{"equivalent mixed type filters", field(term("$type", must.NotFail(types.NewArray("int", int32(2))))), mixed, true},
		{"mixed type filter does not imply one member", mixed, field(term("$type", "string")), false},
		{"null equality matches missing", field(types.Null), field(term("$exists", true)), false},
		{"null membership matches missing", field(in(types.Null, int32(7))), field(term("$exists", true)), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			implies, err := FilterImplies(tt.query, tt.partial)
			require.NoError(t, err)
			require.Equal(t, tt.implies, implies)
		})
	}
}
