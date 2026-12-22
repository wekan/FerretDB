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

package backends_test

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/mysql"
	"github.com/FerretDB/FerretDB/internal/backends/postgresql"
	"github.com/FerretDB/FerretDB/internal/backends/sqlite"
	"github.com/FerretDB/FerretDB/internal/clientconn/conninfo"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
	"github.com/FerretDB/FerretDB/internal/util/state"
	"github.com/FerretDB/FerretDB/internal/util/testutil"
)

func TestSharedValidationCatalog(t *testing.T) {
	for _, backend := range []string{"sqlite", "postgresql", "mysql"} {
		t.Run(backend, func(t *testing.T) {
			ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())
			var uri string
			if backend == "mysql" {
				base := os.Getenv("TEST_MYSQL_URL")
				if base == "" {
					t.Skip("requires a MySQL test server")
				}
				uri = testutil.TestMySQLURI(t, ctx, base)
			} else if backend == "postgresql" {
				base := os.Getenv("TEST_POSTGRESQL_URL")
				if base == "" {
					t.Skip("requires a PostgreSQL test server")
				}
				uri = testutil.TestPostgreSQLURI(t, ctx, base)
			} else {
				uri = testutil.TestSQLiteURI(t, "")
			}
			name := testutil.DatabaseName(t)
			open := func() backends.Database {
				t.Helper()
				sp, err := state.NewProvider("")
				require.NoError(t, err)
				var b backends.Backend
				if backend == "mysql" {
					b, err = mysql.NewBackend(&mysql.NewBackendParams{URI: uri, L: testutil.Logger(t), P: sp})
				} else if backend == "postgresql" {
					b, err = postgresql.NewBackend(&postgresql.NewBackendParams{URI: uri, L: testutil.Logger(t), P: sp, BatchSize: 100})
				} else {
					b, err = sqlite.NewBackend(&sqlite.NewBackendParams{URI: uri, L: testutil.Logger(t), P: sp, BatchSize: 100})
				}
				require.NoError(t, err)
				t.Cleanup(b.Close)
				db, err := b.Database(name)
				require.NoError(t, err)
				return db
			}
			writer := open()
			require.NoError(t, writer.CreateCollection(ctx, &backends.CreateCollectionParams{Name: "orders"}))
			reader := open()
			orders, err := reader.Collection("orders")
			require.NoError(t, err)
			check := func(want backends.ValidationOptions, reject bool) {
				t.Helper()
				checks, err := common.LoadIndexChecks(ctx, orders)
				require.NoError(t, err)
				code, err := checks.ValidateWrite(ctx, must.NotFail(types.NewDocument("_id", int32(1))), nil)
				if reject {
					require.Error(t, err)
					require.Equal(t, handlererrors.ErrDocumentValidationFailure, code)
				} else {
					require.NoError(t, err)
				}
				list, err := reader.ListCollections(ctx, &backends.ListCollectionsParams{Name: "orders"})
				require.NoError(t, err)
				require.Len(t, list.Collections, 1)
				require.Equal(t, want, list.Collections[0].Validation)
			}
			check(backends.ValidationOptions{}, false)
			predicate := must.NotFail(types.NewDocument("qty", must.NotFail(types.NewDocument("$gt", int32(0)))))
			rule, err := common.ParseValidation(must.NotFail(types.NewDocument("validator", predicate, "validationLevel", "strict", "validationAction", "error")))
			require.NoError(t, err)
			set := func(db backends.Database, patch backends.ValidationOptions) {
				t.Helper()
				require.NoError(t, db.(backends.ValidationDatabase).SetValidation(ctx, "orders", patch))
			}
			// Pause after preflight and let a second connection commit collMod.
			stale, err := common.LoadIndexChecks(ctx, orders)
			require.NoError(t, err)
			order := func(id, qty int32) *types.Document { return must.NotFail(types.NewDocument("_id", id, "qty", qty)) }
			_, err = orders.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{order(1, 1), order(2, 0)}})
			require.NoError(t, err)
			_, err = stale.ValidateWrite(ctx, order(3, 0), nil)
			require.NoError(t, err)
			set(writer, rule)
			rejectWrite := func(err error) {
				t.Helper()
				var ce *handlererrors.CommandError
				require.ErrorAs(t, err, &ce)
				require.Equal(t, handlererrors.ErrDocumentValidationFailure, ce.Code())
				var failure *handlererrors.ValidationFailure
				require.ErrorAs(t, ce.Err(), &failure)
				require.NotNil(t, failure.Info)
			}
			_, err = orders.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{order(4, 1), order(3, 0)}, Recheck: stale.RecheckValidation(nil)})
			rejectWrite(err)
			// The valid prefix must have rolled back too.
			_, err = orders.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{order(4, 1)}, Recheck: stale.RecheckValidation(nil)})
			require.NoError(t, err)
			update := func(id, qty int32) error {
				_, err := orders.UpdateAll(ctx, &backends.UpdateAllParams{Docs: []*types.Document{order(id, -1)}, Recheck: stale.RecheckValidation(order(id, qty))})
				return err
			}
			rejectWrite(update(1, 1))
			set(writer, backends.ValidationOptions{Level: "moderate"})
			require.NoError(t, update(2, 0))
			rejectWrite(update(1, 1))
			bypass := common.WithValidationBypass(ctx, must.NotFail(types.NewDocument("bypassDocumentValidation", true)))
			_, err = orders.InsertAll(bypass, &backends.InsertAllParams{Docs: []*types.Document{order(3, 0)}, Recheck: stale.RecheckValidation(nil)})
			require.NoError(t, err)
			set(writer, rule)
			check(rule, true)
			set(reader, backends.ValidationOptions{Action: "warn"})
			rule.Action = "warn"
			check(rule, false)
			set(writer, backends.ValidationOptions{Level: "off"})
			rule.Level = "off"
			check(rule, false)
			set(writer, backends.ValidationOptions{Level: "strict", Action: "error"})
			rule.Level, rule.Action = "strict", "error"
			check(rule, true)
			reader = open()
			orders, err = reader.Collection("orders")
			require.NoError(t, err)
			check(rule, true)

			// MySQL does not expose multi-statement transactions.
			if backend == "mysql" {
				return
			}
			if backend == "sqlite" {
				// Allow the other writer to commit between the read and the write.
				// The default immediate transaction already excludes concurrent writers.
				uri += "?_txlock=deferred"
				reader = open()
				orders, err = reader.Collection("orders")
				require.NoError(t, err)
			}
			for _, op := range []string{"insert", "update"} {
				t.Run(op, func(t *testing.T) {
					require.NoError(t, writer.(backends.ValidationDatabase).SetValidation(ctx, "orders", backends.ValidationOptions{Level: "off"}))
					tx, err := reader.(backends.TransactionDatabase).BeginTransaction(ctx)
					require.NoError(t, err)
					defer tx.Rollback()
					bound := tx.Context(ctx)
					snapshot, err := common.LoadIndexChecks(bound, orders)
					require.NoError(t, err)
					doc := order(5, 0)
					var old *types.Document
					if op == "update" {
						doc = order(1, 0)
						old = order(1, 1)
					}
					_, err = snapshot.ValidateWrite(bound, doc, old)
					require.NoError(t, err)
					require.NoError(t, writer.(backends.ValidationDatabase).SetValidation(ctx, "orders", rule))
					if op == "insert" {
						_, err = orders.InsertAll(bound, &backends.InsertAllParams{Docs: []*types.Document{doc}, Recheck: snapshot.RecheckValidation(nil)})
					} else {
						_, err = orders.UpdateAll(bound, &backends.UpdateAllParams{Docs: []*types.Document{doc}, Recheck: snapshot.RecheckValidation(old)})
					}
					require.ErrorIs(t, err, backends.ErrTransactionConflict)
				})
			}
			check(rule, true)
		})
	}
}
