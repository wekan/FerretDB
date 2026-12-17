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

package oplog

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

type journalBackend struct {
	backends.Backend
	dest *journalDestination
}

func (b journalBackend) Database(string) (backends.Database, error) {
	return journalDatabase{dest: b.dest}, nil
}

type journalDatabase struct {
	backends.Database
	dest *journalDestination
}

func (d journalDatabase) ListCollections(context.Context, *backends.ListCollectionsParams) (*backends.ListCollectionsResult, error) {
	return &backends.ListCollectionsResult{Collections: []backends.CollectionInfo{{Name: oplogCollection, UUID: "01234567-1234-1234-1234-0123456789ab"}}}, nil
}
func (d journalDatabase) Collection(string) (backends.Collection, error) { return d.dest, nil }

type journalDestination struct {
	backends.Collection
	err  error
	docs []*types.Document
}

func (d *journalDestination) InsertAll(_ context.Context, params *backends.InsertAllParams) (*backends.InsertAllResult, error) {
	if d.err == nil {
		d.docs = append(d.docs, params.Docs...)
	}
	return &backends.InsertAllResult{}, d.err
}

type testStorage struct {
	bindErr, commitErr error
	commits, rollbacks int
}

func (s *testStorage) Context(ctx context.Context) context.Context { return ctx }
func (s *testStorage) ContextForDatabase(ctx context.Context, name string) (context.Context, error) {
	if name != oplogDatabase {
		return nil, errors.New("unexpected database")
	}
	return ctx, s.bindErr
}
func (s *testStorage) Commit() error   { s.commits++; return s.commitErr }
func (s *testStorage) Rollback() error { s.rollbacks++; return nil }

func TestJournalTransaction(t *testing.T) {
	t.Parallel()
	failure := errors.New("oplog unavailable")
	for _, scenario := range []string{"commit", "rollback", "empty", "bind failure", "append failure", "commit failure"} {
		t.Run(scenario, func(t *testing.T) {
			storage := new(testStorage)
			notifications := 0
			tx := &journalTransaction{Transaction: storage, multi: storage, lifetime: context.Background(), lsid: types.MakeDocument(0), notify: func() {
				require.Equal(t, 1, storage.commits)
				notifications++
			}}
			ctx := tx.Context(context.Background())
			require.Same(t, tx, ctx.Value(journalKey{}))
			other, err := tx.ContextForDatabase(ctx, oplogDatabase)
			require.NoError(t, err)
			require.Same(t, tx, other.Value(journalKey{}))
			dest := new(journalDestination)
			if scenario == "bind failure" {
				storage.bindErr = failure
			}
			if scenario == "append failure" {
				dest.err = failure
			}
			if scenario != "empty" {
				err = record(ctx, journalBackend{dest: dest}, nil, tx.notify, "test.items", 1, func(int) *document { return &document{op: "d", o: types.MakeDocument(0)} })
				if storage.bindErr != nil {
					require.ErrorIs(t, err, failure)
				} else {
					require.NoError(t, err)
				}
				require.Zero(t, notifications)
			}
			switch scenario {
			case "rollback":
				require.NoError(t, tx.Rollback())
				require.Equal(t, 1, storage.rollbacks)
			case "bind failure", "append failure":
				require.ErrorIs(t, tx.Commit(), failure)
				require.Zero(t, storage.commits)
				require.Equal(t, 1, storage.rollbacks)
			case "commit failure":
				storage.commitErr = failure
				require.ErrorIs(t, tx.Commit(), failure)
			default:
				require.NoError(t, tx.Commit())
			}
			if scenario == "commit" {
				require.Equal(t, 1, notifications)
			} else {
				require.Zero(t, notifications)
			}
		})
	}
}

func TestJournalTransactionChain(t *testing.T) {
	t.Parallel()
	storage := new(testStorage)
	dest := new(journalDestination)
	notifications := 0
	tx := &journalTransaction{Transaction: storage, multi: storage, lifetime: context.Background(), number: 42, lsid: types.MakeDocument(0), notify: func() { notifications++ }}
	ctx := tx.Context(tx.lifetime)
	recordInsert := func(id int32) {
		t.Helper()
		err := record(ctx, journalBackend{dest: dest}, nil, tx.notify, "test.items", 1, func(int) *document {
			return &document{op: "i", o: must.NotFail(types.NewDocument("_id", id))}
		})
		require.NoError(t, err)
	}
	for i := int32(1); i <= 3; i++ {
		recordInsert(i)
		// Simulate a full record without allocating large documents.
		tx.size = types.MaxDocumentLen
		require.Len(t, dest.docs, int(i-1))
		require.Zero(t, notifications)
	}
	require.NoError(t, tx.Commit())
	require.Equal(t, 1, notifications)
	require.Len(t, dest.docs, 3)
	prev := types.Timestamp(0)
	for i, doc := range dest.docs {
		require.Equal(t, int64(42), must.NotFail(doc.Get("txnNumber")))
		link := must.NotFail(doc.Get("prevOpTime")).(*types.Document)
		require.Equal(t, prev, must.NotFail(link.Get("ts")))
		prev = must.NotFail(doc.Get("ts")).(types.Timestamp)
		body := must.NotFail(doc.Get("o")).(*types.Document)
		if i < 2 {
			require.Equal(t, true, must.NotFail(body.Get("partialTxn")))
			require.False(t, body.Has("count"))
		} else {
			require.False(t, body.Has("partialTxn"))
			require.Equal(t, int64(3), must.NotFail(body.Get("count")))
		}
	}
}
