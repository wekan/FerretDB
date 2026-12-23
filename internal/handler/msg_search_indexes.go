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

package handler

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/FerretDB/wire"
	"github.com/google/uuid"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/stages"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
	"github.com/FerretDB/FerretDB/internal/vector"
)

type vectorIndexDefinition struct {
	path, metric, method string
	dimensions           int64
	filterPaths          []string
}

func parseVectorIndex(definition *types.Document) (vectorIndexDefinition, error) {
	var index vectorIndexDefinition
	bad := func(message string) error {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, message)
	}
	if definition.Len() != 1 {
		return index, bad("A vector index definition must contain only fields")
	}
	fields, err := common.GetRequiredParam[*types.Array](definition, "fields")
	if err != nil {
		return index, err
	}
	paths := make(map[string]bool)
	for i := 0; i < fields.Len(); i++ {
		v, _ := fields.Get(i)
		field, ok := v.(*types.Document)
		if !ok {
			return index, bad("Vector index fields must be documents")
		}
		path, err := common.GetRequiredParam[string](field, "path")
		if err != nil {
			return index, err
		}
		if _, err := types.NewPathFromString(path); err != nil || path == "" || strings.HasPrefix(path, "$") || paths[path] {
			return index, bad("Vector index field paths must be valid and unique")
		}
		paths[path] = true
		kind, err := common.GetRequiredParam[string](field, "type")
		if err != nil {
			return index, err
		}
		switch kind {
		case "filter":
			if field.Len() != 2 {
				return index, bad("A vector index filter field accepts only type and path")
			}
			index.filterPaths = append(index.filterPaths, path)
		case "vector":
			if index.path != "" {
				return index, bad("The index must have exactly one vector field")
			}
			for _, key := range field.Keys() {
				switch key {
				case "path", "type", "numDimensions", "similarity", "indexingMethod", "quantization":
				default:
					return index, bad("Unknown vector index field option: " + key)
				}
			}
			method, err := common.GetOptionalParam(field, "indexingMethod", "flat")
			if err != nil || (method != "flat" && method != "hnsw") {
				return index, bad("Local vector search indexes support indexingMethod flat or hnsw")
			}
			index.method = method
			quantization, err := common.GetOptionalParam(field, "quantization", "none")
			if err != nil || quantization != "none" {
				return index, bad("Local vector search indexes support quantization none")
			}
			dimensions, _ := field.Get("numDimensions")
			index.dimensions, err = handlerparams.GetWholeNumberParam(dimensions)
			if err != nil || index.dimensions < 1 || index.dimensions > vector.MaxDimensions {
				return index, bad("numDimensions must be an integer from 1 to 4096")
			}
			if method == "hnsw" && index.dimensions > 2000 {
				return index, bad("HNSW supports up to 2000 dimensions")
			}
			index.metric, err = common.GetRequiredParam[string](field, "similarity")
			if err != nil {
				return index, err
			}
			switch index.metric {
			case "cosine", "dotProduct", "euclidean":
			default:
				return index, bad("Unknown vector search similarity: " + index.metric)
			}
			index.path = path
		default:
			return index, bad("Vector index fields must have type vector or filter")
		}
	}
	if index.path == "" {
		return index, bad("The index must have exactly one vector field")
	}
	return index, nil
}

type searchIndexCatalog struct {
	collection backends.Collection
	native     backends.VectorIndexCollection
	owner      string
}

func openSearchIndexCatalog(ctx context.Context, db backends.Database, name string) (searchIndexCatalog, error) {
	result, err := db.ListCollections(ctx, &backends.ListCollectionsParams{Name: name})
	if err != nil {
		return searchIndexCatalog{}, err
	}
	if len(result.Collections) == 0 {
		return searchIndexCatalog{}, handlererrors.NewCommandErrorMsg(handlererrors.ErrNamespaceNotFound, "Collection does not exist: "+name)
	}
	if result.Collections[0].UUID == "" {
		return searchIndexCatalog{}, handlererrors.NewCommandErrorMsg(handlererrors.ErrNotImplemented, "Search indexes require a collection UUID")
	}
	collection, err := backends.SearchIndexCatalog(db)
	if err != nil {
		return searchIndexCatalog{}, err
	}
	source, err := db.Collection(name)
	if err != nil {
		return searchIndexCatalog{}, err
	}
	native, _ := source.(backends.VectorIndexCollection)
	return searchIndexCatalog{collection: collection, native: native, owner: result.Collections[0].UUID}, nil
}

