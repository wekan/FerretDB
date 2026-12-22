// Copyright 2026 FerretDB contributors.
// SPDX-License-Identifier: Apache-2.0

package common

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func TestProfileFindKeys(t *testing.T) {
	index := &backends.IndexInfo{Name: "tenant_tags", Key: []backends.IndexKeyPair{{Field: "tenant"}, {Field: "tags", Descending: true}}}
	p := &FindParams{Filter: must.NotFail(types.NewDocument("tenant", "west"))}
	count := FindKeyCounter(p, index, []string{"tenant", "tags"})
	require.NotNil(t, count)
	tags := types.MakeArray(3)
	tags.Append("a", "a", "b")
	for tenant, want := range map[string]int{"west": 2, "east": 0} {
		n, err := count(t.Context(), must.NotFail(types.NewDocument("tenant", tenant, "tags", tags)))
		require.NoError(t, err)
		require.Equal(t, want, n)
	}
	require.Nil(t, FindKeyCounter(p, index, []string{"tenant"}))
	require.Nil(t, FindKeyCounter(p, nil, nil))
	for _, filter := range []*types.Document{
		must.NotFail(types.NewDocument("tags", "a")),
		must.NotFail(types.NewDocument("tenant", "west", "active", true)),
		must.NotFail(types.NewDocument("tenant", tags)),
		must.NotFail(types.NewDocument("tenant", must.NotFail(types.NewDocument("$ne", "west")))),
	} {
		require.Nil(t, FindKeyCounter(&FindParams{Filter: filter}, index, nil))
	}
	index.Sparse = true
	require.Nil(t, FindKeyCounter(p, index, nil))
	index.Sparse = false
	index.Key[1].Hashed = true
	require.Nil(t, FindKeyCounter(p, index, nil))
}
