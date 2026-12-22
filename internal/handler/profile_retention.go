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

// Keep only totals. Rebuild them on restart, after a failed write or
// cleanup, or when the collection identity or exact row count changes.
type profileUsage struct {
	uuid         string
	count, bytes int64
}

func measureProfileUsage(ctx context.Context, coll backends.Collection, uuid string) (profileUsage, error) {
	u := profileUsage{uuid: uuid}
	res, err := coll.Query(ctx, new(backends.QueryParams))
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
		u.count++
		u.bytes += bson.DocumentSize(doc)
	}
}

func (u *profileUsage) trim(ctx context.Context, coll backends.Collection, info *backends.CollectionInfo) error {
	over := func() bool {
		return u.bytes > info.CappedSize || info.CappedDocuments > 0 && u.count > info.CappedDocuments
	}
	// Bound the number of SQL parameters and close readers before deleting.
	for over() {
		const batch = 128
		res, err := coll.Query(ctx, &backends.QueryParams{Sort: must.NotFail(types.NewDocument("$natural", int64(1))), Limit: batch})
		if err != nil {
			return err
		}
		var ids []int64
		for over() && len(ids) < batch {
			_, doc, err := res.Iter.Next()
			if err != nil {
				res.Iter.Close()
				return err
			}
			ids = append(ids, doc.RecordID())
			u.count--
			u.bytes -= bson.DocumentSize(doc)
		}
		res.Iter.Close()
		deleted, err := coll.DeleteAll(ctx, &backends.DeleteAllParams{RecordIDs: ids})
		if err != nil {
			return err
		}
		if int(deleted.Deleted) != len(ids) {
			return errors.New("profile collection changed during retention cleanup")
		}
	}
	return nil
}
