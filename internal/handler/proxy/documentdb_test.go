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
	"encoding/binary"
	"encoding/pem"
	"math"
	"net"

	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/FerretDB/wire"
	"github.com/FerretDB/wire/wirebson"
	"github.com/stretchr/testify/require"
	mongobson "go.mongodb.org/mongo-driver/v2/bson"

	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
	"github.com/FerretDB/FerretDB/internal/vector"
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
	reply, err := rewriteDocumentDBVector(request, DocumentDB5)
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
	forwarded, err := rewriteDocumentDBVector(ordinary, DocumentDB5)
	require.NoError(t, err)
	require.Same(t, ordinary, forwarded)

	_, err = rewriteDocumentDBVector(command(project, doc("$vectorSearch", spec)), DocumentDB5)
	require.ErrorContains(t, err, "standalone first stage")

	filtered := spec.DeepCopy()
	filtered.Set("filter", doc("visibility", "private"))
	_, err = rewriteDocumentDBVector(command(doc("$vectorSearch", filtered)), DocumentDB5)
	require.ErrorContains(t, err, "cannot translate")
}

func TestDocumentDB5VectorEncoding(t *testing.T) {
	t.Parallel()
	dimensions := func(n int) *types.Array {
		a := types.MakeArray(n)
		for range n {
			a.Append(float64(1))
		}
		return a
	}
	for _, tc := range []struct {
		name  string
		input any
		want  *types.Array
	}{
		{"float32 binary", types.Binary{Subtype: types.BinaryVector, B: []byte{vector.Float32, 0, 0, 0, 128, 63}}, dimensions(1)},
		{"int8 binary", types.Binary{Subtype: types.BinaryVector, B: []byte{vector.Int8, 0, 255, 2}},
			must.NotFail(types.NewArray(float64(-1), float64(2)))},
		{"indexed dimension limit", dimensions(2000), dimensions(2000)},
		{"too many dimensions", dimensions(2001), nil},
		{"empty vector", types.MakeArray(0), nil},
		{"invalid padding", types.Binary{Subtype: types.BinaryVector, B: []byte{vector.Int8, 1, 1}}, nil},
		{"non-numeric", must.NotFail(types.NewArray("1")), nil},
		{"not finite", must.NotFail(types.NewArray(math.Inf(1))), nil},
		{"zero cosine vector", must.NotFail(types.NewArray(int32(0))), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := must.NotFail(types.NewDocument(
				"index", "cosine_index", "path", "embedding",
				"queryVector", tc.input, "limit", int32(1), "numCandidates", int32(40),
			))
			translated, err := documentDB5Stage(spec)
			if tc.want == nil {
				require.ErrorContains(t, err, "queryVector")
				return
			}
			require.NoError(t, err)
			search := must.NotFail(translated.Get("$search")).(*types.Document)
			opts := must.NotFail(search.Get("vectorSearch")).(*types.Document)
			require.Equal(t, tc.want, must.NotFail(opts.Get("vector")))
		})
	}
}

func TestDocumentDB5PreservesOtherBSON(t *testing.T) {
	t.Parallel()
	literal := mongobson.D{{Key: "$project", Value: mongobson.D{
		{Key: "literal", Value: mongobson.D{{Key: "$literal", Value: mongobson.MinKey{}}}},
	}}}
	search := mongobson.D{{Key: "$vectorSearch", Value: mongobson.D{
		{Key: "index", Value: "cosine_index"}, {Key: "path", Value: "embedding"},
		{Key: "queryVector", Value: mongobson.Binary{Subtype: byte(types.BinaryVector), Data: []byte{vector.Int8, 0, 1, 0}}},
		{Key: "limit", Value: int32(2)}, {Key: "numCandidates", Value: int32(40)},
	}}}
	for _, pipeline := range []mongobson.A{{literal}, {search, literal}} {
		raw, err := mongobson.Marshal(mongobson.D{
			{Key: "aggregate", Value: "items"},
			{Key: "pipeline", Value: pipeline},
			{Key: "cursor", Value: mongobson.D{}},
			{Key: "comment", Value: mongobson.JavaScript("return 1")},
			{Key: "$db", Value: "test"},
		})
		require.NoError(t, err)
		// Parse the raw wire body as a server would, including opaque BSON in
		// both the command and its nested pipeline.
		// Four flag bytes followed by a section of kind 0.
		body := append(make([]byte, 5), raw...)
		binary.LittleEndian.PutUint32(body, uint32(wire.OpMsgExhaustAllowed))
		var msg wire.OpMsg
		require.NoError(t, msg.UnmarshalBinaryNocopy(body))
		require.Equal(t, wire.OpMsgFlags(wire.OpMsgExhaustAllowed), msg.Flags)
		forwarded, err := rewriteDocumentDBVector(&msg, DocumentDB5)
		require.NoError(t, err)
		if len(pipeline) == 1 {
			require.Same(t, &msg, forwarded)
			continue
		}
		outBody, err := forwarded.MarshalBinary()
		require.NoError(t, err)
		var received wire.OpMsg
		require.NoError(t, received.UnmarshalBinaryNocopy(outBody))
		out := mongobson.Raw(received.Section0Raw())
		in := mongobson.Raw(raw)
		require.Equal(t, msg.Flags, forwarded.Flags)
		require.Equal(t, in.Lookup("comment"), out.Lookup("comment"))
		require.Equal(t, in.Lookup("pipeline", "1"), out.Lookup("pipeline", "1"))
		require.Equal(t, "embedding", out.Lookup("pipeline", "0", "$search", "vectorSearch", "path").StringValue())
		components, err := out.Lookup("pipeline", "0", "$search", "vectorSearch", "vector").Array().Values()
		require.NoError(t, err)
		require.Len(t, components, 2)
		require.Equal(t, float64(1), components[0].Double())
		require.Equal(t, float64(0), components[1].Double())
	}
}

