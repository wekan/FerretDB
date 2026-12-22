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
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"time"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

type aggregateMerge struct {
	db, collection       string
	keys                 []types.Path
	matched, notMatched  string
	pipeline             *types.Array
	let, vars, collation *types.Document
}

func (h *Handler) prepareAggregateMerge(ctx context.Context, dbName string, target any, vars, collation *types.Document) (*aggregateMerge, error) {
	m := &aggregateMerge{matched: "merge", notMatched: "insert", vars: vars, collation: collation}
	keyNames := []string{"_id"}
	if spec, ok := target.(*types.Document); ok {
		target = must.NotFail(spec.Get("into"))
		if on, err := spec.Get("on"); err == nil {
			keys, err := parseExplainMergeKeys(on)
			if err != nil {
				return nil, err
			}
			keyNames = keyNames[:0]
			for key := range keys {
				keyNames = append(keyNames, key)
			}
			slices.Sort(keyNames)
		}
		if mode, err := spec.Get("whenMatched"); err == nil {
			switch mode := mode.(type) {
			case string:
				m.matched = mode
			case *types.Array:
				m.matched, m.pipeline = "pipeline", mode
			}
		}
		if mode, err := spec.Get("whenNotMatched"); err == nil {
			m.notMatched = mode.(string)
		}
		if local, err := spec.Get("let"); err == nil {
			m.let = local.(*types.Document)
		}
	}
	m.db, m.collection = aggregateWriteNamespace(dbName, target)
	for _, name := range keyNames {
		key, err := types.NewPathFromString(name)
		if err != nil {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, err.Error())
		}
		m.keys = append(m.keys, key)
	}
	if _, err := h.mergeDestination(ctx, m); err != nil {
		return nil, err
	}
	return m, nil
}

func (h *Handler) mergeDestination(ctx context.Context, m *aggregateMerge) (backends.Collection, error) {
	db, err := h.b.Database(m.db)
	if err != nil {
		if backends.ErrorCodeIs(err, backends.ErrorCodeDatabaseNameIsInvalid) {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidNamespace, "Invalid $merge target database")
		}
		return nil, err
	}
	coll, err := db.Collection(m.collection)
	if err != nil {
		if backends.ErrorCodeIs(err, backends.ErrorCodeCollectionNameIsInvalid) {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidNamespace, "Invalid $merge target collection")
		}
		return nil, err
	}
	list, err := db.ListCollections(ctx, &backends.ListCollectionsParams{Name: m.collection})
	if err != nil {
		return nil, err
	}
	if len(list.Collections) != 0 && list.Collections[0].TimeSeries != nil {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "$merge cannot write to a time-series collection")
	}
	if len(m.keys) == 1 && m.keys[0].String() == "_id" {
		return coll, nil
	}
	keys := make(map[string]struct{}, len(m.keys))
	for _, key := range m.keys {
		keys[key.String()] = struct{}{}
	}
	indexes, err := coll.ListIndexes(ctx, nil)
	switch {
	case backends.ErrorCodeIs(err, backends.ErrorCodeCollectionDoesNotExist, backends.ErrorCodeDatabaseDoesNotExist):
	case err != nil:
		return nil, err
	default:
		for _, index := range indexes.Indexes {
			if mergeIndexSupportsKeys(index, keys, m.collation) {
				return coll, nil
			}
		}
	}
	return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrMergeUniqueIndexRequired,
		"Cannot find index to verify that join fields will be unique")
}

