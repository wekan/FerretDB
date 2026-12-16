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

package sqlstore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"slices"
	"strings"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/indexbounds"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
)

// SupportsSparseIndexes reports support for sparse ordinary keys.
func (c *collection) SupportsSparseIndexes() bool { return true }

func ordinarySparse(index backends.IndexInfo) bool {
	return index.Sparse && !slices.ContainsFunc(index.Key, func(k backends.IndexKeyPair) bool { return k.Text || k.Plane2D || k.Sphere2D || k.Hashed })
}

type sparseIndex struct {
	key    []byte
	unique bool
	paths  [][]string
}

func makeSparseIndex(key []byte, index backends.IndexInfo) sparseIndex {
	result := sparseIndex{key: key, unique: index.Unique}
	for _, k := range index.Key {
		result.paths = append(result.paths, strings.Split(k.Field, "."))
	}
	return result
}

var errSparseDuplicate = errors.New("duplicate sparse index key")

// Sparse indexes use the equality table with a NULL equality_field. The
// buckets represent complete BSON tuples, not scalar leading-field values.
func (c *collection) putSparseKeys(ctx context.Context, tx *sql.Tx, id int64, document []byte, doc *types.Document, index sparseIndex) error {
	keys, err := indexbounds.SparseFingerprints(doc, index.paths)
	if err != nil {
		return err
	}
	buckets := map[[32]byte][]string{}
	for _, k := range keys {
		buckets[k.Hash] = append(buckets[k.Hash], k.Key)
	}
	p := c.dialect.bind
	insert := "INSERT INTO ferret_equality_keys (collection_id,index_key,value_key,document_key) VALUES (" + p(1) + "," + p(2) + "," + p(3) + "," + p(4) + ")"
	for hash, values := range buckets {
		if index.unique {
			if err := c.checkSparseBucket(ctx, tx, id, index, hash, values); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, insert, id, index.key, hash[:], document); err != nil {
			return err
		}
	}
	return nil
}

// Under the collection write lock, verify potential duplicates using the
// original BSON keys so a shared hash alone cannot reject distinct values.
func (c *collection) checkSparseBucket(ctx context.Context, tx *sql.Tx, id int64, index sparseIndex, hash [32]byte, values []string) error {
	p := c.dialect.bind
	q := "SELECT d.document FROM ferret_equality_keys k JOIN ferret_documents d ON d.collection_id=k.collection_id AND d.document_key=k.document_key WHERE k.collection_id=" + p(1) + " AND k.index_key=" + p(2) + " AND k.value_key=" + p(3)
	rows, err := tx.QueryContext(ctx, q, id, index.key, hash[:])
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return err
		}
		doc, err := sjson.Unmarshal(raw)
		if err != nil {
			return err
		}
		keys, err := indexbounds.SparseFingerprints(doc, index.paths)
		if err != nil {
			return err
		}
		for _, k := range keys {
			if k.Hash != hash {
				continue
			}
			for _, value := range values {
				if indexbounds.CompareEncodedKeys(k.Key, value) == 0 {
					return errSparseDuplicate
				}
			}
		}
	}
	return rows.Err()
}

func (c *collection) sparseCandidates(query string, args []any, index backends.IndexInfo) (string, []any) {
	key := sha256.Sum256([]byte(index.Name))
	query += " AND EXISTS (SELECT 1 FROM ferret_equality_keys k WHERE k.collection_id=d.collection_id AND k.document_key=d.document_key AND k.index_key=" + c.dialect.bind(len(args)+1) + ")"
	return query, append(args, key[:])
}
