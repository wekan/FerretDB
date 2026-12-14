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

package proxy

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/FerretDB/wire"
	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func TestDocumentDB5(t *testing.T) {
	t.Parallel()
	doc := func(pairs ...any) *types.Document { return must.NotFail(types.NewDocument(pairs...)) }
	arr := func(values ...any) *types.Array { return must.NotFail(types.NewArray(values...)) }
	query := arr(float64(1), float64(0))
	spec := doc("index", "cosine_index", "path", "embedding", "queryVector", query, "limit", int32(2), "numCandidates", int32(40))
	project := doc("$project", doc("embedding", int32(0)))
	command := func(stages ...any) *wire.OpMsg {
		request := doc("aggregate", "items", "pipeline", arr(stages...), "cursor", doc(), "$db", "test")
		return must.NotFail(wire.NewOpMsg(must.NotFail(bson.FromDocument(request))))
	}
	request := command(doc("$vectorSearch", spec), project)
	reply, err := documentDB5(request)
	require.NoError(t, err)
	decoded := must.NotFail(bson.ToDocument(must.NotFail(reply.Section0())))
	pipeline := must.NotFail(decoded.Get("pipeline")).(*types.Array)
	first := must.NotFail(pipeline.Get(0)).(*types.Document)
	search := must.NotFail(first.Get("$search")).(*types.Document)
	options := must.NotFail(search.Get("vectorSearch")).(*types.Document)
	require.Equal(t, "embedding", must.NotFail(options.Get("path")))
	require.Equal(t, "cosine", must.NotFail(options.Get("similarity")))
	require.Equal(t, int32(2), must.NotFail(options.Get("k")))
	require.Equal(t, int32(40), must.NotFail(options.Get("efSearch")))
	require.Equal(t, query, must.NotFail(options.Get("vector")))
	require.Equal(t, project, must.NotFail(pipeline.Get(1)))
	require.Equal(t, "test", must.NotFail(decoded.Get("$db")))

	ordinary := command(project)
	forwarded, err := documentDB5(ordinary)
	require.NoError(t, err)
	require.Same(t, ordinary, forwarded)

	_, err = documentDB5(command(project, doc("$vectorSearch", spec)))
	require.ErrorContains(t, err, "standalone first stage")

	filtered := spec.DeepCopy()
	filtered.Set("filter", doc("visibility", "private"))
	_, err = documentDB5(command(doc("$vectorSearch", filtered)))
	require.ErrorContains(t, err, "cannot translate")
}

func TestDocumentDBProxyUsesCAWithoutClientCertificate(t *testing.T) {
	t.Parallel()
	// Reuse the standard test certificate for a mock upstream that speaks the wire protocol.
	seed := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer seed.Close()
	upstream, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: seed.TLS.Certificates})
	require.NoError(t, err)
	defer upstream.Close()

	ca := filepath.Join(t.TempDir(), "ca.pem")
	trusted := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: seed.Certificate().Raw})
	require.NoError(t, os.WriteFile(ca, trusted, 0600))

	type upstreamRequest struct {
		body wire.MsgBody
		err  error
	}
	received := make(chan upstreamRequest, 1)
	go func() {
		conn, err := upstream.Accept()
		if err != nil {
			received <- upstreamRequest{err: err}
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		header, body, err := wire.ReadMessage(bufio.NewReader(conn))
		if err != nil {
			received <- upstreamRequest{err: err}
			return
		}

		reply := wire.MustOpMsg("ok", float64(1))
		writer := bufio.NewWriter(conn)
		err = wire.WriteMessage(writer, &wire.MsgHeader{
			MessageLength: int32(wire.MsgHeaderLen + reply.Size()),
			RequestID:     1, ResponseTo: header.RequestID, OpCode: wire.OpCodeMsg,
		}, reply)
		if err == nil {
			err = writer.Flush()
		}
		received <- upstreamRequest{body: body, err: err}
	}()

	router, err := New(context.Background(), upstream.Addr().String(), "", "", ca, true)
	require.NoError(t, err)
	defer router.Close()

	d := func(pairs ...any) *types.Document { return must.NotFail(types.NewDocument(pairs...)) }
	vector := must.NotFail(types.NewArray(float64(1), float64(0)))
	stage := d("$vectorSearch", d("index", "cosine_index", "path", "embedding",
		"queryVector", vector, "limit", int32(2), "numCandidates", int32(40)))
	pipeline := must.NotFail(types.NewArray(stage))
	request := d("aggregate", "items", "pipeline", pipeline, "cursor", d(), "$db", "test")
	msg := must.NotFail(wire.NewOpMsg(must.NotFail(bson.FromDocument(request))))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	header, response, err := router.Route(ctx, &wire.MsgHeader{
		MessageLength: int32(wire.MsgHeaderLen + msg.Size()), RequestID: 7, OpCode: wire.OpCodeMsg,
	}, msg)

	require.NoError(t, err)
	require.Equal(t, int32(7), header.ResponseTo)
	require.Equal(t, float64(1), must.NotFail(response.(*wire.OpMsg).Section0()).Get("ok"))
	forwarded := <-received
	require.NoError(t, forwarded.err)
	decoded := must.NotFail(bson.ToDocument(must.NotFail(forwarded.body.(*wire.OpMsg).Section0())))
	first := must.NotFail(must.NotFail(decoded.Get("pipeline")).(*types.Array).Get(0)).(*types.Document)
	require.Equal(t, "$search", first.Command())
}
