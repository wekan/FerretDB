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

package postgresql

import (
	"context"
	"fmt"
	"io"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/backends"
)

type failedCommitTx struct {
	pgx.Tx
	err error
}

func (tx failedCommitTx) Commit(context.Context) error { return fmt.Errorf("commit: %w", tx.err) }
func (failedCommitTx) Rollback(context.Context) error  { return pgx.ErrTxClosed }

type unsentCommit struct{}

func (unsentCommit) Error() string     { return "not sent" }
func (unsentCommit) SafeToRetry() bool { return true }

func TestTransactionCommitOutcome(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		cause   error
		unknown bool
	}{
		{io.EOF, true},
		{io.ErrUnexpectedEOF, true},
		{&pgconn.PgError{Code: "40003"}, true},
		{&pgconn.PgError{Code: "08007"}, true},
		{&pgconn.PgError{Severity: "FATAL"}, true},
		{unsentCommit{}, false},
		{pgx.ErrTxCommitRollback, false},
		{pgx.ErrTxClosed, false},
		{&pgconn.PgError{Code: "23505"}, false},
		{&pgconn.PgError{Code: "40001"}, false},
	} {
		tx := transaction{lifetime: context.Background(), tx: failedCommitTx{err: tc.cause}}
		err := tx.Commit()
		require.ErrorIs(t, err, tc.cause)
		if tc.unknown {
			require.ErrorIs(t, err, backends.ErrCommitResultUnknown)
		} else {
			require.NotErrorIs(t, err, backends.ErrCommitResultUnknown)
		}
	}
}