type searchIndexSelector struct {
	name, id string
}

func parseSearchIndexSelector(spec *types.Document, required bool) (searchIndexSelector, error) {
	var selector searchIndexSelector
	var err error
	if spec.Has("name") {
		selector.name, err = common.GetRequiredParam[string](spec, "name")
		if err != nil {
			return selector, err
		}
	}
	if spec.Has("id") {
		selector.id, err = common.GetRequiredParam[string](spec, "id")
		if err != nil {
			return selector, err
		}
	}
	if (spec.Has("name") && selector.name == "") || (spec.Has("id") && selector.id == "") ||
		(spec.Has("name") && spec.Has("id")) || (required && selector == (searchIndexSelector{})) {
		return selector, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "Specify one non-empty search index name or id")
	}
	return selector, nil
}

func (c searchIndexCatalog) read(ctx context.Context, selector searchIndexSelector) ([]*types.Document, error) {
	filter := must.NotFail(types.NewDocument("owner", c.owner))
	if selector.name != "" {
		filter.Set("_id", c.owner+"/"+selector.name)
	}
	if selector.id != "" {
		filter.Set("id", selector.id)
	}
	query, err := c.collection.Query(ctx, &backends.QueryParams{Operation: "find", Filter: filter})
	if err != nil {
		return nil, err
	}
	defer query.Iter.Close()
	var indexes []*types.Document
	for {
		_, doc, err := query.Iter.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			return indexes, nil
		}
		if err != nil {
			return nil, err
		}
		match, err := common.FilterDocument(doc, filter)
		if err != nil {
			return nil, err
		}
		if match {
			indexes = append(indexes, doc)
		}
	}
}

func (h *Handler) searchIndexCommand(ctx context.Context, msg *wire.OpMsg) (*types.Document, searchIndexCatalog, error) {
	doc, err := opMsgDocument(msg)
	if err != nil {
		return nil, searchIndexCatalog{}, err
	}
	dbName, err := common.GetRequiredParam[string](doc, "$db")
	if err != nil {
		return nil, searchIndexCatalog{}, err
	}
	name, err := common.GetRequiredParam[string](doc, doc.Command())
	if err != nil {
		return nil, searchIndexCatalog{}, err
	}
	db, err := h.b.Database(dbName)
	if err != nil {
		if backends.ErrorCodeIs(err, backends.ErrorCodeDatabaseNameIsInvalid) {
			err = handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidNamespace, "Invalid database name: "+dbName)
		}
		return nil, searchIndexCatalog{}, err
	}
	if _, err := db.Collection(name); err != nil {
		if backends.ErrorCodeIs(err, backends.ErrorCodeCollectionNameIsInvalid) {
			err = handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidNamespace, "Invalid collection name: "+name)
		}
		return nil, searchIndexCatalog{}, err
	}
	catalog, err := openSearchIndexCatalog(ctx, db, name)
	return doc, catalog, err
}