// writeAggregateMerge finishes reading before starting writes. The destination
// can also occur in the input, including in a foreign subpipeline.
func (h *Handler) writeAggregateMerge(ctx context.Context, m *aggregateMerge, iter types.DocumentsIterator, allowDisk bool) error {
	var next func() (*types.Document, error)
	if allowDisk {
		file, err := os.CreateTemp("", "ferretdb-merge-*.spill")
		if err != nil {
			return err
		}
		defer os.Remove(file.Name())
		defer file.Close()
		writer := bufio.NewWriter(file)
		encoder := json.NewEncoder(writer)
		for {
			_, doc, err := iter.Next()
			if errors.Is(err, iterator.ErrIteratorDone) {
				break
			}
			if err != nil {
				return err
			}
			data, err := sjson.Marshal(doc)
			if err != nil {
				return err
			}
			if err := encoder.Encode(json.RawMessage(data)); err != nil {
				return err
			}
		}
		if err := writer.Flush(); err != nil {
			return err
		}
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			return err
		}
		decoder := json.NewDecoder(file)
		next = func() (*types.Document, error) {
			var raw json.RawMessage
			if err := decoder.Decode(&raw); err != nil {
				return nil, err
			}
			return sjson.Unmarshal(raw)
		}
	} else {
		var docs []*types.Document
		var size int64
		for {
			_, doc, err := iter.Next()
			if errors.Is(err, iterator.ErrIteratorDone) {
				break
			}
			if err != nil {
				return err
			}
			size += bson.DocumentSize(doc)
			if size > 100*1024*1024 {
				return handlererrors.NewCommandErrorMsg(handlererrors.ErrQueryExceededMemoryLimitNoDiskUseAllowed,
					"$merge exceeded its document memory limit and disk use is disabled")
			}
			docs = append(docs, doc.DeepCopy())
		}
		records := iterator.ForSlice(docs)
		defer records.Close()
		next = func() (*types.Document, error) {
			_, doc, err := records.Next()
			if errors.Is(err, iterator.ErrIteratorDone) {
				err = io.EOF
			}
			return doc, err
		}
	}
	iter.Close()

	release, err := h.lockMutation(ctx)
	if err != nil {
		return err
	}
	defer release()
	// A later failure does not roll back preceding merge operations.
	var applied bool
	defer func() {
		if applied {
			h.applied.publish(time.Now())
		}
	}()
	coll, err := h.mergeDestination(ctx, m)
	if err != nil {
		return err
	}
	indexChecks, err := common.LoadIndexChecks(ctx, coll)
	if err != nil {
		return err
	}
	type write struct {
		doc, filter, vars *types.Document
	}
	var batch []write
	var batchBytes int64
	flush := func() error {
		var firstError, missingMatch error
		for _, op := range batch {
			if err := ctx.Err(); err != nil {
				return err
			}
			err := h.mergeDocument(ctx, m, coll, indexChecks, op.doc, op.filter, op.vars)
			if err == nil {
				applied = true
				continue
			}
			var commandErr *handlererrors.CommandError
			if !errors.As(err, &commandErr) || ctx.Err() != nil {
				return err
			}
			switch commandErr.Code() {
			case handlererrors.ErrUnauthorized, handlererrors.ErrNamespaceNotFound, handlererrors.ErrMaxTimeMSExpired:
				return err
			case mergeNoMatchCode:
				if missingMatch == nil {
					missingMatch = err
				}
			default:
				if firstError == nil {
					firstError = err
				}
			}
		}
		if firstError != nil {
			return firstError
		}
		return missingMatch
	}
	// Local merge writes charge only the update and its per-row bindings.
	batchLimit := int64(h.MaxBsonObjectSizeBytes)
	fixedBytes := m.batchUpdateOverhead()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		doc, err := next()
		if errors.Is(err, io.EOF) {
			return flush()
		}
		if err != nil {
			return err
		}
		filter, err := m.filter(doc)
		if err != nil {
			return err
		}
		vars, bindingBytes, err := m.sourceVariables(ctx, doc)
		if err != nil {
			return err
		}
		size := fixedBytes + bindingBytes
		if m.pipeline == nil {
			size += bson.DocumentSize(doc)
		}
		if len(batch) != 0 && (batchBytes+size > batchLimit || len(batch) >= int(maxWriteBatchSize)) {
			if err := flush(); err != nil {
				return err
			}
			clear(batch)
			batch, batchBytes = batch[:0], 0
		}
		batch = append(batch, write{doc: doc, filter: filter, vars: vars})
		batchBytes += size
	}
}

