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

package hana

import (
	"database/sql"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/util/fsql"
	"github.com/FerretDB/FerretDB/internal/util/testutil"
)

func TestHANATextIndexDefinition(t *testing.T) {
	t.Parallel()
	original := textIndexDefinition{
		Name: "search", Hidden: true,
		Key: []backends.IndexKeyPair{{Field: "tenant"}, {Field: "nested.body", Text: true}},
		Options: &backends.TextIndexOptions{
			Weights: map[string]int32{"nested.body": 4}, DefaultLanguage: "none",
			LanguageOverride: "locale", TextIndexVersion: 2,
		},
	}
	raw, err := json.Marshal(original)
	require.NoError(t, err)
	var decoded textIndexDefinition
	require.NoError(t, json.Unmarshal(raw, &decoded))
	require.Equal(t, original.indexInfo(), decoded.indexInfo())
}

func TestHANATextIndexVisibility(t *testing.T) {
	t.Parallel()
	def := textIndexDefinition{Name: "search", Key: []backends.IndexKeyPair{{Field: "org"}, {Field: "body", Text: true}}, Options: &backends.TextIndexOptions{DefaultLanguage: "none", Weights: map[string]int32{"body": 3}}}
	raw, err := json.Marshal(def)
	require.NoError(t, err)
	hidden := true
	change := backends.IndexModification{IndexExpiration: backends.IndexExpiration{Name: def.Name}, Hidden: &hidden}
	updated, old, err := editTextVisibility(raw, change)
	require.NoError(t, err)
	require.False(t, *old.Hidden)
	var decoded textIndexDefinition
	require.NoError(t, json.Unmarshal(updated, &decoded))
	def.Hidden = true
	require.Equal(t, def, decoded)
	same, old, err := editTextVisibility(updated, change)
	require.NoError(t, err)
	require.Nil(t, same)
	require.Nil(t, old.Hidden)
	hidden = false
	change.Name = ""
	change.Key = def.Key
	restored, old, err := editTextVisibility(updated, change)
	require.NoError(t, err)
	require.True(t, *old.Hidden)
	require.Equal(t, raw, restored)
	change.Key = def.Key[1:]
	_, _, err = editTextVisibility(updated, change)
	require.Error(t, err)
	change.IndexExpiration = backends.IndexExpiration{Name: "physical"}
	_, _, err = editTextVisibility(updated, change)
	require.ErrorIs(t, err, backends.ErrIndexVisibilityUnsupported)
	_, _, err = editTextVisibility([]byte("{"), change)
	require.Error(t, err)
	c := new(collection)
	change.SetExpiration = true
	_, err = c.ModifyIndex(t.Context(), change)
	require.ErrorIs(t, err, backends.ErrIndexExpirationUnsupported)
	change.SetExpiration = false
	change.Images = &hidden
	_, err = c.ModifyIndex(t.Context(), change)
	require.ErrorIs(t, err, backends.ErrChangeJournalUnsupported)
	change.Images = nil
	change.Validation.Level = "strict"
	_, err = c.ModifyIndex(t.Context(), change)
	require.ErrorIs(t, err, backends.ErrValidationUnsupported)
}

func TestHANAHashVisibility(t *testing.T) {
	key := []backends.IndexKeyPair{{Field: "sku"}}
	idx := hashIndex{info: backends.IndexInfo{Name: "sku_1", Key: key, Hidden: true}, oid: 123}
	change := backends.IndexModification{IndexExpiration: backends.IndexExpiration{Name: "sku_1"}}
	indexes := []hashIndex{idx}
	got, err := selectHashIndex(indexes, change)
	require.NoError(t, err)
	require.Equal(t, idx, got)
	change.IndexExpiration = backends.IndexExpiration{Key: key}
	got, err = selectHashIndex(indexes, change)
	require.NoError(t, err)
	require.True(t, got.info.Hidden)
	_, err = selectHashIndex(append(indexes, idx), change)
	require.ErrorContains(t, err, "ambiguous")
	_, err = selectHashIndex(nil, change)
	require.ErrorContains(t, err, "cannot find")
	change.Name = backends.DefaultIndexName
	_, err = selectHashIndex([]hashIndex{{info: backends.IndexInfo{Name: change.Name}}}, change)
	require.ErrorContains(t, err, "cannot hide")
}

// Exercise the catalog queries independently of DocStore DDL and locking.
func TestHANAHashVisibilityCatalog(t *testing.T) {
	ctx := t.Context()
	raw, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	raw.SetMaxOpenConns(1)
	db := fsql.WrapDB(raw, "sqlite", testutil.Logger(t))
	defer db.Close()
	exec := func(q string) {
		_, err := db.ExecContext(ctx, q)
		require.NoError(t, err)
	}
	exec(`CREATE TABLE "` + hiddenHashCatalog + `" ("owner" TEXT, "oid" INTEGER, PRIMARY KEY ("owner","oid"))`)
	exec("CREATE TABLE INDEX_COLUMNS (SCHEMA_NAME TEXT,TABLE_NAME TEXT,INDEX_NAME TEXT,COLUMN_NAME TEXT,ASCENDING_ORDER INTEGER,INDEX_OID INTEGER)")
	exec("CREATE TABLE M_TABLES (SCHEMA_NAME TEXT,TABLE_NAME TEXT,TABLE_TYPE TEXT)")
	exec("INSERT INTO M_TABLES VALUES ('main','items','COLLECTION')")
	exec("INSERT INTO INDEX_COLUMNS VALUES ('main','items','items__sku_1','sku',1,73)")
	hidden := true
	change := backends.IndexModification{IndexExpiration: backends.IndexExpiration{Name: "sku_1"}, Hidden: &hidden}
	edit := func() *bool {
		old := new(backends.PreviousIndexOptions)
		require.NoError(t, db.InTransaction(ctx, func(tx *fsql.Tx) error {
			return editHashVisibility(ctx, tx, "main", "items", "owner", change, old)
		}))
		return old.Hidden
	}
	check := func(owner string, want bool) {
		indexes, err := hashIndexes(ctx, db, "main", "items", owner)
		require.NoError(t, err)
		require.Len(t, indexes, 1)
		require.Equal(t, want, indexes[0].info.Hidden)
	}
	require.False(t, *edit())
	require.Nil(t, edit())
	check("owner", true)
	check("other", false)
	change.IndexExpiration = backends.IndexExpiration{Key: []backends.IndexKeyPair{{Field: "sku"}}}
	hidden = false
	require.True(t, *edit())
	check("owner", false)
	hidden = true
	require.False(t, *edit())
	exec("UPDATE INDEX_COLUMNS SET INDEX_OID=74")
	check("owner", false)
	require.False(t, *edit())
	oid := int64(73)
	require.NoError(t, removeHashVisibility(ctx, db, "main", "owner", &oid))
	check("owner", true)
	require.NoError(t, removeHashVisibility(ctx, db, "main", "owner", nil))
	check("owner", false)
}
