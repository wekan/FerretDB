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

package backends

import (
	"fmt"
	"strings"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
)

// SupportsHashedIndexes reports whether the backend builds hashed indexes.
func SupportsHashedIndexes(c Collection) bool {
	supported, ok := c.(interface{ SupportsHashedIndexes() bool })
	return ok && supported.SupportsHashedIndexes()
}

func (cc *collectionContract) SupportsHashedIndexes() bool {
	return SupportsHashedIndexes(cc.c)
}

// HashedIndexArrayMessage identifies attempts to hash a multikey path.
const HashedIndexArrayMessage = "hashed indexes do not currently support array values"

// HashedIndexPathValue walks an indexed path without traversing arrays. A
// missing value or a path through a scalar returns a missing value, which
// hashed indexes encode as BSON null.
func HashedIndexPathValue(doc *types.Document, path []string) (any, error) {
	var value any = doc
	for pos, field := range path {
		parent, ok := value.(*types.Document)
		if !ok {
			return nil, nil
		}
		value, _ = parent.Get(field)
		if _, array := value.(*types.Array); array {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrHashedIndexArray,
				fmt.Sprintf("%s. Found array at path: %s", HashedIndexArrayMessage, strings.Join(path[:pos+1], ".")))
		}
	}
	return value, nil
}
