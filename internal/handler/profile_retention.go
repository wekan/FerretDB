// Copyright 2026 FerretDB contributors.
// SPDX-License-Identifier: Apache-2.0

package handler

import (
	"context"
	"errors"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// Appends followed by eviction can leave the row count unchanged. Track
// the oldest profiler-generated ID as well as the totals and collection UUID.
type profileUsage struct {
	uuid         string
	oldest       types.ObjectID
	count, bytes int64
}

func profileHead(ctx context.Context, coll backends.Collection, limit int64) (*backends.QueryResult, error) {
	return coll.Query(ctx, &backends.QueryParams{Sort: must.NotFail(types.NewDocument("$natural", int64(1))), Limit: limit})
}

func profileID(doc *types.Document) types.ObjectID {
	value, _ := doc.Get("_id")
	id, _ := value.(types.ObjectID)
	return id
}

func measureProfileUsage(ctx context.Context, coll backends.Collection, uuid string) (profileUsage, error) {
	u := profileUsage{uuid: uuid}
	res, err := profileHead(ctx, coll, 0)
	if err != nil {
		return u, err
	}
	defer res.Iter.Close()
	for {
		_, doc, err := res.Iter.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			return u, nil
		}
		if err != nil {
			return u, err
		}
		if u.count == 0 {
			u.oldest = profileID(doc)
		}
		u.count++
		u.bytes += bson.DocumentSize(doc)
	}
}

var errProfileChanged = errors.New("profile collection changed during retention cleanup")

// Reuse the eviction read to check the cache when the cap is full.
func (u *profileUsage) reconcile(ctx context.Context, coll backends.Collection, info *backends.CollectionInfo, count int64) error {
	if u.count == count && u.uuid == info.UUID && u.oldest != (types.ObjectID{}) {
		if err := u.trimChecked(ctx, coll, info, true); !errors.Is(err, errProfileChanged) {
			return err
		}
	}
	measured, err := measureProfileUsage(ctx, coll, info.UUID)
	if err != nil {
		return err
	}
	*u = measured
	return u.trim(ctx, coll, info)
}

func (u *profileUsage) trim(ctx context.Context, coll backends.Collection, info *backends.CollectionInfo) error {
	return u.trimChecked(ctx, coll, info, false)
}

func (u *profileUsage) trimChecked(ctx context.Context, coll backends.Collection, info *backends.CollectionInfo, check bool) error {
	over := func() bool {
		return u.bytes > info.CappedSize || info.CappedDocuments > 0 && u.count > info.CappedDocuments
	}
	// Bound the number of SQL parameters and close readers before deleting.
	for check || over() {
		const batch = 128
		// Read one survivor so the next batch can verify its starting ID.
		limit := int64(1)
		if over() {
			limit = batch + 1
		}
		res, err := profileHead(ctx, coll, limit)
		if err != nil {
			return err
		}
		var ids []int64
		for {
			_, doc, err := res.Iter.Next()
			if err != nil {
				res.Iter.Close()
				if errors.Is(err, iterator.ErrIteratorDone) {
					return errProfileChanged
				}
				return err
			}
			id := profileID(doc)
			if len(ids) == 0 && u.oldest != (types.ObjectID{}) && id != u.oldest {
				res.Iter.Close()
				return errProfileChanged
			}
			if !over() || len(ids) == batch {
				u.oldest = id
				break
			}
			ids = append(ids, doc.RecordID())
			u.count--
			u.bytes -= bson.DocumentSize(doc)
			if u.count == 0 {
				u.oldest = types.ObjectID{}
				break
			}
		}
		res.Iter.Close()
		if len(ids) == 0 {
			return nil
		}
		check = false
		deleted, err := coll.DeleteAll(ctx, &backends.DeleteAllParams{RecordIDs: ids, ProfileUUID: info.UUID})
		if err != nil {
			return err
		}
		if int(deleted.Deleted) != len(ids) {
			return errProfileChanged
		}
	}
	return nil
}