const mergeNoMatchCode = handlererrors.ErrorCode(13113)

// mergeKeyValue traverses embedded documents. Numeric components are field names.
func mergeKeyValue(doc *types.Document, path types.Path) any {
	var value any = doc
	for _, component := range path.Slice() {
		nested, ok := value.(*types.Document)
		if !ok {
			return nil
		}
		value, _ = nested.Get(component)
	}
	return value
}

func (m *aggregateMerge) filter(doc *types.Document) (*types.Document, error) {
	filter := types.MakeDocument(len(m.keys))
	for _, key := range m.keys {
		value := mergeKeyValue(doc, key)
		if value == nil && key.String() == "_id" {
			value = types.NewObjectID()
			doc.Set("_id", value)
		}
		switch value.(type) {
		case *types.Array:
			return nil, handlererrors.NewCommandErrorMsg(51185, "$merge 'on' field is an array: "+key.String())
		case nil, types.NullType, types.UndefinedType:
			return nil, handlererrors.NewCommandErrorMsg(51132, "$merge 'on' field is missing or null: "+key.String())
		}
		filter.Set(key.String(), must.NotFail(types.NewDocument("$eq", value)))
	}

	return filter, nil
}

// batchUpdateOverhead is the part of each local update independent of the
// input document. Pipeline stages use MongoDB's seven-byte array allowance
// per stage plus one additional allowance for the array itself.
func (m *aggregateMerge) batchUpdateOverhead() int64 {
	switch m.matched {
	case "merge", "keepExisting":
		field := "$set"
		if m.matched == "keepExisting" {
			field = "$setOnInsert"
		}
		return int64(5 + 2 + len(field))
	case "pipeline":
		const arrayEntry = 7
		size := int64(arrayEntry)
		for i := range m.pipeline.Len() {
			stage := must.NotFail(m.pipeline.Get(i)).(*types.Document)
			size += arrayEntry + bson.DocumentSize(stage)
		}
		return size
	default:
		return 0
	}
}

// sourceVariables resolves incoming expressions before any write in the batch.
// Only merge-local bindings travel with each update. Command variables are
// available during evaluation but are not part of the per-row BSON size.
func (m *aggregateMerge) sourceVariables(ctx context.Context, doc *types.Document) (*types.Document, int64, error) {
	if m.pipeline == nil {
		return nil, 0, nil
	}
	vars := m.vars.DeepCopy()
	local := types.MakeDocument(1)
	if m.let == nil || m.notMatched == "insert" && !m.let.Has("new") {
		local.Set("new", doc)
	}
	for _, name := range m.let.Keys() {
		expr := must.NotFail(m.let.Get(name))
		bound, err := operators.BindLookupExpressionContext(ctx, expr, m.vars)
		if err != nil {
			return nil, 0, err
		}
		value, err := operators.EvaluateExpressionContext(ctx, bound, doc)
		if err != nil {
			return nil, 0, err
		}
		local.Set(name, value)
	}
	if local.Len() == 0 {
		return vars, 0, nil
	}
	for _, name := range local.Keys() {
		vars.Set(name, must.NotFail(local.Get(name)))
	}
	return vars, bson.DocumentSize(local), nil
}

