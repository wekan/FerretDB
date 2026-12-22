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

package metadata

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/types"
)

func TestUniqueCollationVersion(t *testing.T) {
	spec := types.MakeDocument(1)
	spec.Set("locale", "en")
	indexes := Indexes{{Name: "alias", Key: []IndexKeyPair{{Field: "alias"}}, PrepareUnique: true, Collation: spec}}
	require.NoError(t, indexes[0].initializeCollation())
	for _, version := range []string{indexes[0].CollationKeyVersion, "obsolete", ""} {
		copy := indexes.deepCopy()
		require.Equal(t, indexes[0].CollationKeyVersion, copy[0].CollationKeyVersion)
		copy[0].CollationKeyVersion = version
		var catalog Indexes
		require.NoError(t, catalog.unmarshal(copy.marshal()))
		if version == indexes[0].CollationKeyVersion {
			require.NoError(t, catalog[0].checkCollationVersion())
		} else {
			require.ErrorContains(t, catalog[0].checkCollationVersion(), "rebuild index alias")
		}
	}
}
