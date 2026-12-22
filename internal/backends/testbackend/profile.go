// Copyright 2026 FerretDB contributors.
// SPDX-License-Identifier: Apache-2.0

// Package testbackend contains shared backend regression tests.
package testbackend

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// ProfileAppendOrder takes a raw collection so each concurrent batch can
// start at the same timestamp independently of the process clock.
func ProfileAppendOrder(t *testing.T, ctx context.Context, c backends.Collection) {
	t.Helper()
	const writers = 4
	start := make(chan struct{})
	done := make(chan error, writers)
	for range writers {
		docs := []*types.Document{must.NotFail(types.NewDocument("_id", types.NewObjectID())), must.NotFail(types.NewDocument("_id", types.NewObjectID()))}
		for i, doc := range docs {
			doc.SetRecordID(int64(10 + i))
			doc.Freeze()
		}
		go func() {
			<-start
			_, err := c.InsertAll(ctx, &backends.InsertAllParams{Docs: docs})
			done <- err
		}()
	}
	close(start)
	for range writers {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	if t.Failed() {
		return
	}
	res, err := c.Query(ctx, &backends.QueryParams{Sort: must.NotFail(types.NewDocument("$natural", int64(1)))})
	require.NoError(t, err)
	defer res.Iter.Close()
	for i := range writers * 2 {
		_, doc, err := res.Iter.Next()
		require.NoError(t, err)
		require.Equal(t, int64(10+i), doc.RecordID())
	}
}

// ProfileRecreation resumes pending work after a drop and a recreation
// that reuses the old record ID.
func ProfileRecreation(t *testing.T, ctx context.Context, c backends.Collection, uuid func() string, drop, create func()) {
	t.Helper()
	insert := func(id string) error {
		doc := must.NotFail(types.NewDocument("_id", types.NewObjectID()))
		doc.SetRecordID(10)
		doc.Freeze()
		_, err := c.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{doc}, ProfileUUID: id})
		return err
	}
	var recordID int64
	remove := func(id string) int32 {
		res, err := c.DeleteAll(ctx, &backends.DeleteAllParams{RecordIDs: []int64{recordID}, ProfileUUID: id})
		require.NoError(t, err)
		return res.Deleted
	}
	old := uuid()
	require.NotEmpty(t, old)
	drop()
	require.Error(t, insert(old))
	create()
	fresh := uuid()
	require.NotEmpty(t, fresh)
	require.NotEqual(t, old, fresh)
	require.NoError(t, insert(fresh))
	res, err := c.Query(ctx, &backends.QueryParams{})
	require.NoError(t, err)
	_, doc, err := res.Iter.Next()
	res.Iter.Close()
	require.NoError(t, err)
	recordID = doc.RecordID()
	require.Error(t, insert(old))
	require.Zero(t, remove(old))
	require.Equal(t, int32(1), remove(fresh))
}

// ProfileRefresh keeps a writer open while an independent registry changes
// the limits, both with and without a catalog read during the drop.
func ProfileRefresh(t *testing.T, ctx context.Context, admin, writer backends.Database) {
	t.Helper()
	const name = backends.ProfileCollectionName
	list := func() []backends.CollectionInfo {
		result, err := writer.ListCollections(ctx, &backends.ListCollectionsParams{Name: name})
		require.NoError(t, err)
		return result.Collections
	}
	initial := list()
	require.Len(t, initial, 1)
	previous := initial[0].UUID
	c := must.NotFail(writer.Collection(name))
	for limit := int64(2); limit <= 5; limit++ {
		require.NoError(t, admin.DropCollection(ctx, &backends.DropCollectionParams{Name: name}))
		if limit%2 == 1 {
			require.Empty(t, list())
		}
		require.NoError(t, admin.CreateCollection(ctx, &backends.CreateCollectionParams{Name: name, CappedSize: 1 << 20, CappedDocuments: limit}))
		fresh := list()
		require.Len(t, fresh, 1)
		require.Equal(t, limit, fresh[0].CappedDocuments)
		require.NotEmpty(t, fresh[0].UUID)
		require.NotEqual(t, previous, fresh[0].UUID)
		previous = fresh[0].UUID
		doc := must.NotFail(types.NewDocument("_id", types.NewObjectID()))
		_, err := c.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{doc}, ProfileUUID: previous})
		require.NoError(t, err)
		res, err := c.CountAll(ctx, new(backends.CountAllParams))
		require.NoError(t, err)
		require.Equal(t, int64(1), res.Count)
	}
}