func (h *Handler) mergeDocument(ctx context.Context, m *aggregateMerge, coll backends.Collection, checks common.IndexChecks, doc, filter, vars *types.Document) error {
	if m.matched != "fail" {
		params := &common.FindAndModifyParams{DB: m.db, Collection: m.collection, Query: filter}
		var pipeline []aggregations.Stage
		switch m.matched {
		case "replace":
			params.Update = doc
		case "merge":
			params.Update = must.NotFail(types.NewDocument("$set", doc))
			params.HasUpdateOperators = true
			if err := common.ValidateUpdateOperators("findAndModify", params.Update); err != nil {
				return err
			}
		case "keepExisting":
			params.Update = must.NotFail(types.NewDocument("$set", types.MakeDocument(0)))
			params.HasUpdateOperators = true
		case "pipeline":
			var err error
			pipeline, err = compileUpdatePipeline(ctx, "findAndModify", m.pipeline, vars)
			if err != nil {
				return err
			}
			check := &mergeCheckKeys{keys: m.keys, original: doc, maxSize: int64(h.MaxBsonObjectSizeBytes)}
			if common.HasReadCollation(ctx) && (len(m.keys) != 1 || m.keys[0].String() != "_id") {
				pipeline = append([]aggregations.Stage{mergeCaptureKeys{check}}, pipeline...)
			}
			pipeline = append(pipeline, check)
		}
		result, err := h.findAndModifyDocument(ctx, params, pipeline, false)
		if err != nil {
			return handleUpdateError(m.db, m.collection, "findAndModify", err)
		}
		if result.modified != 0 || m.notMatched == "discard" {
			return nil
		}
		if m.notMatched == "fail" {
			return handlererrors.NewCommandErrorMsg(mergeNoMatchCode, "$merge could not find a matching document in the target collection")
		}
	}

	if !doc.Has("_id") {
		doc.Set("_id", types.NewObjectID())
	}
	if err := doc.ValidateData(); err != nil {
		var validation *types.ValidationError
		if errors.As(err, &validation) {
			return validationErrToUpdateErr("findAndModify", validation)
		}
		return err
	}
	if bson.DocumentSize(doc) > int64(h.MaxBsonObjectSizeBytes) {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrBSONObjectTooLarge, "$merge document exceeds maximum BSON size")
	}
	if code, err := checks.ValidateWrite(ctx, doc, nil); err != nil {
		return handlererrors.NewCommandError(code, err)
	}
	_, err := coll.InsertAll(ctx, &backends.InsertAllParams{Recheck: checks.RecheckValidation(nil), Docs: []*types.Document{doc}})
	return handleUpdateError(m.db, m.collection, "findAndModify", err)
}

// A collated match can have a different spelling from the incoming key.
// Snapshot the target before the single-document update pipeline runs.
type mergeCaptureKeys struct{ check *mergeCheckKeys }

func (capture mergeCaptureKeys) Process(_ context.Context, iter types.DocumentsIterator, closer *iterator.MultiCloser) (types.DocumentsIterator, error) {
	out := iterator.ForFunc(func() (struct{}, *types.Document, error) {
		key, doc, err := iter.Next()
		if err == nil {
			capture.check.original = doc.DeepCopy()
		}
		return key, doc, err
	})
	closer.Add(out)
	return out, nil
}

// mergeCheckKeys validates the result of a whenMatched pipeline before it is written.
type mergeCheckKeys struct {
	keys     []types.Path
	original *types.Document
	maxSize  int64
}

func (check *mergeCheckKeys) Process(_ context.Context, iter types.DocumentsIterator, closer *iterator.MultiCloser) (types.DocumentsIterator, error) {
	out := iterator.ForFunc(func() (struct{}, *types.Document, error) {
		key, doc, err := iter.Next()
		if err != nil {
			return key, nil, err
		}
		for _, path := range check.keys {
			if path.String() == "_id" {
				continue // The update pipeline preserves and validates _id.
			}
			value := mergeKeyValue(doc, path)
			if value == nil || types.Compare(value, mergeKeyValue(check.original, path)) != types.Equal {
				return key, nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrImmutableField,
					"$merge update pipeline would modify an 'on' field: "+path.String())
			}
		}
		if bson.DocumentSize(doc) > check.maxSize {
			return key, nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrBSONObjectTooLarge, "$merge document exceeds maximum BSON size")
		}
		return key, doc, nil
	})
	closer.Add(out)
	return out, nil
}
