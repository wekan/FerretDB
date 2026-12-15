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
	sqlite.MustRegisterDeterministicScalarFunction(HashedKeyFunction, -1,
		func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
			if len(args) < 2 {
				return nil, errors.New("hashed key requires a JSON document and field path")
			}
			document, ok := args[0].(string)
			if !ok {
				return nil, errors.New("hashed key requires a JSON document")
			}
			paths := make([]string, len(args)-1)
			for i, arg := range args[1:] {
				path, ok := arg.(string)
				if !ok {
					return nil, errors.New("hashed key requires string field paths")
				}
				paths[i] = path
			}
			return hashedKey(document, paths[0], paths[1:]...)
		})
}

// hashedKey rejects arrays anywhere along any indexed path. Missing
// values, including paths through a scalar, hash as BSON null.
func hashedKey(document, path string, otherPaths ...string) (int64, error) {
	paths := append([]string{path}, otherPaths...)
	fields := make([][]string, len(paths))
	top := make([]string, len(paths))
	for i, path := range paths {
		fields[i] = strings.Split(path, ".")
		top[i] = fields[i][0]
	}
	doc, err := sjson.UnmarshalFields([]byte(document), top)
	if err != nil {
		return 0, err
	}

	var key any
	for i, path := range fields {
		var value any = doc
		for j, field := range path {
			current, ok := value.(*types.Document)
			if !ok {
				value = nil
				break
			}
			value, _ = current.Get(field)
			if _, array := value.(*types.Array); array {
				return 0, fmt.Errorf("%s. Found array at path: %s", hashedArrayError, strings.Join(path[:j+1], "."))
			}
		}
		if i == 0 {
			key = value
		}
	}
	return bson.HashedIndexKey(key)
}