// MsgCreateSearchIndexes implements createSearchIndexes for local text and vector indexes.
func (h *Handler) MsgCreateSearchIndexes(ctx context.Context, msg *wire.OpMsg) (*wire.OpMsg, error) {
	h.searchIndexesMu.Lock()
	defer h.searchIndexesMu.Unlock()
	doc, catalog, err := h.searchIndexCommand(ctx, msg)
	if err != nil {
		return nil, err
	}
	indexes, err := common.GetRequiredParam[*types.Array](doc, "indexes")
	if err != nil {
		return nil, err
	}
	if indexes.Len() == 0 {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "indexes must contain at least one definition")
	}
	records := make([]*types.Document, 0, indexes.Len())
	created := types.MakeArray(indexes.Len())
	for i := 0; i < indexes.Len(); i++ {
		value, _ := indexes.Get(i)
		spec, ok := value.(*types.Document)
		if !ok {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "Search index specifications must be documents")
		}
		for _, key := range spec.Keys() {
			if key != "name" && key != "type" && key != "definition" {
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "Unknown search index option: "+key)
			}
		}
		kind, err := common.GetOptionalParam(spec, "type", "search")
		if err != nil || kind != "vectorSearch" && kind != "search" {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrNotImplemented, "Expected search or vectorSearch index type")
		}
		name, err := common.GetOptionalParam(spec, "name", "default")
		if err != nil || name == "" || len(name) > 255 {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "Search index name must contain 1 to 255 bytes")
		}
		definition, err := common.GetRequiredParam[*types.Document](spec, "definition")
		if err != nil {
			return nil, err
		}
		if err := validateSearchDefinition(kind, definition); err != nil {
			return nil, err
		}
		id := uuid.NewString()
		records = append(records, must.NotFail(types.NewDocument(
			"_id", catalog.owner+"/"+name, "owner", catalog.owner, "id", id, "name", name, "type", kind, "definition", definition,
		)))
		created.Append(must.NotFail(types.NewDocument("id", id, "name", name)))
	}
	var built []backends.VectorIndexSpec
	committed := false
	defer func() {
		if !committed {
			for _, spec := range built {
				h.cleanupVectorIndex(ctx, catalog, spec)
			}
		}
	}()
	for _, record := range records {
		spec, native, err := catalog.nativeSpec(record)
		if err != nil {
			return nil, err
		}
		if native {
			if err := catalog.createVectorIndex(ctx, spec); err != nil {
				return nil, err
			}
			built = append(built, spec)
		}
	}
	if _, err := catalog.collection.InsertAll(ctx, &backends.InsertAllParams{Docs: records}); err != nil {
		if backends.ErrorCodeIs(err, backends.ErrorCodeInsertDuplicateID) {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrIndexOptionsConflict, "A search index with this name already exists")
		}
		return nil, err
	}
	committed = true
	return documentOpMsg(must.NotFail(types.NewDocument("indexesCreated", created, "ok", float64(1))))
}

// MsgUpdateSearchIndex replaces a local search index definition.
func (h *Handler) MsgUpdateSearchIndex(ctx context.Context, msg *wire.OpMsg) (*wire.OpMsg, error) {
	return h.modifySearchIndex(ctx, msg, false)
}

// MsgDropSearchIndex drops a local search index.
func (h *Handler) MsgDropSearchIndex(ctx context.Context, msg *wire.OpMsg) (*wire.OpMsg, error) {
	return h.modifySearchIndex(ctx, msg, true)
}

func (h *Handler) modifySearchIndex(ctx context.Context, msg *wire.OpMsg, drop bool) (*wire.OpMsg, error) {
	h.searchIndexesMu.Lock()
	defer h.searchIndexesMu.Unlock()
	doc, catalog, err := h.searchIndexCommand(ctx, msg)
	if err != nil {
		return nil, err
	}
	selector, err := parseSearchIndexSelector(doc, true)
	if err != nil {
		return nil, err
	}
	records, err := catalog.read(ctx, selector)
	if err != nil {
		return nil, err
	}
	missing := handlererrors.NewCommandErrorMsg(handlererrors.ErrIndexNotFound, "Search index does not exist")
	if len(records) == 0 {
		return nil, missing
	}
	record := records[0]
	// Older catalog rows have no revision. The public ID is unique to an
	// incarnation, even if a dropped index is recreated with the same name.
	publicID, err := common.GetRequiredParam[string](record, "id")
	if err != nil {
		return nil, err
	}
	revision, err := common.GetOptionalParam(record, "revision", publicID)
	if err != nil {
		return nil, err
	}
	conflict := handlererrors.NewCommandErrorMsg(handlererrors.ErrWriteConflict, "Search index changed concurrently, retry the operation")
	oldSpec, oldNative, err := catalog.nativeSpec(record)
	if err != nil {
		return nil, err
	}
	if drop {
		id := must.NotFail(record.Get("_id"))
		result, err := catalog.collection.DeleteAll(ctx, &backends.DeleteAllParams{SearchIndexRevision: revision, IDs: []any{id}})
		if err != nil {
			return nil, err
		}
		if result.Deleted == 0 {
			return nil, conflict
		}
		if oldNative {
			h.cleanupVectorIndex(ctx, catalog, oldSpec)
		}
	} else {
		kind, err := common.GetOptionalParam(doc, "type", searchIndexType(record))
		if err != nil || kind != searchIndexType(record) {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "Cannot change the search index type")
		}
		definition, err := common.GetRequiredParam[*types.Document](doc, "definition")
		if err != nil {
			return nil, err
		}
		if err := validateSearchDefinition(kind, definition); err != nil {
			return nil, err
		}
		record = record.DeepCopy()
		record.Set("definition", definition)
		record.Set("revision", uuid.NewString())
		newSpec, newNative, err := catalog.nativeSpec(record)
		if err != nil {
			return nil, err
		}
		// An explicit update with the current definition also repairs missing
		// or outdated physical storage. Preserve the public search index ID.
		if newNative {
			// A new physical identity keeps one concurrent cleanup from
			// removing another update's rebuilt index.
			newSpec.ID = uuid.NewString()
			record.Set("nativeId", newSpec.ID)
			if err := catalog.createVectorIndex(ctx, newSpec); err != nil {
				return nil, err
			}
		}
		if !newNative {
			record.Remove("nativeId")
		}
		result, err := catalog.collection.UpdateAll(ctx, &backends.UpdateAllParams{SearchIndexRevision: revision, Docs: []*types.Document{record}})
		if newNative && (err != nil || result.Updated == 0) {
			h.cleanupVectorIndex(ctx, catalog, newSpec)
		}
		if err != nil {
			return nil, err
		}
		if result.Updated == 0 {
			return nil, conflict
		}
		if oldNative {
			h.cleanupVectorIndex(ctx, catalog, oldSpec)
		}
	}
	return documentOpMsg(must.NotFail(types.NewDocument("ok", float64(1))))
}

