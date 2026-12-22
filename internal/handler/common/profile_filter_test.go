// Copyright 2026 FerretDB contributors.
// SPDX-License-Identifier: Apache-2.0

package common

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func TestProfileFilter(t *testing.T) {
	t.Parallel()
	doc := func(fields ...any) *types.Document { return must.NotFail(types.NewDocument(fields...)) }
	array := func(items ...any) *types.Array { return must.NotFail(types.NewArray(items...)) }
	filter := doc("op", "query", "errCode", doc("$exists", false), "nreturned", doc("$gt", int32(0)),
		"$expr", doc("$gt", array("$docsExamined", doc("$multiply", array(int32(10), "$nreturned")))))
	require.NoError(t, ValidateProfileFilter(filter))
	filter.Freeze()
	for _, tc := range []struct {
		examined, returned int64
		want               bool
	}{
		{20, 2, false}, {21, 2, true}, {21, 0, false}, {21, 3, false},
	} {
		record := doc("op", "query", "docsExamined", tc.examined, "nreturned", tc.returned)
		matched, err := FilterDocument(record, filter)
		require.NoError(t, err)
		require.Equal(t, tc.want, matched, "%v", tc)
		record.Set("errCode", int32(2))
		matched, err = FilterDocument(record, filter)
		require.NoError(t, err)
		require.False(t, matched)
	}
	// Profiling predicates must not broaden partial index eligibility.
	for _, predicate := range []*types.Document{
		doc("op", doc("$nin", array("insert"))), doc("errCode", doc("$exists", false)),
		doc("$nor", array(doc("op", "remove"))), doc("$expr", doc("$gt", array("$millis", int32(5)))),
	} {
		require.NoError(t, ValidateProfileFilter(predicate))
		require.Error(t, ValidatePartialFilter(nil, predicate))
	}
}