func TestDocumentDB8QueryVector(t *testing.T) {
	t.Parallel()
	optionKeys := mongobson.D{
		{Key: "index", Value: "native_index"}, {Key: "exact", Value: true},
		{Key: "path", Value: "embedding"}, {Key: "limit", Value: int32(7)},
	}
	tail := mongobson.D{{Key: "$project", Value: mongobson.D{{Key: "name", Value: int32(1)}}}}
	command := func(query any) *wire.OpMsg {
		t.Helper()
		spec := append(append(mongobson.D(nil), optionKeys...), mongobson.E{Key: "queryVector", Value: query})
		raw, err := mongobson.Marshal(mongobson.D{
			{Key: "aggregate", Value: "items"},
			{Key: "pipeline", Value: mongobson.A{mongobson.D{{Key: "$vectorSearch", Value: spec}}, tail}},
			{Key: "cursor", Value: mongobson.D{}},
			{Key: "$db", Value: "test"},
		})
		require.NoError(t, err)
		msg, err := wire.NewOpMsg(wirebson.RawDocument(raw))
		require.NoError(t, err)
		return msg
	}

	ordinary := command(mongobson.A{0.0, -2.0})
	passthrough, err := rewriteDocumentDBVector(ordinary, DocumentDB8)
	require.NoError(t, err)
	require.Same(t, ordinary, passthrough)

	binary := command(mongobson.Binary{Subtype: byte(types.BinaryVector), Data: []byte{vector.Int8, 0, 0, 254}})
	translated, err := rewriteDocumentDBVector(binary, DocumentDB8)
	require.NoError(t, err)
	require.Equal(t, ordinary.Section0Raw(), translated.Section0Raw())

	explain := func(aggregate *wire.OpMsg) *wire.OpMsg {
		t.Helper()
		raw, err := mongobson.Marshal(mongobson.D{
			{Key: "explain", Value: mongobson.Raw(aggregate.Section0Raw())},
			{Key: "verbosity", Value: "executionStats"},
			{Key: "comment", Value: mongobson.Binary{Subtype: 0x80, Data: []byte{1, 0, 2}}},
			{Key: "$db", Value: "test"},
		})
		require.NoError(t, err)
		return must.NotFail(wire.NewOpMsg(wirebson.RawDocument(raw)))
	}
	wrapped := explain(binary)
	translated, err = rewriteDocumentDBVector(wrapped, DocumentDB8)
	require.NoError(t, err)
	require.Equal(t, explain(ordinary).Section0Raw(), translated.Section0Raw())
	unchanged := explain(ordinary)
	passthrough, err = rewriteDocumentDBVector(unchanged, DocumentDB8)
	require.NoError(t, err)
	require.Same(t, unchanged, passthrough)

	invalid := command(mongobson.Binary{Subtype: byte(types.BinaryVector), Data: []byte{vector.Int8, 1, 0}})
	_, err = rewriteDocumentDBVector(invalid, DocumentDB8)
	require.ErrorContains(t, err, "queryVector")
}

