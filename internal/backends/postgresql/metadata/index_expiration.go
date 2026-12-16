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
	"github.com/FerretDB/FerretDB/internal/types"
)

// MatchTTLIndex pins the database catalog against concurrent DDL and checks
// that the original collection and TTL policy still exist.
func MatchTTLIndex(ctx context.Context, tx pgx.Tx, dbName string, collection *Collection, expected *backends.IndexInfo) (bool, error) {
	const lock = "SELECT pg_advisory_xact_lock_shared(hashtext('ferretdb database journal'), hashtext($1))"
	if _, err := tx.Exec(ctx, lock, dbName); err != nil {
		return false, err
	}
	current := *collection
	err := readCollectionInTransaction(ctx, tx, dbName, &current)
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