func listSearchIndexes(ctx context.Context, db backends.Database, name string, spec *types.Document) ([]*types.Document, error) {
	for _, key := range spec.Keys() {
		if key != "name" && key != "id" {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "Unknown $listSearchIndexes option: "+key)
		}
	}
	selector, err := parseSearchIndexSelector(spec, false)
	if err != nil {
		return nil, err
	}
	catalog, err := openSearchIndexCatalog(ctx, db, name)
	if err != nil {
		return nil, err
	}
	records, err := catalog.read(ctx, selector)
	if err != nil {
		return nil, err
	}
	results := make([]*types.Document, 0, len(records))
	for _, record := range records {
		status, ready := "READY", true
		physical, native, err := catalog.nativeSpec(record)
		if err != nil {
			return nil, err
		}
		if native {
			ready = false
			if catalog.native != nil {
				ready, err = catalog.native.VectorIndexReady(ctx, physical)
				if err != nil {
					return nil, err
				}
			}
			if !ready {
				status = "FAILED"
			}
		}
		results = append(results, must.NotFail(types.NewDocument(
			"id", must.NotFail(record.Get("id")), "name", must.NotFail(record.Get("name")),
			"type", searchIndexType(record), "status", status, "queryable", ready,
			"latestDefinition", must.NotFail(record.Get("definition")),
		)))
	}
	return results, nil
}

func bindVectorSearch(ctx context.Context, db backends.Database, name string, search *stages.VectorSearch, candidates *int64) error {
	if search.Index() == "" {
		return nil
	}
	catalog, err := openSearchIndexCatalog(ctx, db, name)
	if err != nil {
		return err
	}
	records, err := catalog.read(ctx, searchIndexSelector{name: search.Index()})
	if err != nil {
		return err
	}
	if len(records) == 0 {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrIndexNotFound, "Search index does not exist: "+search.Index())
	}
	definition, err := common.GetRequiredParam[*types.Document](records[0], "definition")
	if err != nil {
		return err
	}
	index, err := parseVectorIndex(definition)
	if err != nil {
		return err
	}
	if err := search.SetIndex(index.path, index.metric, index.dimensions, index.filterPaths); err != nil {
		return err
	}
	if index.method == "hnsw" && catalog.native != nil {
		spec, _, err := catalog.nativeSpec(records[0])
		if err != nil {
			return err
		}
		search.UseNativeCandidates(func(ctx context.Context, query []float64, count int, visit func(*types.Document) error) error {
			var filter backends.VectorCandidateFilter
			if predicate := search.Filter(); predicate.Len() != 0 {
				filter = func(doc *types.Document) (bool, error) {
					if candidates != nil {
						(*candidates)++
					}
					return common.FilterDocumentContext(ctx, doc, predicate)
				}
			}

			// Filtered candidates were already counted before applying the predicate.
			if candidates != nil && filter == nil {
				next := visit
				visit = func(doc *types.Document) error { (*candidates)++; return next(doc) }
			}
			return catalog.native.VectorCandidates(ctx, spec, query, count, filter, visit)
		})
	}
	return nil
}

