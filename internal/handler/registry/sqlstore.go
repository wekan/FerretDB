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

//go:build ferretdb_enterprise_sql

package registry

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"time"

	"github.com/FerretDB/FerretDB/internal/backends/sqlstore"
	"github.com/FerretDB/FerretDB/internal/handler"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"github.com/FerretDB/FerretDB/internal/util/logging"
)

func init() {
	registry["hana-sql"] = newSQLHandler("hana-sql", sqlstore.HANA, func(opts *NewHandlerOpts) string { return opts.HANASQLURL })
	if slices.Contains(sql.Drivers(), "turso") {
		registry["turso"] = newSQLHandler("turso", sqlstore.Turso, func(opts *NewHandlerOpts) string { return opts.TursoURL })
	}
	if slices.Contains(sql.Drivers(), "duckdb") {
		registry["duckdb"] = newSQLHandler("duckdb", sqlstore.DuckDB, func(opts *NewHandlerOpts) string { return opts.DuckDBURL })
	}
	registry["libsql"] = newSQLHandler("libsql", sqlstore.LibSQL, func(opts *NewHandlerOpts) string { return opts.LibSQLURL })
	registry["turso-cloud"] = newSQLHandler("turso-cloud", sqlstore.TursoCloud, func(opts *NewHandlerOpts) string { return opts.TursoCloudURL })
	registry["firebird"] = newSQLHandler("firebird", sqlstore.Firebird, func(opts *NewHandlerOpts) string { return opts.FirebirdURL })
	registry["oracle"] = newSQLHandler("oracle", sqlstore.Oracle, func(opts *NewHandlerOpts) string { return opts.OracleURL })
	registry["sqlserver"] = newSQLHandler("sqlserver", sqlstore.SQLServer, func(opts *NewHandlerOpts) string { return opts.SQLServerURL })
}

func newSQLHandler(name string, dialect sqlstore.Dialect, getURL func(*NewHandlerOpts) string) newHandlerFunc {
	return func(opts *NewHandlerOpts) (*handler.Handler, CloseBackendFunc, error) {
		uri := getURL(opts)
		if uri == "" {
			return nil, nil, fmt.Errorf("%s handler requires a database URL", name)
		}
		timeout := opts.SetupTimeout
		if timeout <= 0 {
			timeout = 30 * time.Second
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		b, err := sqlstore.NewBackend(ctx, dialect, uri)
		if err != nil {
			return nil, nil, lazyerrors.Error(err)
		}

		handlerOpts := &handler.NewOpts{
			Backend:          b,
			DisablePlainAuth: true,
			TCPHost:          opts.TCPHost,
			ReplSetName:      opts.ReplSetName,

			SetupDatabase: opts.SetupDatabase,
			SetupUsername: opts.SetupUsername,
			SetupPassword: opts.SetupPassword,
			SetupTimeout:  opts.SetupTimeout,

			L:             logging.WithName(opts.Logger, name),
			ConnMetrics:   opts.ConnMetrics,
			StateProvider: opts.StateProvider,

			DisablePushdown:           opts.DisablePushdown,
			VectorPrefilterPushdown:   true,
			VectorPrefilterAllNumeric: true,
			VectorPrefilterDates:      true,
			EnableNestedPushdown:      opts.EnableNestedPushdown,
			NestedPushdownSuperset:    true,
			CappedCleanupPercentage:   opts.CappedCleanupPercentage,
			CappedCleanupInterval:     opts.CappedCleanupInterval,
			TTLCleanupInterval:        opts.TTLCleanupInterval,
			SessionRefreshInterval:    opts.SessionRefreshInterval,
			TestSessionTimeout:        opts.TestSessionTimeout,
			EnableNewAuth:             opts.EnableNewAuth,
			BatchSize:                 opts.BatchSize,
			MaxBsonObjectSizeBytes:    opts.MaxBsonObjectSizeBytes,
		}

		h, err := handler.New(handlerOpts)
		if err != nil {
			return nil, b.Close, lazyerrors.Error(err)
		}

		return h, b.Close, nil
	}
}
