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
	"context"
	"errors"

	"github.com/FerretDB/FerretDB/internal/types"
)

// SearchIndexCatalogName is the reserved collection for search index metadata.
const SearchIndexCatalogName = ReservedPrefix + "search_indexes"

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
	return dbc.db.Collection(SearchIndexCatalogName)
}

// VectorIndexSpec identifies one physical index on a collection incarnation.
type VectorIndexSpec struct {
	ID, Owner, Path, Metric string
	Dimensions              int
}

// ErrVectorIndexUnsupported is returned when native vector indexing is unavailable.
var ErrVectorIndexUnsupported = errors.New("native vector indexes are unavailable")

// VectorCandidateFilter evaluates the complete predicate before a candidate consumes the limit.
type VectorCandidateFilter func(*types.Document) (bool, error)

// VectorIndexCollection is the optional native approximate vector index API.
type VectorIndexCollection interface {
	VectorIndexReady(context.Context, VectorIndexSpec) (bool, error)
	CreateVectorIndex(context.Context, VectorIndexSpec) error
	DropVectorIndex(context.Context, VectorIndexSpec) error
	// VectorCandidates calls visit synchronously in index order and stops on its first error.
	VectorCandidates(context.Context, VectorIndexSpec, []float64, int, VectorCandidateFilter, func(*types.Document) error) error
}

func (cc *collectionContract) CreateVectorIndex(ctx context.Context, spec VectorIndexSpec) error {
	collection, ok := cc.c.(VectorIndexCollection)
	if !ok {
		return ErrVectorIndexUnsupported
	}
	return collection.CreateVectorIndex(ctx, spec)
}

func (cc *collectionContract) DropVectorIndex(ctx context.Context, spec VectorIndexSpec) error {
	collection, ok := cc.c.(VectorIndexCollection)
	if !ok {
		return ErrVectorIndexUnsupported
	}
	return collection.DropVectorIndex(ctx, spec)
}

func (cc *collectionContract) VectorCandidates(ctx context.Context, spec VectorIndexSpec, query []float64, count int, filter VectorCandidateFilter, visit func(*types.Document) error) error {
	collection, ok := cc.c.(VectorIndexCollection)
	if !ok {
		return ErrVectorIndexUnsupported
	}
	return collection.VectorCandidates(ctx, spec, query, count, filter, visit)
}

func (cc *collectionContract) VectorIndexReady(ctx context.Context, spec VectorIndexSpec) (bool, error) {
	collection, ok := cc.c.(VectorIndexCollection)
	if !ok {
		return false, nil
	}
	return collection.VectorIndexReady(ctx, spec)
}
