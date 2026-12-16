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
	"github.com/FerretDB/FerretDB/internal/backends/indexbounds"
	"github.com/FerretDB/FerretDB/internal/backends/sqlite/metadata"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func narrowByIndexBounds(where string, args []any, bounds *indexbounds.Bounds, meta *metadata.Collection, indexName string) (string, []any) {
	if bounds == nil {
		return where, args
	}
	prefix, hashField := bounds.HashedSeekPrefix()
	if hashField != "" {
		for _, index := range meta.Settings.Indexes {
			if indexName != meta.TableName+"_"+index.Name {
				continue
			}
			expr := metadata.HashedKeyExpr(hashField, index.Key)
			condition, values := bounds.HashedSeek(expr, func() string { return "?" })
			if condition == "" {
				break
			}
			for _, field := range prefix.Keys() {
				value := must.NotFail(prefix.Get(field))
				predicate, operands := hashedPrefixCondition(field, []any{value})
				where = addIndexPredicate(where, predicate)
				args = append(args, operands...)
			}
			return addIndexPredicate(where, condition), append(args, values...)
		}
	}
	condition, values := bounds.SerializedSeek(jsonPathExpr)
	return addIndexPredicate(where, condition), append(args, values...)
}

func addIndexPredicate(where, condition string) string {
	if condition == "" {
		return where
	}
	if where == "" {
		where = " WHERE " + condition
	} else {
		where += " AND " + condition
	}
	return where
}