func (index vectorIndexDefinition) nativeSpec(owner, id string) backends.VectorIndexSpec {
	return backends.VectorIndexSpec{ID: id, Owner: owner, Path: index.path, Metric: index.metric, Dimensions: int(index.dimensions)}
}

func (c searchIndexCatalog) nativeSpec(record *types.Document) (backends.VectorIndexSpec, bool, error) {
	if searchIndexType(record) == "search" {
		return backends.VectorIndexSpec{}, false, nil
	}
	def, err := common.GetRequiredParam[*types.Document](record, "definition")
	if err != nil {
		return backends.VectorIndexSpec{}, false, err
	}
	index, err := parseVectorIndex(def)
	if err != nil || index.method != "hnsw" {
		return backends.VectorIndexSpec{}, false, err
	}
	id, err := common.GetRequiredParam[string](record, "id")
	if err != nil {
		return backends.VectorIndexSpec{}, false, err
	}
	id, err = common.GetOptionalParam(record, "nativeId", id)
	return index.nativeSpec(c.owner, id), true, err
}

func (c searchIndexCatalog) createVectorIndex(ctx context.Context, spec backends.VectorIndexSpec) error {
	if c.native != nil {
		err := c.native.CreateVectorIndex(ctx, spec)
		if !errors.Is(err, backends.ErrVectorIndexUnsupported) {
			return err
		}
	}
	return handlererrors.NewCommandErrorMsg(handlererrors.ErrNotImplemented, "HNSW indexes require PostgreSQL with pgvector or MariaDB 11.7+ with cosine or euclidean distance")
}

func (h *Handler) cleanupVectorIndex(ctx context.Context, catalog searchIndexCatalog, spec backends.VectorIndexSpec) {
	if catalog.native == nil {
		return
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	// An interrupted catalog write may already have committed. Keep any
	// physical index still referenced by a catalog record.
	records, err := catalog.read(cleanup, searchIndexSelector{})
	if err != nil {
		h.L.WarnContext(cleanup, "Failed to verify native vector index references", "error", err)
		return
	}
	for _, record := range records {
		current, native, err := catalog.nativeSpec(record)
		if err != nil || (native && current == spec) {
			return
		}
	}
	if err := catalog.native.DropVectorIndex(cleanup, spec); err != nil {
		h.L.WarnContext(cleanup, "Failed to clean up the native vector index", "error", err)
	}
}

// Records created before text index support contain only vector definitions.
func searchIndexType(record *types.Document) string {
	if v, _ := record.Get("type"); v == "search" {
		return "search"
	}
	return "vectorSearch"
}

func validateSearchDefinition(kind string, def *types.Document) error {
	if kind == "search" {
		return stages.ValidateTextIndex(def)
	}
	_, err := parseVectorIndex(def)
	return err
}

func textIndexDefinition(ctx context.Context, db backends.Database, name, index string) (*types.Document, error) {
	catalog, err := openSearchIndexCatalog(ctx, db, name)
	if err != nil {
		var command *handlererrors.CommandError
		if index == "default" && errors.As(err, &command) && (command.Code() == handlererrors.ErrNamespaceNotFound || command.Code() == handlererrors.ErrNotImplemented) {
			return nil, nil
		}
		return nil, err
	}
	records, err := catalog.read(ctx, searchIndexSelector{name: index})
	if err != nil {
		return nil, err
	}
	if len(records) == 0 {
		if index == "default" {
			return nil, nil
		}
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "Unknown search index: "+index)
	}
	if searchIndexType(records[0]) != "search" {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "Expected a text search index")
	}
	return common.GetRequiredParam[*types.Document](records[0], "definition")
}
