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
	"fmt"
	"slices"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/fsql"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// ModifyIndex changes visibility and expiration in a writer transaction.
func (r *Registry) ModifyIndex(ctx context.Context, dbName, name string, expiration backends.IndexModification) (*backends.PreviousIndexOptions, error) {
	r.rw.Lock()
	defer r.rw.Unlock()

	db := r.DatabaseGetExisting(ctx, dbName)
	if db == nil {
		return nil, backends.NewError(backends.ErrorCodeCollectionDoesNotExist, nil)
	}
	c := &Collection{Name: name}
	old := new(backends.PreviousIndexOptions)
	var changedName string
	err := db.InTransaction(ctx, func(tx *fsql.Tx) error {
		q := fmt.Sprintf("SELECT table_name, settings FROM %q WHERE name = ?", metadataTableName)
		if err := tx.QueryRowContext(ctx, q, name).Scan(&c.TableName, &c.Settings); err != nil {
			return err
		}
		if c.TimeSeries() {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions,
				"TTL indexes are not supported for time-series collections. Please refer to the documentation and use the top-level 'expireAfterSeconds' option instead")
		}
		if c.Capped() {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "index expiration modification requires an ordinary collection")
		}

		var target *IndexInfo
		for i := range c.Settings.Indexes {
			index := &c.Settings.Indexes[i]
			info, err := index.BackendInfo()
			if err != nil {
				return err
			}
			if expiration.Name != "" && index.Name != expiration.Name ||
				expiration.Name == "" && !slices.Equal(expiration.Key, info.Key) {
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
			target.Key[0].Hashed || target.Key[0].Text || target.Key[0].Sphere2D || target.Key[0].Plane2D) {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "TTL requires a single-field non-_id B-tree index")
		}

		index := must.NotFail(types.NewDocument("name", target.Name))
		if expiration.PrepareUnique != nil || expiration.Unique {
			if err := modifyUniqueness(ctx, tx, c.TableName, target, expiration, old, index); err != nil {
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
		if old.Unique {
			index.Set("unique", true)
		}
		change := backends.CollectionChange{Operation: "modify", Name: name, UUID: c.Settings.UUID}
		previous := c.Settings.Validation
		change.PreviousValidation = &previous
		change.ImagesEnabled = c.Settings.ChangeStreamImages != nil && *c.Settings.ChangeStreamImages
		if index.Len() > 1 {
			change.PreviousIndex = old
			change.ModifiedIndex = index
			changedName = target.Name
		} else if expiration.Images == nil && expiration.Validation == (backends.ValidationOptions{}) {
			// A successful no-op emits an empty modify description without resetting usage.
			return recordWatchedCollectionChanges(ctx, tx, dbName, c.Settings.changeJournalID(), change)
		}
		if expiration.Images != nil || expiration.Validation != (backends.ValidationOptions{}) {
			change.Validation = expiration.Validation
			c.Settings.Validation.Apply(expiration.Validation)
			if expiration.Images != nil {
				if err := refreshImageTriggers(ctx, tx, c); err != nil {
					return err
				}
				change.ModifiedImages = expiration.Images
				c.Settings.ChangeStreamImages = expiration.Images
			}
		}
		q = fmt.Sprintf("UPDATE %q SET settings = ? WHERE name = ? AND table_name = ?", metadataTableName)
		if _, err := tx.ExecContext(ctx, q, &c.Settings, c.Name, c.TableName); err != nil {
			return err
		}
		return recordWatchedCollectionChanges(ctx, tx, dbName, c.Settings.changeJournalID(), change)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, backends.NewError(backends.ErrorCodeCollectionDoesNotExist, nil)
	}
	if err != nil {
		return nil, err
	}

	if r.colls[dbName] == nil {
		r.colls[dbName] = make(map[string]*Collection)
	}
	r.registerIndexUsage(c.Settings.UUID)
	if changedName != "" {
		r.indexUsageCreated(c.Settings.UUID, []string{changedName})
	}
	r.colls[dbName][name] = c
	return old, nil
}
