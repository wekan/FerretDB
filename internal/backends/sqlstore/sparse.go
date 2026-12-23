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
	"fmt"
	"slices"
	"strings"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/indexbounds"
	"github.com/FerretDB/FerretDB/internal/backends/indexcollation"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// SupportsSparseIndexes reports support for sparse ordinary keys.
func (c *collection) SupportsSparseIndexes() bool { return true }

// SupportsCollatedSparseIndexes enables locale-aware sparse uniqueness.
func (c *collection) SupportsCollatedSparseIndexes() bool { return true }

func ordinarySparse(index backends.IndexInfo) bool {
	return index.Sparse && !slices.ContainsFunc(index.Key, func(k backends.IndexKeyPair) bool { return k.Text || k.Plane2D || k.Sphere2D || k.Hashed })
}

type sparseIndex struct {
	transform                func(any) any
	key                      []byte
	unique, prepared, sparse bool
	previous, filter         *types.Document
	paths                    [][]string
}

func makeSparseIndex(key []byte, index backends.IndexInfo) (sparseIndex, error) {
	result := sparseIndex{key: key, unique: index.Unique, prepared: index.PrepareUnique, sparse: index.Sparse, filter: index.PartialFilterExpression}
	for _, k := range index.Key {
		result.paths = append(result.paths, strings.Split(k.Field, "."))
	}
	if index.Collation != nil {
		c, err := indexcollation.New(index.Collation)
		if err != nil {
			return sparseIndex{}, handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, err.Error())
		}
		result.transform = c.Transform()
	}
	return result, nil
}

// Evaluate membership on each version independently. An unchanged tuple
// entering the filter is a new claim even during preparation.
func (index sparseIndex) fingerprints(doc *types.Document) ([]indexbounds.SparseFingerprint, error) {
	if index.filter != nil {
		var matches bool
		var err error
		if index.transform != nil && common.FilterUsesStringComparison(index.filter) {
			// Matching rewrites string operands. Preserve the reusable predicate.
			matches, err = indexcollation.MatchFilter(doc, index.filter.DeepCopy(), index.transform)
		} else {
			matches, err = common.FilterDocument(doc, index.filter)
		}
		if err != nil || !matches {
			return nil, err
		}
	}
	if index.transform != nil {
		doc = index.transform(doc.DeepCopy()).(*types.Document)
	}
	return indexbounds.UniqueFingerprints(doc, index.paths, index.sparse)
}

var errSparseDuplicate = errors.New("duplicate sparse index key")

