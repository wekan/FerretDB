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

package common_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/backends/indexcollation"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func TestFilterImpliesCompositeCollation(t *testing.T) {
	t.Parallel()
	collator, err := indexcollation.New(must.NotFail(types.NewDocument("locale", "en", "strength", int32(1))))
	require.NoError(t, err)
	ctx := aggregations.WithCollation(context.Background(), collator.Transform())
	bound := func(label string) *types.Document {
		arr := must.NotFail(types.NewArray(label))
		obj := must.NotFail(types.NewDocument("tags", arr))
		return must.NotFail(types.NewDocument("v", must.NotFail(types.NewDocument("$gte", obj))))
	}
	for _, tc := range []struct {
		query, partial string
		binary, locale bool
	}{
		{"Z", "a", false, true}, {"a", "Z", true, false}, {"E", "é", false, true},
	} {
		query, partial := bound(tc.query), bound(tc.partial)
		eligible, err := common.FilterImpliesContext(ctx, query, partial)
		require.NoError(t, err)
		require.Equal(t, tc.locale, eligible)
		require.True(t, types.Identical(query, bound(tc.query)))
		require.True(t, types.Identical(partial, bound(tc.partial)))
		eligible, err = common.FilterImplies(query, partial)
		require.NoError(t, err)
		require.Equal(t, tc.binary, eligible)
	}
}