func TestDocumentDBProxyUsesCAWithoutClientCertificate(t *testing.T) {
	t.Parallel()
	t.Run("classic", func(t *testing.T) {
		t.Parallel()
		testDocumentDBProxyTLS(t, DocumentDB5, "$search", false)
	})
	t.Run("native", func(t *testing.T) {
		t.Parallel()
		testDocumentDBProxyTLS(t, DocumentDB8, "$vectorSearch", false)
	})
	t.Run("classicExplain", func(t *testing.T) {
		t.Parallel()
		testDocumentDBProxyTLS(t, DocumentDB5, "$search", true)
	})
	t.Run("nativeExplain", func(t *testing.T) {
		t.Parallel()
		testDocumentDBProxyTLS(t, DocumentDB8, "$vectorSearch", true)
	})
}

func testDocumentDBProxyTLS(t *testing.T, version DocumentDBVersion, stageName string, explain bool) {
	t.Helper()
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

	router, err := New(context.Background(), upstream.Addr().String(), "", "", ca, version)
	require.NoError(t, err)
	defer router.Close()

	d := func(pairs ...any) *types.Document { return must.NotFail(types.NewDocument(pairs...)) }
	query := types.Binary{Subtype: types.BinaryVector, B: []byte{vector.Int8, 0, 1, 0}}
	stage := d("$vectorSearch", d("index", "cosine_index", "path", "embedding",
		"queryVector", query, "limit", int32(2), "numCandidates", int32(40)))
	pipeline := must.NotFail(types.NewArray(stage))
	request := d("aggregate", "items", "pipeline", pipeline, "cursor", d(), "$db", "test")
	if explain {
		request = d("explain", request, "verbosity", "queryPlanner", "$db", "test")
	}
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
	if explain {
		require.Equal(t, "queryPlanner", must.NotFail(decoded.Get("verbosity")))
		decoded = must.NotFail(decoded.Get("explain")).(*types.Document)
	}
	first := must.NotFail(must.NotFail(decoded.Get("pipeline")).(*types.Array).Get(0)).(*types.Document)
	require.Equal(t, stageName, first.Command())
	if version == DocumentDB8 {
		options := must.NotFail(first.Get(stageName)).(*types.Document)
		require.Equal(t, must.NotFail(types.NewArray(float64(1), float64(0))), must.NotFail(options.Get("queryVector")))
	}
}

func TestDocumentDBClassicSearchBinaryVector(t *testing.T) {
	t.Parallel()
	d := func(pairs ...any) *types.Document { return must.NotFail(types.NewDocument(pairs...)) }
	build := func(stage *types.Document, first bool) *wire.OpMsg {
		stages := []any{stage, d("$project", d("name", int32(1)))}
		if !first {
			stages[0], stages[1] = stages[1], stages[0]
		}
		aggregate := d("aggregate", "items", "pipeline", must.NotFail(types.NewArray(stages...)), "cursor", d())
		return must.NotFail(wire.NewOpMsg(must.NotFail(bson.FromDocument(d(
			"explain", aggregate, "verbosity", "queryPlanner", "$db", "test",
		)))))
	}
	stage := func(query any) *types.Document {
		return d("$search", d("vectorSearch", d(
			"path", "embedding", "similarity", "euclidean", "probes", int32(3),
			"k", int32(7), "vector", query,
		)))
	}
	binary := types.Binary{Subtype: types.BinaryVector, B: []byte{vector.Int8, 0, 0, 254}}
	numeric := build(stage(must.NotFail(types.NewArray(0.0, -2.0))), true)
	textSearch := build(d("$search", d("text", d("query", "example", "path", "name"))), true)
	for _, version := range []DocumentDBVersion{DocumentDB5, DocumentDB8} {
		got, err := rewriteDocumentDBVector(build(stage(binary), true), version)
		require.NoError(t, err)
		require.Equal(t, numeric.Section0Raw(), got.Section0Raw())
		for _, original := range []*wire.OpMsg{numeric, textSearch} {
			passthrough, err := rewriteDocumentDBVector(original, version)
			require.NoError(t, err)
			require.Same(t, original, passthrough)
		}
		_, err = rewriteDocumentDBVector(build(stage(binary), false), version)
		require.ErrorContains(t, err, "$search.vectorSearch must be a standalone first stage")
		bad := types.Binary{Subtype: types.BinaryVector, B: []byte{vector.Int8, 1, 0}}
		_, err = rewriteDocumentDBVector(build(stage(bad), true), version)
		require.ErrorContains(t, err, "vector must be a BSON vector")
	}
}

