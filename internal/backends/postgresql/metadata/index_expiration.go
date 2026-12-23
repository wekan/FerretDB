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
	"errors"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/postgresql/metadata/pool"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// MatchTTLIndex pins the database catalog against concurrent DDL and checks
// that the original collection and TTL policy still exist.
func MatchTTLIndex(ctx context.Context, tx pgx.Tx, dbName string, collection *Collection, expected *backends.IndexInfo) (bool, error) {
	const lock = "SELECT pg_advisory_xact_lock_shared(hashtext('ferretdb database journal'), hashtext($1))"
	if _, err := tx.Exec(ctx, lock, dbName); err != nil {
		return false, err
	}
	current := *collection
	err := readCollectionMetadata(ctx, tx, dbName, &current)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil || current.UUID != collection.UUID {
		return false, err
	}
	for _, existing := range current.Indexes {
		if existing.Name != expected.Name {
			continue
		}
		actual := existing.BackendInfo()
		if actual.ExpireAfterSeconds == nil || *actual.ExpireAfterSeconds != *expected.ExpireAfterSeconds ||
			!slices.Equal(actual.Key, expected.Key) {
			return false, nil
		}
		a, b := actual.PartialFilterExpression, expected.PartialFilterExpression
		if a == nil || b == nil {
			return a == b, nil
		}
		return types.CompareForAggregation(a, b) == types.Equal, nil
	}
	return false, nil
}

// ReadIndexCatalog reads the current index metadata for a known collection,
// including TTL changes committed through another registry.
func (r *Registry) ReadIndexCatalog(ctx context.Context, dbName, name string, tx pgx.Tx) (*Collection, error) {
	p, err := r.getPool(ctx)
	if err != nil {
		return nil, err
	}
	r.rw.RLock()
	current := r.visibleCollection(ctx, dbName, name)
	native := r.nativePostgreSQL
	r.rw.RUnlock()
	if current == nil || !native {
		return current, nil
	}
	var source interface {
		QueryRow(context.Context, string, ...any) pgx.Row
	} = p
	if tx != nil {
		source = tx
	}
	if err := readCollectionMetadata(ctx, source, dbName, current); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return current, nil
}

// ModifyIndex updates visibility, TTL and the reported scan baseline atomically.
func (r *Registry) ModifyIndex(ctx context.Context, dbName, name string, expiration backends.IndexModification) (*backends.PreviousIndexOptions, error) {
	p, err := r.getPool(ctx)
	if err != nil {
		return nil, err
	}
	r.rw.Lock()
	defer r.rw.Unlock()
	if !r.nativePostgreSQL {
		return nil, backends.ErrIndexExpirationUnsupported
	}
	c := r.collectionGet(dbName, name)
	if c == nil {
		return nil, backends.NewError(backends.ErrorCodeCollectionDoesNotExist, nil)
	}
	old := new(backends.PreviousIndexOptions)
	err = pool.InTransaction(ctx, p, func(tx pgx.Tx) error {
		if err := lockDatabaseJournalDDL(ctx, tx, dbName); err != nil {
			return err
		}
		if err := readCollectionMetadata(ctx, tx, dbName, c); err != nil {
			return err
		}
		if c.Capped() {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "index modification requires an ordinary collection")
		}

		var target *IndexInfo
		for i := range c.Indexes {
			index := &c.Indexes[i]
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
		if expiration.SetExpiration && (len(target.Key) != 1 || target.Name == backends.DefaultIndexName ||
			target.Key[0].Text || target.Key[0].Hashed || target.Key[0].Sphere2D || target.Key[0].Plane2D) {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "TTL requires a single-field non-_id B-tree index")
		}

		index := must.NotFail(types.NewDocument("name", target.Name))
		if expiration.PrepareUnique != nil || expiration.Unique {
			if err := modifyUnique(ctx, tx, dbName, c.TableName, target, expiration, old, index); err != nil {
				return err
			}
			if expiration.DryRun || old.Violations.Len() > 0 {
				return nil
			}
		}
		if expiration.SetExpiration {
			old.Expiration = target.ExpireAfterSeconds
			target.ExpireAfterSeconds = &expiration.Seconds
			index.Set("expireAfterSeconds", int64(expiration.Seconds))
		}
		if expiration.Hidden != nil && target.Hidden != *expiration.Hidden {
			if target.Name == backends.DefaultIndexName {
				return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "cannot hide the _id index")
			}
			previous := target.Hidden
			old.Hidden = &previous
			target.Hidden = *expiration.Hidden
			index.Set("hidden", target.Hidden)
		}
		change := backends.CollectionChange{Operation: "modify", Name: name, UUID: c.UUID}
		previous := c.Validation
		change.PreviousValidation = &previous
		change.ImagesEnabled = c.ChangeStreamImages != nil && *c.ChangeStreamImages
		if index.Len() > 1 {
			change.PreviousIndex = old
			change.ModifiedIndex = index
			const stats = "SELECT idx_scan, pg_catalog.clock_timestamp() FROM pg_catalog.pg_stat_all_indexes WHERE schemaname = $1 AND relname = $2 AND indexrelname = $3"
			if err := tx.QueryRow(ctx, stats, dbName, c.TableName, target.PgIndex).Scan(&target.StatsOffset, &target.StatsSince); err != nil {
				return err
			}
			target.StatsSince = target.StatsSince.UTC()
		} else if expiration.Images == nil && expiration.Validation == (backends.ValidationOptions{}) {
			// A successful no-op emits an empty modify description without resetting usage.
			return recordWatchedCollectionChanges(ctx, tx, dbName, c.changeJournalID(), change)
		}
		if expiration.Images != nil || expiration.Validation != (backends.ValidationOptions{}) {
			table := pgx.Identifier{dbName, c.TableName}.Sanitize()
			if _, err := tx.Exec(ctx, "LOCK TABLE "+table+" IN SHARE ROW EXCLUSIVE MODE"); err != nil {
				return err
			}
			change.Validation = expiration.Validation
			c.Validation.Apply(expiration.Validation)
			if expiration.Images != nil {
				if err := refreshImageTriggers(ctx, tx, dbName, c); err != nil {
					return err
				}
				change.ModifiedImages = expiration.Images
				c.ChangeStreamImages = expiration.Images
			}
		}
		if err := writeCollectionIndexMetadata(ctx, tx, dbName, c); err != nil {
			return err
		}
		return recordWatchedCollectionChanges(ctx, tx, dbName, c.changeJournalID(), change)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, backends.NewError(backends.ErrorCodeCollectionDoesNotExist, nil)
	}
	if err != nil {
		return nil, err
	}
	r.colls[dbName][name] = c
	return old, nil
}
