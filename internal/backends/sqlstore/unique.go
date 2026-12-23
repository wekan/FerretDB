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
	"encoding/binary"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
)

type uniqueIndex struct {
	key    []byte
	fields []types.Path
}

func makeUniqueIndex(index backends.IndexInfo) (uniqueIndex, error) {
	key := sha256.Sum256([]byte(index.Name))
	result := uniqueIndex{key: key[:]}
	for _, field := range index.Key {
		path, err := types.NewPathFromString(field.Field)
		if err != nil {
			return result, err
		}
		result.fields = append(result.fields, path)
	}
	return result, nil
}

// uniqueValue uses the same typed field representation as the PostgreSQL
// backend's JSON expression indexes. A missing path does not reserve a key;
// an explicit BSON null does. Array values are indexed as complete values.
func uniqueValue(doc *types.Document, index uniqueIndex) ([]byte, error) {
	hash := sha256.New()
	for _, path := range index.fields {
		value, err := doc.GetByPath(path)
		if err != nil {
			return nil, nil
		}
		data, err := sjson.MarshalSingleValue(value)
		if err != nil {
			return nil, err
		}
		hash.Write(binary.BigEndian.AppendUint64(nil, uint64(len(data))))
		hash.Write(data)
	}
	return hash.Sum(nil), nil
}

func (c *collection) putUniqueKeys(ctx context.Context, tx *sql.Tx, id int64, documentKey []byte, doc *types.Document, indexes []uniqueIndex) error {
	p := c.dialect.bind
	query := "INSERT INTO ferret_unique_keys (collection_id, index_key, value_key, document_key) VALUES (" +
		p(1) + ", " + p(2) + ", " + p(3) + ", " + p(4) + ")"
	for _, index := range indexes {
		value, err := uniqueValue(doc, index)
		if err != nil {
			return err
		}
		if value == nil {
			continue
		}
		if _, err := tx.ExecContext(ctx, query, id, index.key, value, documentKey); err != nil {
			return err
		}
	}
	return nil
}

func (c *collection) removeUniqueKeys(ctx context.Context, tx *sql.Tx, id int64, documentKey []byte) error {
	p := c.dialect.bind
	_, err := tx.ExecContext(ctx, "DELETE FROM ferret_unique_keys WHERE collection_id = "+p(1)+" AND document_key = "+p(2), id, documentKey)
	return err
}

type indexDocument struct {
	recordID int64
	key, raw []byte
}

func (c *collection) backfillIndex(ctx context.Context, tx *sql.Tx, id int64, indexes documentIndexes) error {
	var after int64
	for {
		page, err := c.indexPage(ctx, tx, id, after, nil, false)
		if err != nil {
			return err
		}
		if len(page) == 0 {
			return nil
		}
		for _, entry := range page {
			doc, err := sjson.Unmarshal(entry.raw)
			if err != nil {
				return err
			}
			if err := c.putDocumentIndexKeys(ctx, tx, id, entry.key, doc, indexes); err != nil {
				return err
			}
		}
		after = page[len(page)-1].recordID
	}
}

// indexPage closes its cursor before the transaction issues INSERT statements.
func (c *collection) indexPage(ctx context.Context, tx *sql.Tx, id, after int64, missingHashKey []byte, compound bool) ([]indexDocument, error) {
	p := c.dialect.bind
	query := "SELECT d.record_id, d.document_key, d.document FROM ferret_documents d WHERE d.collection_id = " + p(1) +
		" AND d.record_id > " + p(2)
	args := []any{id, after}
	if missingHashKey != nil {
		predicate, bindings := c.dialect.missingHashKeys(args, missingHashKey, compound)
		query += predicate
		args = bindings
	}
	query += " ORDER BY d.record_id" + c.dialect.limitRows("64")

	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var page []indexDocument
	for rows.Next() {
		var row indexDocument
		if err := rows.Scan(&row.recordID, &row.key, &row.raw); err != nil {
			return nil, err
		}
		page = append(page, row)
	}
	return page, rows.Err()
}
