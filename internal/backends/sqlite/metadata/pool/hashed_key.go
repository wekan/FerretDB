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
	"errors"
	"fmt"
	"strings"

	"modernc.org/sqlite"

	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
)

// HashedKeyFunction is the deterministic SQL function for BSON hashed keys.
const HashedKeyFunction = "ferret_hashed_key"

const hashedArrayError = "hashed indexes do not currently support array values"

// MapHashedIndexError translates a SQLite expression-index error to its wire code.
func MapHashedIndexError(err error) error {
	if err != nil && strings.Contains(err.Error(), hashedArrayError) {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrHashedIndexArray, err.Error())
	}
	return err
}

func init() {
	sqlite.MustRegisterDeterministicScalarFunction(HashedKeyFunction, 2,
		func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
			document, ok := args[0].(string)
			if !ok {
				return nil, errors.New("hashed key requires a JSON document")
			}
			path, ok := args[1].(string)
			if !ok {
				return nil, errors.New("hashed key requires a field path")
			}
			return hashedKey(document, path)
		})
}

// hashedKey rejects arrays anywhere along the indexed path. Missing
// values, including paths through a scalar, hash as BSON null.
func hashedKey(document, path string) (int64, error) {
	fields := strings.Split(path, ".")
	doc, err := sjson.UnmarshalFields([]byte(document), fields[:1])
	if err != nil {
		return 0, err
	}

	var value any = doc
	for i, field := range fields {
		current, ok := value.(*types.Document)
		if !ok {
			return bson.HashedIndexKey(nil)
		}
		value, _ = current.Get(field)
		if _, array := value.(*types.Array); array {
			return 0, fmt.Errorf("%s. Found array at path: %s", hashedArrayError, strings.Join(fields[:i+1], "."))
		}
	}
	return bson.HashedIndexKey(value)
}
