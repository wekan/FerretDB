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

package mysql

import (
	"errors"
	"fmt"

	"github.com/go-sql-driver/mysql"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/mysql/metadata"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func resolveIndexHint(indexes metadata.Indexes, hint any) (*metadata.IndexInfo, error) {
	if hint == nil {
		return nil, nil
	}
	var found *metadata.IndexInfo
	for _, index := range indexes {
		if index.Hidden || !matchesIndexHint(index, hint) {
			continue
		}
		if found != nil {
			return nil, backends.ErrIndexHintAmbiguous
		}
		found = &index
	}
	if found == nil {
		return nil, backends.ErrIndexHintNotFound
	}
	if found.Index == "" || len(found.Key) == 0 || (found.PartialFilterExpression != nil && found.Collation == nil) {
		return nil, fmt.Errorf("%w: %q", backends.ErrIndexHintUnsupported, found.Name)
	}
	for _, key := range found.Key {
		if key.Plane2D || key.Sphere2D {
			return nil, fmt.Errorf("%w: %q", backends.ErrIndexHintUnsupported, found.Name)
		}
	}
	return found, nil
}

func matchesIndexHint(index metadata.IndexInfo, hint any) bool {
	switch hint := hint.(type) {
	case string:
		return hint == index.Name
	case *types.Document:
		if hint.Len() != len(index.Key) {
			return false
		}
		for i, field := range hint.Keys() {
			key := index.Key[i]
			if field != key.Field {
				return false
			}
			var want any = int32(1)
			switch {
			case key.Hashed:
				want = "hashed"
			case key.Plane2D:
				want = "2d"
			case key.Sphere2D:
				want = "2dsphere"
			case key.Descending:
				want = int32(-1)
			}
			if types.CompareForAggregation(must.NotFail(hint.Get(field)), want) != types.Equal {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func mysqlIndexHintError(err error, hint any) error {
	var mysqlErr *mysql.MySQLError
	if hint != nil && errors.As(err, &mysqlErr) {
		switch mysqlErr.Number {
		case 1176: // The physical index disappeared after reading the catalog.
			return backends.ErrIndexHintNotFound
		case 1054: // Legacy generated column names cannot serve this hinted range.
			return backends.ErrIndexHintUnsupported
		}
	}
	return err
}