// Sparse indexes use a reserved marker in the equality catalog. The
// buckets represent complete BSON tuples, not scalar leading-field values.
func (c *collection) putSparseKeys(ctx context.Context, tx *sql.Tx, id int64, document []byte, doc *types.Document, index sparseIndex) error {
	keys, err := index.fingerprints(doc)
	if err != nil {
		return err
	}
	prior := map[[32]byte][]string{}
	if index.prepared && index.previous != nil {
		old, err := index.fingerprints(index.previous)
		if err != nil {
			return err
		}
		for _, k := range old {
			prior[k.Hash] = append(prior[k.Hash], k.Key)
		}
	}
	buckets := map[[32]byte][]string{}
	for _, k := range keys {
		buckets[k.Hash] = append(buckets[k.Hash], k.Key)
	}
	p := c.dialect.bind
	insert := "INSERT INTO ferret_equality_keys (collection_id,index_key,value_key,document_key) VALUES (" + p(1) + "," + p(2) + "," + p(3) + "," + p(4) + ")"
	for hash, values := range buckets {
		// Grandfather only tuples retained by this owner.
		if index.prepared {
			values = slices.DeleteFunc(values, func(value string) bool {
				return slices.ContainsFunc(prior[hash], func(old string) bool { return indexbounds.CompareEncodedKeys(old, value) == 0 })
			})
		}
		if (index.unique || index.prepared) && len(values) > 0 {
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
		keys, err := index.fingerprints(doc)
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

// Partial indexes created before tuple storage need a predicate scan until
// rebuilt. Earlier staged and converted indexes already have complete keys.
func storedMembership(index backends.IndexInfo) bool {
	return ordinarySparse(index) || index.PartialFilterExpression != nil && (index.PartialKeys || index.PrepareUnique || index.ConvertedUnique)
}

func (c *collection) membershipCandidates(query string, args []any, index backends.IndexInfo) (string, []any) {
	key := sha256.Sum256([]byte(index.Name))
	query += " AND EXISTS (SELECT 1 FROM ferret_equality_keys k WHERE k.collection_id=d.collection_id AND k.document_key=d.document_key AND k.index_key=" + c.dialect.bind(len(args)+1) + ")"
	return query, append(args, key[:])
}

// membershipMarker identifies the ordered paths and membership predicate independently
// of its name. Ordinary equality fields cannot start with a dollar sign.
func membershipMarker(index backends.IndexInfo) []byte {
	h := sha256.New()
	for _, key := range index.Key {
		fmt.Fprintf(h, "%d:%s:%t", len(key.Field), key.Field, key.Descending)
	}
	if index.PartialFilterExpression != nil {
		// A replacement may reuse the same name and paths but select other rows.
		h.Write(must.NotFail(sjson.Marshal(index.PartialFilterExpression)))
		return []byte(fmt.Sprintf("$partial:%x", h.Sum(nil)))
	}
	return []byte(fmt.Sprintf("$sparse:%x", h.Sum(nil)))
}

// Prefer membership scans, then fully constrained hash lookups. Choose
// the shortest eligible index and break ties by name within each class.
func (c *collection) preferredReadIndex(ctx context.Context, plan *readPlan, filter, hashFilter *types.Document) (backends.IndexInfo, error) {
	var best, hash backends.IndexInfo
	var candidates []backends.IndexInfo
	if filter.Len() == 0 || len(exactDocumentIDs(filter)) != 0 {
		return best, nil
	}
	p := c.dialect.bind
	q := "SELECT i.definition FROM ferret_indexes i JOIN ferret_collections c ON c.collection_id=i.collection_id WHERE c.database_name=" + p(1) + " AND c.collection_name=" + p(2) + " AND i.equality_field IS NOT NULL"
	rows, err := c.db.QueryContext(ctx, q, []byte(c.database), []byte(c.name))
	if err != nil {
		return best, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return best, err
		}
		def, err := decodeIndex(raw)
		if err != nil {
			return best, err
		}
		index := def.IndexInfo
		plan.identify(index.Name, def.UsageID)
		if index.Hidden || len(index.Key) == 0 || index.Collation != nil {
			continue
		}
		if !storedMembership(index) {
			if _, ok := hashedEqualityIndex(nil, index); ok || equalityField(index) != "" {
				candidates = append(candidates, index)
			}
			if best.Name == "" && (hash.Name == "" || len(index.Key) < len(hash.Key) ||
				len(index.Key) == len(hash.Key) && index.Name < hash.Name) && automaticHashLookup(index, hashFilter) {
				hash = index
			}
			continue
		}
		if best.Name != "" && (len(index.Key) > len(best.Key) || len(index.Key) == len(best.Key) && index.Name >= best.Name) {
			continue
		}
		if index.PartialFilterExpression != nil {
			if !filter.Has(index.Key[0].Field) {
				continue
			}
			if ok, err := common.FilterImplies(filter, index.PartialFilterExpression); err == nil && ok {
				best = index
			}
			continue
		}
		fields := make([]string, len(index.Key))
		for i, key := range index.Key {
			fields[i] = key.Field
		}
		if backends.SparseFilterImpliesMembership(filter, fields) {
			best = index
		}
	}
	if best.Name == "" {
		best = hash
	}
	if best.Name == "" && plan != nil {
		plan.candidates = candidates
		plan.union = planHashUnion(candidates, hashFilter)
	}
	return best, rows.Err()
}

// An index can disappear or be recreated between planning and execution.
// Exclude a row only if the expected membership definition still exists and
// that document has no keys in it. The handler checks the original filter.
func (c *collection) autoMembershipCandidates(query string, args []any, index backends.IndexInfo) (string, []any) {
	key := sha256.Sum256([]byte(index.Name))
	p := c.dialect.bind
	query += " AND NOT EXISTS (SELECT 1 FROM ferret_indexes i WHERE i.collection_id=d.collection_id AND i.index_key=" + p(len(args)+1) +
		" AND i.equality_field=" + p(len(args)+2) + " AND NOT EXISTS (SELECT 1 FROM ferret_equality_keys k WHERE k.collection_id=i.collection_id AND k.index_key=i.index_key AND k.document_key=d.document_key))"
	return query, append(args, key[:], membershipMarker(index))
}
