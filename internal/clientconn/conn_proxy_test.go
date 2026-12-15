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

package clientconn

import (
	"context"
	"log/slog"
	"testing"

	"github.com/FerretDB/wire"
	"github.com/stretchr/testify/require"
	mongobson "go.mongodb.org/mongo-driver/v2/bson"
)

func TestLogProxyResponseWithOpaqueBSON(t *testing.T) {
	t.Parallel()
	c := conn{l: slog.New(slog.DiscardHandler)}
	header := &wire.MsgHeader{OpCode: wire.OpCodeMsg}
	for _, tc := range []struct {
		status any
		level  slog.Level
	}{
		{float64(1), slog.LevelDebug},
		{int32(1), slog.LevelDebug},
		{int64(1), slog.LevelDebug},
		{0.5, slog.LevelWarn},
	} {
		raw, err := mongobson.Marshal(mongobson.D{
			{Key: "value", Value: mongobson.MinKey{}},
			{Key: "ok", Value: tc.status},
		})
		require.NoError(t, err)
		var body wire.OpMsg
		require.NoError(t, body.UnmarshalBinaryNocopy(append(make([]byte, 5), raw...)))
		require.Equal(t, tc.level, c.logResponse(context.Background(), "Proxy response", header, &body, false))
	}
}
