// Copyright 2026 FerretDB contributors.
// SPDX-License-Identifier: Apache-2.0

package testbackend

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// SearchIndexPublication races separate backend instances against the same
// catalog row and verifies that a stale drop cannot remove a newer index.
func SearchIndexPublication(t *testing.T, ctx context.Context, owner string, a, b backends.Collection) {
	t.Helper()
	id := owner + "/ann"
	record := func(public string) *types.Document {
		return must.NotFail(types.NewDocument("_id", id, "owner", owner, "id", public, "name", "ann"))
	}
	_, err := a.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{record("original")}})
	require.NoError(t, err)
	type publication struct {
		revision string
		result   *backends.UpdateAllResult
		err      error
	}
	done := make(chan publication, 2)
	start := make(chan struct{})
	for revision, catalog := range map[string]backends.Collection{"left": a, "right": b} {
		go func() {
			doc := record("original")
			doc.Set("revision", revision)
			<-start
			result, err := catalog.UpdateAll(ctx, &backends.UpdateAllParams{Docs: []*types.Document{doc}, SearchIndexRevision: "original"})
			done <- publication{revision, result, err}
		}()
	}
	close(start)
	var winner string
	var updated int32
	for range 2 {
		r := <-done
		var conflict *handlererrors.CommandError
		if errors.As(r.err, &conflict) && conflict.Code() == handlererrors.ErrWriteConflict {
			continue
		}
		require.NoError(t, r.err)
		updated += r.result.Updated
		if r.result.Updated == 1 {
			winner = r.revision
		}
	}
	require.EqualValues(t, 1, updated)
	drop := func(revision string, want int) {
		t.Helper()
		res, err := a.DeleteAll(ctx, &backends.DeleteAllParams{IDs: []any{id}, SearchIndexRevision: revision})
		require.NoError(t, err)
		require.EqualValues(t, want, res.Deleted)
	}
	drop("original", 0)
	drop(winner, 1)
	_, err = b.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{record("recreated")}})
	require.NoError(t, err)
	res, err := a.UpdateAll(ctx, &backends.UpdateAllParams{Docs: []*types.Document{record("stale")}, SearchIndexRevision: winner})
	require.NoError(t, err)
	require.Zero(t, res.Updated)
	drop(winner, 0)
	drop("recreated", 1)
}
