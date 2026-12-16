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

package stages

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func TestVectorSearchCandidateConjunction(t *testing.T) {
	t.Parallel()
	d := func(fields ...any) *types.Document { return must.NotFail(types.NewDocument(fields...)) }
	tenant := d("tenant", "public")
	access := d("access.tenant", d("$eq", "public"))
	and := func(clauses ...any) *types.Document { return d("$and", must.NotFail(types.NewArray(clauses...))) }
	search := &VectorSearch{
		filter:      and(tenant, and(access)),
		filterPaths: []string{"tenant", "access.tenant"},
	}
	require.Equal(t, d("tenant", "public", "access.tenant", "public"), search.CandidateFilter(true, false, false))
	for _, filter := range []*types.Document{
		and(tenant, tenant),
		and(tenant, d("unindexed", true)),
		and(tenant, d("access.tenant", d("$ne", "private"))),
		and(tenant, d("$or", must.NotFail(types.NewArray(access)))),
	} {
		search.filter = filter
		require.Equal(t, tenant, search.CandidateFilter(true, false, false))
	}
	search.filter = d("$or", must.NotFail(types.NewArray(tenant, access)))
	require.Nil(t, search.CandidateFilter(true, false, false))
	search.filter = and(tenant, d("access.tenant", d("$in", must.NotFail(types.NewArray(int32(1), "public")))))
	require.Equal(t, tenant, search.CandidateFilter(false, false, false))
	require.NotNil(t, search.CandidateFilter(true, false, false))
	search.filter = d("tenant", int32(7))
	require.Nil(t, search.CandidateFilter(false, false, false))
}
