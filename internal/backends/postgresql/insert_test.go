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
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/types"
)

func TestCanceledInsertEncoding(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	query, args, err := prepareInsertStatement(ctx, "test", "items", false, []*types.Document{types.MakeDocument(0)})
	require.ErrorIs(t, err, context.Canceled)
	require.Empty(t, query)
	require.Empty(t, args)
}
