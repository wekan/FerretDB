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

	"github.com/FerretDB/FerretDB/internal/backends/indexbounds"
	"github.com/FerretDB/FerretDB/internal/backends/indexcollation"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
)

// CollationKeyVersion identifies the comparison tables used in stored keys.
const CollationKeyVersion = indexcollation.CollationKeyVersion

// IndexCollator decodes the persisted SQLite collation specification.
func IndexCollator(raw string) (*indexcollation.Collator, error) {
	spec, err := sjson.Unmarshal([]byte(raw))
	if err != nil {
		return nil, err
	}
	return indexcollation.New(spec)
}

// CollatedKeysFunction is persisted in triggers alongside the key format version.
const CollatedKeysFunction = "ferret_collated_index_keys_v1"

// CollatedSparseKeysFunction omits documents missing every indexed path.
const CollatedSparseKeysFunction = "ferret_collated_sparse_index_keys_v1"

func collatedKeys(sparse bool) func(...driver.Value) (driver.Value, error) {
	return func(args ...driver.Value) (driver.Value, error) {
		if len(args) < 3 {
			return nil, errors.New("missing collated index paths")
		}
		raw, ok := args[0].(string)
		if !ok {
			return nil, errors.New("missing index collation")
		}
		c, err := IndexCollator(raw)
		if err != nil {
			return nil, err
		}
		doc, paths, err := decodeIndexPaths(args[1:])
		if err != nil {
			return nil, err
		}
		c.Transform()(doc)
		keys, err := indexbounds.UniqueKeys(doc, paths, sparse)
		if err != nil {
			return nil, err
		}
		encoded, err := json.Marshal(keys)
		return string(encoded), err
	}
}
