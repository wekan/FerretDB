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

package bson

import (
	"testing"

	"github.com/FerretDB/wire/wirebson"
	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/types"
)

func TestMinMaxKeyWireRoundTrip(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name  string
		tag   byte
		value any
	}{
		{"MinKey", 0xff, types.MinKeyType{}},
		{"MaxKey", 0x7f, types.MaxKeyType{}},
	} {
		t.Run(test.name, func(t *testing.T) {
			raw := wirebson.RawDocument{8, 0, 0, 0, test.tag, 'v', 0, 0}
			doc, err := ToDocument(raw)
			require.NoError(t, err)
			value, err := doc.Get("v")
			require.NoError(t, err)
			require.Equal(t, test.value, value)

			wire, err := FromDocument(doc)
			require.NoError(t, err)
			encoded, err := wire.Encode()
			require.NoError(t, err)
			require.Equal(t, raw, encoded)
		})
	}
}

func TestStringBackedWireTypes(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name  string
		tag   byte
		value any
	}{
		{"Symbol", 0x0e, wirebson.Symbol("x")},
		{"JavaScript", 0x0d, wirebson.JavaScript("x")},
	} {
		t.Run(test.name, func(t *testing.T) {
			raw := wirebson.RawDocument{14, 0, 0, 0, test.tag, 'v', 0, 2, 0, 0, 0, 'x', 0, 0}
			doc, err := raw.Decode()
			require.NoError(t, err)
			require.Equal(t, test.value, doc.Get("v"))
			encoded, err := doc.Encode()
			require.NoError(t, err)
			require.Equal(t, raw, encoded)
		})
	}
}

func TestCodeWithScopeWireRoundTrip(t *testing.T) {
	t.Parallel()
	raw := wirebson.RawDocument{23, 0, 0, 0, 0x0f, 'v', 0,
		15, 0, 0, 0, 2, 0, 0, 0, 'x', 0, 5, 0, 0, 0, 0, 0}
	doc, err := raw.Decode()
	require.NoError(t, err)
	require.Equal(t, wirebson.CodeWithScope{
		Code: "x", Scope: wirebson.RawDocument{5, 0, 0, 0, 0},
	}, doc.Get("v"))
	encoded, err := doc.Encode()
	require.NoError(t, err)
	require.Equal(t, raw, encoded)

	native, err := ToDocument(raw)
	require.NoError(t, err)
	require.EqualValues(t, len(raw), DocumentSize(native))

	for _, size := range []byte{13, 14, 16, 255} {
		malformed := append(wirebson.RawDocument(nil), raw...)
		malformed[7] = size
		_, err := malformed.Decode()
		require.Error(t, err, "scope field length %d", size)
	}
}

func TestDBPointerWireRoundTrip(t *testing.T) {
	t.Parallel()
	raw := wirebson.RawDocument{26, 0, 0, 0, 0x0c, 'v', 0,
		2, 0, 0, 0, 'x', 0, 1, 2, 3, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}
	doc, err := raw.Decode()
	require.NoError(t, err)
	require.Equal(t, wirebson.DBPointer{Namespace: "x", ID: wirebson.ObjectID{1, 2, 3}}, doc.Get("v"))
	encoded, err := doc.Encode()
	require.NoError(t, err)
	require.Equal(t, raw, encoded)

	truncated := append(wirebson.RawDocument(nil), raw[:20]...)
	truncated[0], truncated[len(truncated)-1] = byte(len(truncated)), 0
	_, err = truncated.Decode()
	require.Error(t, err)
}
