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

package sqlite

import (
	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/sqlite/metadata"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
)

// preferredSparseIndex finds the narrowest visible sparse index that covers
// every possible match. The physical partial index and candidate query must
// have the same membership predicate for SQLite to use INDEXED BY.
func preferredSparseIndex(collection *metadata.Collection, filter *types.Document) (string, string) {
	if filter.Len() == 0 {
		return "", ""
	}
	var best *metadata.IndexInfo
	for i := range collection.Settings.Indexes {
		index := &collection.Settings.Indexes[i]
		if !index.Sparse || index.Hidden || len(index.Collation) != 0 || best != nil && len(index.Key) >= len(best.Key) {
			continue
		}
		fields := make([]string, len(index.Key))
		for j, key := range index.Key {
			fields[j] = key.Field
		}
		if backends.SparseFilterImpliesMembership(filter, fields) {
			best = index
		}
	}
	if best == nil {
		return "", ""
	}
	return collection.TableName + "_" + best.Name, metadata.SparsePredicate(*best)
}

// preferredPartialIndex only narrows unhinted reads when the query proves
// membership and constrains the leading key.
func preferredPartialIndex(collection *metadata.Collection, filter *types.Document) (string, string) {
	if filter.Len() == 0 {
		return "", ""
	}
	for _, index := range collection.Settings.Indexes {
		// Binary implication cannot prove membership under another locale.
		if index.Hidden || len(index.Collation) != 0 || len(index.Key) == 0 || len(index.PartialFilterExpression) == 0 {
			continue
		}
		if _, err := filter.Get(index.Key[0].Field); err != nil {
			continue
		}
		predicate := metadata.PartialBTreePredicate(index)
		if predicate == "" {
			continue
		}
		partial, err := sjson.Unmarshal(index.PartialFilterExpression)
		if err != nil {
			continue
		}
		if ok, err := common.FilterImplies(filter, partial); err == nil && ok {
			return collection.TableName + "_" + index.Name, predicate
		}
	}
	return "", ""
}