func TestDocumentDBCreateVectorIndex(t *testing.T) {
	t.Parallel()
	d := func(pairs ...any) *types.Document { return must.NotFail(types.NewDocument(pairs...)) }
	field := d("type", "vector", "path", "items.embedding", "numDimensions", int32(3), "similarity", "cosine")
	spec := d("type", "vectorSearch", "name", "embedding", "definition", d("fields", must.NotFail(types.NewArray(field))))
	request := d("createSearchIndexes", "items", "indexes", must.NotFail(types.NewArray(spec)), "comment", "keep", "$db", "test")
	msg := must.NotFail(wire.NewOpMsg(must.NotFail(bson.FromDocument(request))))

	for _, version := range []DocumentDBVersion{DocumentDB5, DocumentDB8} {
		client, server := net.Pipe()
		t.Cleanup(func() {
			client.Close()
			server.Close()
		})
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		require.NoError(t, server.SetDeadline(time.Now().Add(5*time.Second)))
		router := Router{documentDBVersion: version, conn: client, bufr: bufio.NewReader(client), bufw: bufio.NewWriter(client)}
		type upstreamResult struct {
			body wire.MsgBody
			err  error
		}
		upstream := make(chan upstreamResult, 1)
		go func() {
			header, body, err := wire.ReadMessage(bufio.NewReader(server))
			if err == nil {
				reply := wire.MustOpMsg("ok", float64(1), "numIndexesAfter", int32(2))
				w := bufio.NewWriter(server)
				err = wire.WriteMessage(w, &wire.MsgHeader{
					MessageLength: int32(wire.MsgHeaderLen + reply.Size()),
					OpCode:        wire.OpCodeMsg, ResponseTo: header.RequestID,
				}, reply)
				if err == nil {
					err = w.Flush()
				}
			}
			upstream <- upstreamResult{body: body, err: err}
		}()
		header, response, err := router.Route(ctx, &wire.MsgHeader{
			MessageLength: int32(wire.MsgHeaderLen + msg.Size()), OpCode: wire.OpCodeMsg, RequestID: 8,
		}, msg)
		require.NoError(t, err)
		got := <-upstream
		require.NoError(t, got.err)
		forwarded := must.NotFail(bson.ToDocument(must.NotFail(got.body.(*wire.OpMsg).Section0())))
		require.Equal(t, "createIndexes", forwarded.Command())
		require.Equal(t, "items", must.NotFail(forwarded.Get("createIndexes")))
		require.Equal(t, "keep", must.NotFail(forwarded.Get("comment")))
		index := must.NotFail(must.NotFail(forwarded.Get("indexes")).(*types.Array).Get(0))
		require.Equal(t, d("name", "embedding", "key", d("items.embedding", "vector"),
			"vectorOptions", d("type", "hnsw", "dimensions", int32(3), "similarity", "cosine")), index)
		require.Equal(t, int32(8), header.ResponseTo)
		require.Equal(t, int32(wire.MsgHeaderLen+response.Size()), header.MessageLength)
		reply := must.NotFail(bson.ToDocument(must.NotFail(response.(*wire.OpMsg).Section0())))
		created := must.NotFail(must.NotFail(reply.Get("indexesCreated")).(*types.Array).Get(0))
		require.Equal(t, d("name", "embedding"), created)
		require.EqualValues(t, 2, must.NotFail(reply.Get("numIndexesAfter")))
	}

	// Invalid options are rejected before the command can reach the upstream.
	for _, tc := range []struct {
		key, message string
		value        any
	}{
		{"quantization", "quantization", "scalar"},
		{"indexingMethod", "HNSW", "flat"},
		{"numDimensions", "2000", int32(2001)},
		{"similarity", "cosine", "euclidean"},
	} {
		testField := field.DeepCopy()
		testField.Set(tc.key, tc.value)
		testSpec := spec.DeepCopy()
		testSpec.Set("definition", d("fields", must.NotFail(types.NewArray(testField))))
		_, _, err := documentDBVectorIndex(testSpec, DocumentDB5)
		require.ErrorContains(t, err, tc.message)
	}
	failed := wire.MustOpMsg("ok", float64(0), "code", int32(85), "errmsg", "conflict")
	header := &wire.MsgHeader{OpCode: wire.OpCodeMsg}
	gotHeader, gotReply, err := documentDBSearchIndexReply(header, failed, []string{"embedding"})
	require.NoError(t, err)
	require.Same(t, header, gotHeader)
	require.Same(t, failed, gotReply)
}

