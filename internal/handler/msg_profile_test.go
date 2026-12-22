// Copyright 2026 FerretDB contributors.
// SPDX-License-Identifier: Apache-2.0

package handler

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func TestTransactionProfileBudget(t *testing.T) {
	t.Parallel()
	var pending transactionProfiles
	small := must.NotFail(types.NewDocument("op", "query"))
	size := int(bson.DocumentSize(small))
	// Leave exactly one record of space in the shared budget.
	large := must.NotFail(types.NewDocument("op", strings.Repeat("x", (1<<20)-2*size+len("query"))))
	pending.add("first", large)
	pending.add("second", large)
	require.NotContains(t, pending.databases, "second")
	pending.add("second", small)
	require.Equal(t, 1<<20, pending.size)
	pending.add("first", small)
	require.Equal(t, []*types.Document{large}, pending.databases["first"])
	require.Equal(t, []*types.Document{small}, pending.databases["second"])
}
