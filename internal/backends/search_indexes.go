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

import "errors"

const searchIndexCatalogName = ReservedPrefix + "search_indexes"

// SearchIndexCatalog returns the database's internal search index collection.
// Clients cannot open it through Database.Collection.
func SearchIndexCatalog(db Database) (Collection, error) {
	backend, ok := db.(interface{ SearchIndexCatalog() (Collection, error) })
	if !ok {
		return nil, errors.New("backend does not support a search index catalog")
	}
	return backend.SearchIndexCatalog()
}

// SearchIndexCatalog opens the reserved collection through the underlying backend.
func (dbc *databaseContract) SearchIndexCatalog() (Collection, error) {
	return dbc.db.Collection(searchIndexCatalogName)
}
