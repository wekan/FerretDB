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
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"github.com/google/uuid"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
)

// SetIndexExpiration updates the existing catalog entry while holding the same
// collection lock used by document writes and TTL cleanup.
func (c *collection) SetIndexExpiration(ctx context.Context, expiration backends.IndexExpiration) (*int32, error) {
	old, err := c.ModifyIndex(ctx, backends.IndexModification{IndexExpiration: expiration, SetExpiration: true})
	if err != nil {
		return nil, err
	}
	return old.Expiration, nil
}

// ModifyIndex publishes the planner marker and definition in the same writer transaction.
func (c *collection) ModifyIndex(ctx context.Context, expiration backends.IndexModification) (*backends.PreviousIndexOptions, error) {
	if expiration.Images != nil {
		return nil, backends.ErrChangeJournalUnsupported
	}
	var modified string
	var found bool
	old := new(backends.PreviousIndexOptions)
	err := c.writeDocuments(ctx, false, func(tx *sql.Tx, id int64) error {
		found = true
		p := c.dialect.bind
		var raw []byte
		if err := tx.QueryRowContext(ctx, "SELECT options FROM ferret_collections WHERE collection_id = "+p(1), id).Scan(&raw); err != nil {
			return err
		}
		var options collectionOptions
		if err := json.Unmarshal(raw, &options); err != nil {
			return err
		}
		if options.CappedSize > 0 {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "index modification requires an ordinary collection")
		}

		if expiration.Name == backends.DefaultIndexName ||
			slices.Equal(expiration.Key, []backends.IndexKeyPair{{Field: "_id"}}) {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "cannot modify the _id index")
		}

		indexes, err := (catalog{db: tx, dialect: c.dialect}).indexDefinitions(ctx, id, nil)
		if err != nil {
			return err
		}
		var target *backends.IndexInfo
		for i := range indexes {
			index := &indexes[i]
			if expiration.Name != "" && index.Name != expiration.Name ||
				expiration.Name == "" && !slices.Equal(expiration.Key, index.Key) {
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
		if expiration.SetExpiration && (len(target.Key) != 1 || target.Key[0].Hashed || target.Key[0].Text ||
			target.Key[0].Sphere2D || target.Key[0].Plane2D) {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "TTL requires a single-field non-_id B-tree index")
		}

		wasConverted := target.ConvertedUnique
		if expiration.PrepareUnique != nil || expiration.Unique {
			if err := c.modifyUniqueness(ctx, tx, id, target, expiration, old); err != nil {
				return err
			}
			if expiration.DryRun || old.Violations.Len() > 0 {
				return nil
			}
		}
		if expiration.Validation != (backends.ValidationOptions{}) {
			options.Validation.Apply(expiration.Validation)
			encoded, err := json.Marshal(options)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "UPDATE ferret_collections SET options = "+p(1)+" WHERE collection_id = "+p(2), encoded, id); err != nil {
				return err
			}
		}
		if expiration.SetExpiration {
			old.Expiration = target.ExpireAfterSeconds
			target.ExpireAfterSeconds = &expiration.Seconds
		}
		if expiration.Hidden != nil && *expiration.Hidden != target.Hidden {
			previous := target.Hidden
			old.Hidden = &previous
			target.Hidden = *expiration.Hidden
		}
		if !expiration.SetExpiration && old.Hidden == nil && old.PrepareUnique == nil && !old.Unique && wasConverted == target.ConvertedUnique {
			return nil
		}
		modified = target.Name
		definition, err := marshalIndexVersion(*target, uuid.NewString())
		if err != nil {
			return err
		}
		key := sha256.Sum256([]byte(target.Name))
		q := "UPDATE ferret_indexes SET definition = " + p(1) + ", equality_field = " + p(2) + " WHERE collection_id = " + p(3) + " AND index_key = " + p(4)
		_, err = tx.ExecContext(ctx, q, c.dialect.binaryValue(definition), plannerField(*target), id, key[:])
		return err
	})
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, backends.NewError(backends.ErrorCodeCollectionDoesNotExist, nil)
	}
	if modified != "" {
		c.resetUsage([]string{modified}, false)
	}
	return old, nil
}

// matchesExpirationPolicy verifies the selected index against the catalog
// under the writer lock.
func (c *collection) matchesExpirationPolicy(ctx context.Context, tx *sql.Tx, id int64, expected *backends.IndexInfo) (bool, error) {
	p := c.dialect.bind
	key := sha256.Sum256([]byte(expected.Name))
	var raw []byte
	err := tx.QueryRowContext(ctx, "SELECT definition FROM ferret_indexes WHERE collection_id = "+p(1)+" AND index_key = "+p(2),
		id, key[:]).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	index, err := unmarshalIndex(raw)
	if err != nil {
		return false, err
	}
	if index.Name != expected.Name || index.ExpireAfterSeconds == nil ||
		*index.ExpireAfterSeconds != *expected.ExpireAfterSeconds || !slices.Equal(index.Key, expected.Key) {
		return false, nil
	}
	a, b := index.PartialFilterExpression, expected.PartialFilterExpression
	if a == nil || b == nil {
		return a == b, nil
	}
	return types.CompareForAggregation(a, b) == types.Equal, nil
}

func (c *collection) documentStillExpires(
	ctx context.Context, tx *sql.Tx, id int64, key []byte, match func(*types.Document) (bool, error),
) (bool, error) {
	p := c.dialect.bind
	var raw []byte
	q := "SELECT document FROM ferret_documents WHERE collection_id = " + p(1) + " AND document_key = " + p(2)
	err := tx.QueryRowContext(ctx, q, id, key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	doc, err := sjson.Unmarshal(raw)
	if err != nil {
		return false, err
	}
	return match(doc)
}