func TestDocumentDBListVectorIndexes(t *testing.T) {
	t.Parallel()
	d := func(pairs ...any) *types.Document { return must.NotFail(types.NewDocument(pairs...)) }
	array := func(values ...any) *types.Array { return must.NotFail(types.NewArray(values...)) }
	op := func(pairs ...any) *wire.OpMsg {
		return must.NotFail(wire.NewOpMsg(must.NotFail(bson.FromDocument(d(pairs...)))))
	}
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, server.SetDeadline(time.Now().Add(5*time.Second)))
	router := Router{documentDBVersion: DocumentDB8, conn: client, bufr: bufio.NewReader(client), bufw: bufio.NewWriter(client)}
	results := make(chan wire.MsgBody, 2)
	upstreamErr := make(chan error, 1)
	go func() {
		reader, writer := bufio.NewReader(server), bufio.NewWriter(server)
		const ns = "test.$cmd.listIndexes.items"
		batches := []*wire.OpMsg{
			op("ok", float64(1), "cursor", d("id", int64(11), "ns", ns, "firstBatch",
				array(d("name", "_id_", "key", d("_id", int32(1)))))),
			op("ok", float64(1), "cursor", d("id", int64(0), "ns", ns, "nextBatch", array(
				d("name", "wanted", "key", d("embedding", "vector"), "vectorOptions", d("type", "hnsw", "dimensions", int32(3), "similarity", "cosine")),
				d("name", "other", "key", d("otherField", "vector"), "vectorOptions", d("type", "ivfflat", "dimensions", int32(3), "similarity", "euclidean")),
			))),
		}
		for _, reply := range batches {
			header, body, err := wire.ReadMessage(reader)
			if err != nil {
				upstreamErr <- err
				return
			}
			results <- body
			err = wire.WriteMessage(writer, &wire.MsgHeader{
				MessageLength: int32(wire.MsgHeaderLen + reply.Size()), OpCode: wire.OpCodeMsg, ResponseTo: header.RequestID,
			}, reply)
			if err == nil {
				err = writer.Flush()
			}
			if err != nil {
				upstreamErr <- err
				return
			}
		}
		upstreamErr <- nil
	}()

	msg := must.NotFail(wire.NewOpMsg(must.NotFail(bson.FromDocument(d(
		"aggregate", "items", "pipeline", array(
			d("$listSearchIndexes", d()),
			d("$match", d("$expr", d("$eq", array("$type", "$$kind")))),
			d("$sort", d("name", int32(1))),
			d("$skip", int32(1)),
			d("$limit", int32(1)),
			d("$project", d("name", int32(1), "latestDefinition", int32(1))),
		), "let", d("kind", "vectorSearch"),
		"cursor", d(), "lsid", d("id", "example"), "$db", "test",
	)))))
	_, response, err := router.Route(ctx, &wire.MsgHeader{
		MessageLength: int32(wire.MsgHeaderLen + msg.Size()), OpCode: wire.OpCodeMsg, RequestID: 8,
	}, msg)
	require.NoError(t, err)
	require.NoError(t, <-upstreamErr)
	forwarded := must.NotFail(bson.ToDocument(must.NotFail((<-results).(*wire.OpMsg).Section0())))
	require.Equal(t, "listIndexes", forwarded.Command())
	require.Equal(t, "items", must.NotFail(forwarded.Get("listIndexes")))
	next := must.NotFail(bson.ToDocument(must.NotFail((<-results).(*wire.OpMsg).Section0())))
	require.EqualValues(t, 11, must.NotFail(next.Get("getMore")))
	require.Equal(t, "$cmd.listIndexes.items", must.NotFail(next.Get("collection")))
	require.Equal(t, must.NotFail(forwarded.Get("lsid")), must.NotFail(next.Get("lsid")))

	reply := must.NotFail(bson.ToDocument(must.NotFail(response.(*wire.OpMsg).Section0())))
	require.Equal(t, d("id", int64(0), "ns", "test.items", "firstBatch", array(d(
		"name", "wanted",
		"latestDefinition", d("fields", array(d("type", "vector", "path", "embedding",
			"numDimensions", int32(3), "similarity", "cosine", "indexingMethod", "hnsw"))),
	))), must.NotFail(reply.Get("cursor")))
}

func TestDocumentDBListVectorIndexesRejectsUnsupportedTail(t *testing.T) {
	t.Parallel()
	d := func(pairs ...any) *types.Document { return must.NotFail(types.NewDocument(pairs...)) }
	pipeline := must.NotFail(types.NewArray(d("$listSearchIndexes", d()), d("$lookup", d(
		"from", "other", "localField", "name", "foreignField", "name", "as", "joined",
	))))
	aggregate := d("aggregate", "items", "pipeline", pipeline, "cursor", d(), "$db", "test")
	msg := must.NotFail(wire.NewOpMsg(must.NotFail(bson.FromDocument(aggregate))))
	_, _, err := rewriteDocumentDBIndexListing(context.Background(), msg)
	require.ErrorContains(t, err, "$lookup")
}
