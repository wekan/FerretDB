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

package handler

import (
	"fmt"
	"testing"

	"github.com/FerretDB/wire/wirebson"
	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
)

func TestTransactionCommitOutcome(t *testing.T) {
	t.Parallel()
	err := transactionError(fmt.Errorf("private backend details: %w", backends.ErrCommitResultUnknown))
	var ce *handlererrors.CommandError
	require.ErrorAs(t, err, &ce)
	doc := ce.Document()
	require.Equal(t, int32(6), doc.Get("code"))
	require.Equal(t, "HostUnreachable", doc.Get("codeName"))
	require.NotContains(t, doc.Get("errmsg"), "private")
	labels := doc.Get("errorLabels").(*wirebson.Array)
	require.Equal(t, 1, labels.Len())
	require.Equal(t, "RetryableWriteError", labels.Get(0))
	err = transactionError(fmt.Errorf("private backend details: %w", backends.ErrTransactionConflict))
	require.ErrorAs(t, err, &ce)
	doc = ce.Document()
	require.Equal(t, int32(112), doc.Get("code"))
	require.Equal(t, "WriteConflict", doc.Get("codeName"))
	require.NotContains(t, doc.Get("errmsg"), "private")
	labels = doc.Get("errorLabels").(*wirebson.Array)
	require.Equal(t, 1, labels.Len())
	require.Equal(t, "TransientTransactionError", labels.Get(0))

	err = transactionError(fmt.Errorf("private backend details: %w", backends.ErrCommitRejected))
	require.ErrorAs(t, err, &ce)
	doc = ce.Document()
	require.Equal(t, int32(96), doc.Get("code"))
	require.Equal(t, "OperationFailed", doc.Get("codeName"))
	require.NotContains(t, doc.Get("errmsg"), "private")
	require.Nil(t, doc.Get("errorLabels"))

	err = transactionError(fmt.Errorf("private backend details: %w", backends.ErrOutOfDiskSpace))
	require.ErrorAs(t, err, &ce)
	doc = ce.Document()
	require.Equal(t, int32(14031), doc.Get("code"))
	require.Equal(t, "OutOfDiskSpace", doc.Get("codeName"))
	require.NotContains(t, doc.Get("errmsg"), "private")
	require.Nil(t, doc.Get("errorLabels"))
}
