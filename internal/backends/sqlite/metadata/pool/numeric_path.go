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

package pool

import (
	"database/sql/driver"
	"encoding/json"
	"errors"
	"strings"

	"modernc.org/sqlite"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/indexbounds"
	"github.com/FerretDB/FerretDB/internal/handler/commonpath"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
)

// ValidateNumericPathFunction validates a numeric B-tree index path.
const ValidateNumericPathFunction = "ferret_validate_numeric_index_path"

// ValidateCompoundPathsFunction validates all key branches of a compound B-tree index.
const ValidateCompoundPathsFunction = "ferret_validate_compound_index_paths"

// SparseKeyFunction reports whether a document contributes a sparse index key.
const SparseKeyFunction = "ferret_has_sparse_index_key"

// SparseKeysFunction extracts the encoded key list for a unique sparse index.
const SparseKeysFunction = "ferret_sparse_index_keys"

// UniqueKeysFunction includes missing fields as null keys.
const UniqueKeysFunction = "ferret_unique_index_keys"

// GeoMultikeyFunction detects indexed arrays on a compound 2dsphere prefix.
const GeoMultikeyFunction = "ferret_geo_multikey"

func geoMultikey(args ...driver.Value) (driver.Value, error) {
	doc, paths, err := decodeIndexPaths(args)
	if err != nil {
		return nil, err
	}
	if !commonpath.TraversesArray(doc, paths[0]) {
		return int64(0), nil
	}
	if len(paths) == 1 {
		return int64(1), nil
	}
	var locations []types.Path
	for _, path := range paths[1:] {
		locations = append(locations, types.NewStaticPath(path...))
	}
	member, err := commonpath.GeoIndexContainsDocument(doc, locations)
	if err != nil {
		return nil, err
	}
	if member {
		return int64(1), nil
	}
	return int64(0), nil
}

var indexKeyFunctions = []struct {
	name string
	argc int32
	call func(...driver.Value) (driver.Value, error)
}{
	{PartialIndexFilter, 2, partialIndexFilter},
	{CollatedPartialIndexFilter, 3, partialIndexFilter},
	{GeoMultikeyFunction, -1, geoMultikey},
	{SparseKeysFunction, -1, uniqueKeys(true)},
	{CollatedKeysFunction, -1, collatedKeys(false)},
	{CollatedSparseKeysFunction, -1, collatedKeys(true)},
	{UniqueKeysFunction, -1, uniqueKeys(false)},
	{SparseKeyFunction, -1, sparseKey},
	{ValidateNumericPathFunction, 2, validateNumericPath},
	{ValidateCompoundPathsFunction, -1, validateCompoundPaths},
}

func init() {
	for _, fn := range indexKeyFunctions {
		sqlite.MustRegisterDeterministicScalarFunction(fn.name, fn.argc,
			func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
				return fn.call(args...)
			})
	}
}

func uniqueKeys(sparse bool) func(...driver.Value) (driver.Value, error) {
	return func(args ...driver.Value) (driver.Value, error) {
		doc, paths, err := decodeIndexPaths(args)
		if err != nil {
			return nil, err
		}
		keys, err := indexbounds.UniqueKeys(doc, paths, sparse)
		if err != nil {
			return nil, err
		}
		encoded, err := json.Marshal(keys)
		return string(encoded), err
	}

}

func sparseKey(args ...driver.Value) (driver.Value, error) {
	doc, paths, err := decodeIndexPaths(args)
	if err != nil {
		return nil, err
	}
	return indexbounds.HasSparseKey(doc, paths)
}

func validateNumericPath(args ...driver.Value) (driver.Value, error) {
	if len(args) != 2 {
		return nil, errors.New("numeric index validation requires a JSON document and field path")
	}
	data, ok := args[0].(string)
	path, validPath := args[1].(string)
	if !ok || !validPath {
		return nil, errors.New("numeric index validation requires a JSON document and field path")
	}
	parts := strings.Split(path, ".")
	doc, err := sjson.UnmarshalFields([]byte(data), parts[:1])
	if err != nil {
		return nil, err
	}
	if err = backends.ValidateNumericIndexPath(doc, parts); err != nil {
		return nil, err
	}
	return int64(1), nil
}

func validateCompoundPaths(args ...driver.Value) (driver.Value, error) {
	if len(args) < 3 {
		return nil, errors.New("compound index validation requires a JSON document and field paths")
	}
	doc, paths, err := decodeIndexPaths(args)
	if err != nil {
		return nil, err
	}
	if err := indexbounds.ValidateCompoundPaths(doc, paths); err != nil {
		return nil, err
	}
	return int64(1), nil
}

func decodeIndexPaths(args []driver.Value) (*types.Document, [][]string, error) {
	if len(args) < 2 {
		return nil, nil, errors.New("index key extraction requires a JSON document and field paths")
	}
	data, ok := args[0].(string)
	if !ok {
		return nil, nil, errors.New("index key extraction requires a JSON document")
	}
	paths := make([][]string, len(args)-1)
	fields := make([]string, len(paths))
	for i, arg := range args[1:] {
		path, ok := arg.(string)
		if !ok {
			return nil, nil, errors.New("index key extraction requires string field paths")
		}
		paths[i] = strings.Split(path, ".")
		fields[i] = paths[i][0]
	}
	doc, err := sjson.UnmarshalFields([]byte(data), fields)
	return doc, paths, err
}
