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
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"

	"golang.org/x/text/collate"
	"golang.org/x/text/language"

	"github.com/FerretDB/FerretDB/internal/backends/indexbounds"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// CollatedKeysFunction is persisted in triggers alongside the key format version.
const CollatedKeysFunction = "ferret_collated_index_keys_v1"

// CollatedSparseKeysFunction omits documents missing every indexed path.
const CollatedSparseKeysFunction = "ferret_collated_sparse_index_keys_v1"

// IndexCollator validates the options even when the collection is empty.
func IndexCollator(raw string) (*collate.Collator, error) {
	spec, err := sjson.Unmarshal([]byte(raw))
	if err != nil {
		return nil, err
	}
	locale, _ := spec.Get("locale")
	name, ok := locale.(string)
	base, variant, hasVariant := strings.Cut(name, "@collation=")
	if !ok || (hasVariant && variant != "search") {
		return nil, errors.New("unsupported index locale")
	}
	tag, err := language.Parse(strings.ReplaceAll(base, "_", "-"))
	if err != nil {
		return nil, err
	}
	level, _ := spec.Get("caseLevel")
	alternate, _ := spec.Get("alternate")
	if level == true {
		return nil, errors.New("unique indexes do not support caseLevel")
	}
	if hasVariant {
		tag, err = tag.SetTypeForKey("co", variant)
		if err != nil {
			return nil, err
		}
	}
	if alternate == "shifted" || (alternate == nil && base == "th") {
		if variable, _ := spec.Get("maxVariable"); variable == "space" {
			return nil, errors.New("shifted unique indexes require maxVariable punct")
		}
		tag, err = tag.SetTypeForKey("ka", "shifted")
		if err != nil {
			return nil, err
		}
	}
	var options []collate.Option
	strength, _ := spec.Get("strength")
	switch strength {
	case int32(1), int64(1), float64(1):
		options = append(options, collate.Loose)
	case int32(2), int64(2), float64(2):
		options = append(options, collate.IgnoreCase)
	case nil, int32(3), int64(3), float64(3):
	default:
		return nil, errors.New("unique index collation requires strength 1, 2 or 3")
	}
	if numeric, _ := spec.Get("numericOrdering"); numeric == true {
		options = append(options, collate.Numeric)
	}
	return collate.New(tag, options...), nil
}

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
		collationTransform(c)(doc)
		keys, err := indexbounds.UniqueKeys(doc, paths, sparse)
		if err != nil {
			return nil, err
		}
		encoded, err := json.Marshal(keys)
		return string(encoded), err
	}
}

// collationTransform replaces strings in private BSON values with order-preserving
// comparison keys. Document field names and all other BSON types stay unchanged.
func collationTransform(c *collate.Collator) func(any) any {
	var buf collate.Buffer
	var transform func(any) any
	transform = func(value any) any {
		switch v := value.(type) {
		case string:
			buf.Reset()
			return hex.EncodeToString(c.KeyFromString(&buf, v))
		case *types.Document:
			for _, k := range v.Keys() {
				v.Set(k, transform(must.NotFail(v.Get(k))))
			}
		case *types.Array:
			for i := 0; i < v.Len(); i++ {
				must.NoError(v.Set(i, transform(must.NotFail(v.Get(i)))))
			}
		}
		return value
	}
	return transform
}
