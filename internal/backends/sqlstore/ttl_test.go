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

package sqlstore

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/indexbounds"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func testTTL(t *testing.T, ctx context.Context, c *collection) {
	t.Helper()
	past, future := time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
	makeDoc := func(id, policy string, date time.Time) *types.Document {
		return must.NotFail(types.NewDocument("_id", id, "policy", policy, "token", id, "dates", must.NotFail(types.NewArray(date))))
	}
	_, err := c.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{
		makeDoc("expires", "short", past), makeDoc("later", "short", past), makeDoc("retain", "short", past),
	}})
	require.NoError(t, err)

	filter := must.NotFail(types.NewDocument("policy", "short"))
	index := backends.IndexInfo{
		Name: "dates", Key: []backends.IndexKeyPair{{Field: "dates"}}, PartialFilterExpression: filter,
	}
	_, err = c.CreateIndexes(ctx, &backends.CreateIndexesParams{Indexes: []backends.IndexInfo{
		index, {Name: "token", Key: []backends.IndexKeyPair{{Field: "token"}}, Unique: true},
	}})
	require.NoError(t, err)
	enabled := true
	_, err = c.SetIndexExpiration(ctx, backends.IndexExpiration{Name: "dates", Seconds: 1, Images: &enabled})
	require.ErrorIs(t, err, backends.ErrChangeJournalUnsupported)
	old, err := c.SetIndexExpiration(ctx, backends.IndexExpiration{Name: "dates", Seconds: 3600, Validation: backends.ValidationOptions{Level: "moderate"}})
	require.NoError(t, err)
	require.Nil(t, old)
	old, err = c.SetIndexExpiration(ctx, backends.IndexExpiration{Key: index.Key})
	require.NoError(t, err)
	require.NotNil(t, old)
	require.EqualValues(t, 3600, *old)
	list, err := c.ListIndexes(ctx, &backends.ListIndexesParams{})
	require.NoError(t, err)
	require.Len(t, list.Indexes, 3)
	require.Equal(t, "moderate", list.Validation.Level)
	index = list.Indexes[1]
	require.Equal(t, "dates", index.Name)
	require.NotNil(t, index.ExpireAfterSeconds)
	require.Zero(t, *index.ExpireAfterSeconds)
	require.Equal(t, types.Equal, types.CompareForAggregation(filter, index.PartialFilterExpression))

	_, err = c.UpdateAll(ctx, &backends.UpdateAllParams{Docs: []*types.Document{
		makeDoc("later", "short", future), makeDoc("retain", "long", past),
	}})
	require.NoError(t, err)

	cutoff := time.Now()
	path := must.NotFail(types.NewPathFromString("dates"))
	params := &backends.DeleteAllParams{
		IDs: []any{"expires", "later", "retain"},
		TTLMatch: func(doc *types.Document) (bool, error) {
			matched, err := common.FilterDocumentContext(ctx, doc, filter)
			if err != nil || !matched {
				return false, err
			}
			return indexbounds.HasExpiredDateKey(doc, path, cutoff)
		},
	}
	stale := index
	differentSeconds := int32(3600)
	stale.ExpireAfterSeconds = &differentSeconds
	params.TTLIndex = &stale
	result, err := c.DeleteAll(ctx, params)
	require.NoError(t, err)
	require.Zero(t, result.Deleted)
	require.Empty(t, result.DeletedIDs)

	params.TTLIndex = &index
	match := params.TTLMatch
	recheckErr := errors.New("TTL recheck failed")
	params.TTLMatch = func(doc *types.Document) (bool, error) {
		if must.NotFail(doc.Get("_id")) == "later" {
			return false, recheckErr
		}
		return match(doc)
	}
	_, err = c.DeleteAll(ctx, params)
	require.ErrorIs(t, err, recheckErr)
	count, err := c.CountAll(ctx, &backends.CountAllParams{})
	require.NoError(t, err)
	require.EqualValues(t, 3, count.Count)

	// Cancel after deleting the first document and its unique index key.
	// The second document does not expire, and the third must not be read.
	cancelCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var checked []any
	params.TTLMatch = func(doc *types.Document) (bool, error) {
		id := must.NotFail(doc.Get("_id"))
		checked = append(checked, id)
		if id == "later" {
			cancel()
			return false, nil
		}
		return match(doc)
	}
	_, err = c.DeleteAll(cancelCtx, params)
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, []any{"expires", "later"}, checked)
	count, err = c.CountAll(ctx, &backends.CountAllParams{})
	require.NoError(t, err)
	require.EqualValues(t, 3, count.Count)
	params.TTLMatch = match

	result, err = c.DeleteAll(ctx, params)
	require.NoError(t, err)
	require.EqualValues(t, 1, result.Deleted)
	require.Equal(t, []any{"expires"}, result.DeletedIDs)
	count, err = c.CountAll(ctx, &backends.CountAllParams{})
	require.NoError(t, err)
	require.EqualValues(t, 2, count.Count)
	reused := must.NotFail(types.NewDocument("_id", "replacement", "token", "expires"))
	_, err = c.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{reused}})
	require.NoError(t, err)
}
