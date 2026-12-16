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
)

func narrowByIndexBounds(where string, args []any, bounds *indexbounds.Bounds, meta *metadata.Collection, indexName string) (string, []any) {
	if bounds == nil {
		return where, args
	}
	for _, index := range meta.Settings.Indexes {
		if indexName == meta.TableName+"_"+index.Name && len(index.Key) != 0 && index.Key[0].Hashed {
			expr := metadata.HashedKeyExpr(index.Key[0].Field, index.Key)
			condition, values := bounds.HashedSeek(expr, func() string { return "?" })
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
