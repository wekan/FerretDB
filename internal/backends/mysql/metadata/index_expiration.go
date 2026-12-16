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

package metadata

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/util/fsql"
)

// ReadIndexCatalog reads a known collection's latest committed index metadata.
func (r *Registry) ReadIndexCatalog(ctx context.Context, dbName, name string) (*Collection, error) {
	p, err := r.getPool(ctx)
	if err != nil {
		return nil, err
	}
	r.rw.RLock()
	current := r.collectionGet(dbName, name)
	r.rw.RUnlock()
	if current == nil {
		return nil, nil
	}
	loaded, err := readCollectionIndexes(ctx, p, dbName, current.TableName, "")
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if loaded.Name != name {
		return nil, nil
	}
	return loaded, nil
}

// SetIndexExpiration changes TTL settings while holding the same catalog row
// lock that protects TTL cleanup from a concurrent policy change.
func (r *Registry) SetIndexExpiration(ctx context.Context, dbName, name string, expiration backends.IndexExpiration) (*int32, error) {
	p, err := r.getPool(ctx)
	if err != nil {
		return nil, err
	}
	r.rw.Lock()
	defer r.rw.Unlock()
	c := r.collectionGet(dbName, name)
	if c == nil {
		return nil, backends.NewError(backends.ErrorCodeCollectionDoesNotExist, nil)
	}

	var old *int32
	var updated *Collection
	err = p.InTransaction(ctx, func(tx *fsql.Tx) error {
		var err error
		updated, err = LockCollectionIndexes(ctx, tx, dbName, c.TableName, true)
		if err != nil {
			return err
		}
		if updated.Name != name {
			return backends.NewError(backends.ErrorCodeCollectionDoesNotExist, nil)
		}
		if updated.Capped() {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "index expiration modification requires an ordinary collection")
		}

		var target *IndexInfo
		for i := range updated.Indexes {
			index := &updated.Indexes[i]
			if expiration.Name != "" && index.Name != expiration.Name ||
				expiration.Name == "" && !slices.Equal(expiration.Key, index.BackendInfo().Key) {
				continue
			}
			if target != nil {
				return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "multiple indexes match the key pattern; specify an index name")
			}
			target = index
		}
		if target == nil {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrIndexNotFound, "cannot find index to modify")
		}
		if len(target.Key) != 1 || target.Name == backends.DefaultIndexName ||
			target.Key[0].Hashed || target.Key[0].Sphere2D || target.Key[0].Plane2D {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "TTL requires a single-field non-_id B-tree index")
		}

		counts, err := ReadIndexCounts(ctx, tx, dbName, c.TableName)
		if errors.Is(err, backends.ErrIndexAccessStatsUnavailable) {
			target.StatsOffset = 0
			target.StatsSince = time.Time{}
		} else if err != nil {
			return err
		} else {
			target.StatsOffset = counts[target.Index]
			target.StatsSince = time.Now().UTC()
		}
		old = target.ExpireAfterSeconds
		target.ExpireAfterSeconds = &expiration.Seconds
		return storeCollectionIndexes(ctx, tx, dbName, updated)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, backends.NewError(backends.ErrorCodeCollectionDoesNotExist, nil)
	}
	if err != nil {
		return nil, err
	}
	updated.RecordOrderColumn = c.RecordOrderColumn
	r.colls[dbName][name] = updated
	return old, nil
}
