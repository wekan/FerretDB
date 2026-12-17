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
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"

	"github.com/FerretDB/wire"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// MsgCreateIndexes implements `createIndexes` command.
//
// The passed context is canceled when the client connection is closed.
func (h *Handler) MsgCreateIndexes(connCtx context.Context, msg *wire.OpMsg) (*wire.OpMsg, error) {
	document, err := opMsgDocument(msg)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}
	connCtx, err = h.prepareWriteConcern(connCtx, document)
	if err != nil {
		return nil, err
	}

	command := document.Command()

	dbName, err := common.GetRequiredParam[string](document, "$db")
	if err != nil {
		return nil, err
	}

	collection, err := common.GetRequiredParam[string](document, command)
	if err != nil {
		return nil, err
	}

	db, err := h.b.Database(dbName)
	if err != nil {
		if backends.ErrorCodeIs(err, backends.ErrorCodeDatabaseNameIsInvalid) {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrInvalidNamespace,
				fmt.Sprintf("Invalid namespace specified '%s.%s'", dbName, collection),
				command,
			)
		}

		return nil, lazyerrors.Error(err)
	}

	c, err := db.Collection(collection)
	if err != nil {
		if backends.ErrorCodeIs(err, backends.ErrorCodeCollectionNameIsInvalid) {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrInvalidNamespace,
				fmt.Sprintf("Invalid namespace specified '%s.%s'", dbName, collection),
				command,
			)
		}

		return nil, lazyerrors.Error(err)
	}

	v, _ := document.Get("indexes")
	if v == nil {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrMissingField,
			"BSON field 'createIndexes.indexes' is missing but a required field",
			document.Command(),
		)
	}

	idxArr, ok := v.(*types.Array)
	if !ok {
		if _, ok = v.(types.NullType); ok {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrIndexesWrongType,
				"invalid parameter: expected an object (indexes)",
				document.Command(),
			)
		}

		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrTypeMismatch,
			fmt.Sprintf(
				"BSON field 'createIndexes.indexes' is the wrong type '%s', expected type 'array'",
				handlerparams.AliasFromType(v),
			),
			document.Command(),
		)
	}

	if idxArr.Len() == 0 {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrBadValue,
			"Must specify at least one index to create",
			document.Command(),
		)
	}

	toCreate, err := processIndexesArray(command, idxArr)
	if err != nil {
		return nil, err
	}

	for i := range toCreate {
		index := &toCreate[i]
		if err := validateSpatialIndexKey(index.Key, command); err != nil {
			return nil, err
		}
		if index.Sparse {
			switch {
			case formatIndexKey(index.Key) == "_id: 1":
				return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrInvalidIndexSpecificationOption,
					"The field 'sparse' is not valid for an _id index specification", command)
			case index.PartialFilterExpression != nil:
				return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrCannotCreateIndex,
					"Cannot mix partialFilterExpression and sparse options", command)
			case slices.ContainsFunc(index.Key, func(key backends.IndexKeyPair) bool { return key.Sphere2D || key.Plane2D }):
				// Geospatial keys determine index membership independently of sparse.
			case !backends.SupportsSparseIndexes(c):
				// Preserve legacy index creation on backends without sparse keys.
				index.Sparse = false
			case index.Collation != nil || index.ExpireAfterSeconds != nil ||
				slices.ContainsFunc(index.Key, func(key backends.IndexKeyPair) bool {
					return key.Text
				}):
				return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrNotImplemented,
					"Sparse indexes require ordinary B-tree keys without collation or expiration", command)
			}
		}
		if index.Collation != nil {
			if formatIndexKey(index.Key) == "_id: 1" {
				return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue,
					"The _id index must use the collection's default collation", command)
			}
			if slices.ContainsFunc(index.Key, func(key backends.IndexKeyPair) bool { return key.Text || key.Plane2D }) {
				return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrCannotCreateIndex,
					"Text and 2d indexes only support simple binary collation", command)
			}
		}
		if !slices.ContainsFunc(index.Key, func(key backends.IndexKeyPair) bool { return key.Hashed }) {
			continue
		}
		if index.Unique {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrCannotCreateIndex,
				"Hashed indexes cannot be unique", command)
		}
		var hashedKeys int
		for _, key := range index.Key {
			if key.Text || key.Plane2D || key.Sphere2D {
				return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrCannotCreateIndex,
					"Hashed indexes cannot contain text or geospatial keys", command)
			}
			if key.Hashed {
				hashedKeys++
			}
		}
		if hashedKeys != 1 {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrCannotCreateIndex,
				"An index may contain only one hashed key", command)
		}
		if !backends.SupportsHashedIndexes(c) || index.Collation != nil ||
			index.PartialFilterExpression != nil || index.ExpireAfterSeconds != nil {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrNotImplemented,
				"Hashed indexes without collation, partial filters or expiration require a supported backend", command)
		}
	}

	var createCollection bool
	beforeCreate, err := c.ListIndexes(connCtx, new(backends.ListIndexesParams))
	if err != nil {
		switch {
		case backends.ErrorCodeIs(err, backends.ErrorCodeCollectionDoesNotExist):
			// If the namespace doesn't exist, we just don't need to compare new indexes with existing ones,
			// the namespace will be created when indexes are created.
			beforeCreate = &backends.ListIndexesResult{
				Indexes: []backends.IndexInfo{},
			}
			createCollection = true

		default:
			return nil, lazyerrors.Error(err)
		}
	}

	numIndexesBefore := len(beforeCreate.Indexes)

	// for compatibility
	if numIndexesBefore == 0 {
		numIndexesBefore = 1
	}

	if toCreate, err = validateIndexesForCreation(command, beforeCreate.Indexes, toCreate); err != nil {
		return nil, err
	}

	if !createCollection {
		if err := common.ValidateIndexDocuments(connCtx, c, toCreate); err != nil {
			return nil, err
		}
	}

	_, err = c.CreateIndexes(connCtx, &backends.CreateIndexesParams{Indexes: toCreate})
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	resp := new(types.Document)

	resp.Set("numIndexesBefore", int32(numIndexesBefore))
	resp.Set("numIndexesAfter", int32(numIndexesBefore+len(toCreate)))

	if len(toCreate) > 0 {
		resp.Set("createdCollectionAutomatically", createCollection)
	} else {
		resp.Set("note", "all indexes already exist")
	}

	resp.Set("ok", float64(1))

	return h.operationReply(connCtx, document,
		resp,
	)
}

// processIndexesArray processes the given array of indexes and returns a slice of backends.IndexInfo elements.
func processIndexesArray(command string, indexesArray *types.Array) ([]backends.IndexInfo, error) {
	iter := indexesArray.Iterator()
	defer iter.Close()

	res := make([]backends.IndexInfo, indexesArray.Len())

	for {
		var key, val any
		key, val, err := iter.Next()

		switch {
		case err == nil:
			// do nothing
		case errors.Is(err, iterator.ErrIteratorDone):
			return res, nil
		default:
			return nil, lazyerrors.Error(err)
		}

		indexDoc, ok := val.(*types.Document)
		if !ok {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrTypeMismatch,
				fmt.Sprintf(
					"BSON field 'createIndexes.indexes.%d' is the wrong type '%s', expected type 'object'",
					key,
					handlerparams.AliasFromType(val),
				),
				command,
			)
		}

		indexInfo, err := processIndex(command, indexDoc)
		if err != nil {
			return nil, err
		}

		res[key.(int)] = *indexInfo
	}
}

// processIndex processes the given index document and returns backends.IndexInfo.
func processIndex(command string, indexDoc *types.Document) (*backends.IndexInfo, error) {
	var index backends.IndexInfo

	iter := indexDoc.Iterator()
	defer iter.Close()

	var hasValue bool

	for {
		opt, _, err := iter.Next()

		switch {
		case err == nil:
			// do nothing
		case errors.Is(err, iterator.ErrIteratorDone):
			if !hasValue {
				return nil, handlererrors.NewCommandErrorMsgWithArgument(
					handlererrors.ErrFailedToParse,
					fmt.Sprintf(
						"Error in specification {} :: caused by :: "+
							"The 'key' field is a required property of an index specification",
					),
					command,
				)
			}

			planar, err := processPlane2DOptions(command, indexDoc, index.Key)
			if err != nil {
				return nil, err
			}
			index.Plane2DOptions = planar
			if slices.ContainsFunc(index.Key, func(k backends.IndexKeyPair) bool { return k.Sphere2D }) {
				levels, err := parseSphereLevels(indexDoc, index.Sphere2DIndexVersion)
				if err != nil {
					return nil, err
				}
				index.SphereLevels = levels
			}
			if err := validateTextIndexSpec(command, indexDoc, index); err != nil {
				return nil, err
			}
			if sparse, _ := indexDoc.Get("sparse"); sparse == true &&
				slices.ContainsFunc(index.Key, func(key backends.IndexKeyPair) bool { return key.Hashed }) {
				return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrNotImplemented,
					"Sparse hashed indexes are not supported", command)
			}
			return &index, nil
		default:
			return nil, lazyerrors.Error(err)
		}

		hasValue = true

		// Process required param "key"
		var keyDoc *types.Document

		keyDoc, err = common.GetRequiredParam[*types.Document](indexDoc, "key")
		if err != nil {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrTypeMismatch,
				"'key' option must be specified as an object",
				"createIndexes",
			)
		}

		if keyDoc.Len() == 0 {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrCannotCreateIndex,
				"Must specify at least one field for the index key",
				"createIndexes",
			)
		}

		// Special case: if keyDocs consists of a {"_id": -1} only, an error should be returned.
		if keyDoc.Len() == 1 {
			var val any
			var order int64

			if val, err = keyDoc.Get("_id"); err == nil {
				if order, err = handlerparams.GetWholeNumberParam(val); err == nil && order == -1 {
					return nil, handlererrors.NewCommandErrorMsgWithArgument(
						handlererrors.ErrBadValue,
						"The field 'key' for an _id index must be {_id: 1}, but got { _id: -1 }",
						"createIndexes",
					)
				}
			}
		}

		index.Key, err = processIndexKey(command, keyDoc)
		if err != nil {
			return nil, err
		}

		v, _ := indexDoc.Get("name")
		if v == nil {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrFailedToParse,
				fmt.Sprintf(
					"Error in specification { key: %s } :: caused by :: "+
						"The 'name' field is a required property of an index specification",
					types.FormatAnyValue(keyDoc),
				),
				"createIndexes",
			)
		}

		var ok bool
		index.Name, ok = v.(string)

		if !ok {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrTypeMismatch,
				"'name' option must be specified as a string",
				"createIndexes",
			)
		}

		switch opt {
		case "key", "name":
			// already processed, do nothing

		case "unique":
			v := must.NotFail(indexDoc.Get("unique"))

			unique, ok := v.(bool)
			if !ok {
				return nil, handlererrors.NewCommandErrorMsgWithArgument(
					handlererrors.ErrTypeMismatch,
					fmt.Sprintf(
						"Error in specification { key: %s, name: %q, unique: %s } "+
							":: caused by :: "+
							"The field 'unique' has value unique: %[3]s, which is not convertible to bool",
						types.FormatAnyValue(must.NotFail(indexDoc.Get("key"))),
						index.Name, types.FormatAnyValue(v),
					),
					command,
				)
			}

			if len(index.Key) == 1 && index.Key[0].Field == "_id" {
				return nil, handlererrors.NewCommandErrorMsgWithArgument(
					handlererrors.ErrInvalidIndexSpecificationOption,
					fmt.Sprintf("The field 'unique' is not valid for an _id index specification. "+
						"Specification: { key: %s, name: %q, unique: true, v: 2 }",
						types.FormatAnyValue(must.NotFail(indexDoc.Get("key"))), index.Name,
					),
					command,
				)
			}

			if unique {
				index.Unique = true
			}

		case "background", "ns":
			// Ignore deprecated options. MongoDB 3.x index metadata contains the
			// namespace in `ns`; mongorestore forwards it in createIndexes when
			// restoring that metadata into a newer server.

		case "sparse":
			index.Sparse, _ = must.NotFail(indexDoc.Get("sparse")).(bool)

		case "expireAfterSeconds":
			v := must.NotFail(indexDoc.Get("expireAfterSeconds"))

			seconds, err := handlerparams.GetWholeNumberParam(v)
			if err != nil {
				return nil, handlererrors.NewCommandErrorMsgWithArgument(
					handlererrors.ErrTypeMismatch,
					fmt.Sprintf(
						"Error in specification { key: %s, name: %q, expireAfterSeconds: %s } "+
							":: caused by :: expireAfterSeconds must be a number",
						types.FormatAnyValue(must.NotFail(indexDoc.Get("key"))),
						index.Name, types.FormatAnyValue(v),
					),
					command,
				)
			}

			if seconds < 0 {
				return nil, handlererrors.NewCommandErrorMsgWithArgument(
					handlererrors.ErrBadValue,
					fmt.Sprintf("Expiration time '%d' must be greater than or equal to 0", seconds),
					command,
				)
			}

			if seconds > math.MaxInt32 {
				return nil, handlererrors.NewCommandErrorMsgWithArgument(
					handlererrors.ErrBadValue,
					fmt.Sprintf("Expiration time '%d' must be between 0 and %d seconds", seconds, math.MaxInt32),
					command,
				)
			}

			if len(index.Key) != 1 {
				return nil, handlererrors.NewCommandErrorMsgWithArgument(
					handlererrors.ErrCannotCreateIndex,
					"TTL indexes are single-field indexes, compound indexes do not support TTL",
					command,
				)
			}

			s := int32(seconds)
			index.ExpireAfterSeconds = &s

		case "weights":
			// Text index option: a document mapping indexed fields to their weight.
			// Stored so the index round-trips through listIndexes.
			if index.TextOptions == nil {
				index.TextOptions = new(backends.TextIndexOptions)
			}

			v := must.NotFail(indexDoc.Get("weights"))

			weightsDoc, ok := v.(*types.Document)
			if !ok {
				return nil, handlererrors.NewCommandErrorMsgWithArgument(
					handlererrors.ErrTypeMismatch,
					"'weights' option must be specified as an object",
					command,
				)
			}

			weights := make(map[string]int32, weightsDoc.Len())

			for _, wField := range weightsDoc.Keys() {
				wVal := must.NotFail(weightsDoc.Get(wField))

				w, err := handlerparams.GetWholeNumberParam(wVal)
				if err != nil {
					return nil, handlererrors.NewCommandErrorMsgWithArgument(
						handlererrors.ErrTypeMismatch,
						fmt.Sprintf("Index weight for field %q must be a number", wField),
						command,
					)
				}

				if w <= 0 || w >= 100000 {
					return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrCannotCreateIndex,
						fmt.Sprintf("Text index weight for %q must be between 1 and 99999", wField), command)
				}
				weights[wField] = int32(w)
			}

			index.TextOptions.Weights = weights

		case "default_language":
			if index.TextOptions == nil {
				index.TextOptions = new(backends.TextIndexOptions)
			}

			v := must.NotFail(indexDoc.Get("default_language"))

			lang, ok := v.(string)
			if !ok {
				return nil, handlererrors.NewCommandErrorMsgWithArgument(
					handlererrors.ErrTypeMismatch,
					"'default_language' option must be specified as a string",
					command,
				)
			}

			index.TextOptions.DefaultLanguage = lang

		case "language_override":
			if index.TextOptions == nil {
				index.TextOptions = new(backends.TextIndexOptions)
			}

			v := must.NotFail(indexDoc.Get("language_override"))

			lang, ok := v.(string)
			if !ok {
				return nil, handlererrors.NewCommandErrorMsgWithArgument(
					handlererrors.ErrTypeMismatch,
					"'language_override' option must be specified as a string",
					command,
				)
			}

			index.TextOptions.LanguageOverride = lang

		case "textIndexVersion":
			if index.TextOptions == nil {
				index.TextOptions = new(backends.TextIndexOptions)
			}

			v := must.NotFail(indexDoc.Get("textIndexVersion"))

			version, err := handlerparams.GetWholeNumberParam(v)
			if err != nil {
				return nil, handlererrors.NewCommandErrorMsgWithArgument(
					handlererrors.ErrTypeMismatch,
					"'textIndexVersion' option must be specified as a number",
					command,
				)
			}

			if version < 1 || version > 3 {
				return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrCannotCreateIndex,
					"Text index version must be 1, 2, or 3", command)
			}
			index.TextOptions.TextIndexVersion = int32(version)

		case "hidden":
			// Stored and reported through listIndexes, but the query planner does not
			// hide the index.
			v := must.NotFail(indexDoc.Get("hidden"))

			hidden, ok := v.(bool)
			if !ok {
				return nil, handlererrors.NewCommandErrorMsgWithArgument(
					handlererrors.ErrTypeMismatch,
					"'hidden' option must be specified as a boolean",
					command,
				)
			}

			index.Hidden = hidden

		case "collation":
			v := must.NotFail(indexDoc.Get("collation"))
			collation, ok := v.(*types.Document)
			if !ok {
				return nil, handlererrors.NewCommandErrorMsgWithArgument(
					handlererrors.ErrTypeMismatch,
					"'collation' option must be specified as an object",
					command,
				)
			}
			if collation.Len() == 0 {
				return nil, handlererrors.NewCommandErrorMsgWithArgument(
					handlererrors.ErrBadValue, "'collation' cannot be empty", command)
			}
			// Binary collation uses the existing index ordering and is omitted
			// from listIndexes. Preserve locale metadata for merge explain.
			var err error
			index.Collation, err = parseCollationValue(command, collation)
			if err != nil {
				return nil, err
			}

		case "partialFilterExpression":
			// The raw partial filter document is stored and reported through listIndexes,
			// but FerretDB does not restrict the index to matching documents.
			v := must.NotFail(indexDoc.Get("partialFilterExpression"))

			filter, ok := v.(*types.Document)
			if !ok {
				return nil, handlererrors.NewCommandErrorMsgWithArgument(
					handlererrors.ErrTypeMismatch,
					"'partialFilterExpression' option must be specified as an object",
					command,
				)
			}

			index.PartialFilterExpression = filter

		case "2dsphereIndexVersion":
			if !slices.ContainsFunc(index.Key, func(key backends.IndexKeyPair) bool { return key.Sphere2D }) {
				continue
			}
			index.Sphere2DIndexVersion, err = parseSphereIndexVersion(must.NotFail(indexDoc.Get(opt)), command)
			if err != nil {
				return nil, err
			}

		case "maxCellsInCovering":
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidIndexSpecificationOption, "The field 'maxCellsInCovering' is not valid for an index specification")
		case "bits", "min", "max", "coarsestIndexedLevel", "finestIndexedLevel":
			// Validated together after reading the index key.
		case "storageEngine", "bucketSize", "wildcardProjection":
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrNotImplemented,
				fmt.Sprintf("Index option %q is not implemented yet", opt),
				command,
			)

		default:
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrBadValue,
				fmt.Sprintf("Index option %q is unknown", opt),
				command,
			)
		}
	}
}

func parseSphereLevels(doc *types.Document, version int32) (backends.SphereLevels, error) {
	var levels backends.SphereLevels
	for _, field := range []string{"coarsestIndexedLevel", "finestIndexedLevel"} {
		v, err := doc.Get(field)
		if err != nil {
			continue
		}
		n, ok := common.GeoNumber(v)
		if !ok {
			return levels, handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch, "The field '"+field+"' must be a number")
		}
		if n != math.Trunc(n) || n < math.MinInt64 || n >= 1<<63 {
			return levels, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, field+" must be exactly representable as a 64-bit integer")
		}
		level := int32(max(-1, min(n, 31)))
		if field == "coarsestIndexedLevel" {
			levels.Coarsest, levels.HasCoarsest = level, true
		} else {
			levels.Finest, levels.HasFinest = level, true
		}
	}
	lo, hi := levels.Resolve(version)
	switch {
	case lo < 0:
		return levels, handlererrors.NewCommandErrorMsg(16747, "coarsestIndexedLevel must be >= 0")
	case hi > 30:
		return levels, handlererrors.NewCommandErrorMsg(16748, "finestIndexedLevel must be <= 30")
	case lo > hi:
		return levels, handlererrors.NewCommandErrorMsg(16749, "finestIndexedLevel must be >= coarsestIndexedLevel")
	}
	return levels, nil
}

func processPlane2DOptions(command string, spec *types.Document, keys []backends.IndexKeyPair) (backends.Plane2DOptions, error) {
	var options backends.Plane2DOptions
	if !spec.Has("bits") && !spec.Has("min") && !spec.Has("max") {
		return options, nil
	}
	if !slices.ContainsFunc(keys, func(key backends.IndexKeyPair) bool { return key.Plane2D }) {
		return options, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrInvalidIndexSpecificationOption,
			"bits, min and max require a 2d index", command)
	}
	options = options.WithDefaults()
	if value, err := spec.Get("bits"); err == nil {
		bits, ok := common.GeoNumber(value)
		if !ok {
			return options, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrTypeMismatch,
				"2d index bits must be a number", command)
		}
		bits = math.Trunc(bits)
		if !(bits >= 1 && bits <= 32) {
			return options, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrInvalidOptions,
				"2d index bits must be from 1 to 32", command)
		}
		options.Bits = int32(bits)
	}
	for _, bound := range []struct {
		key    string
		target *float64
	}{{"min", &options.Min}, {"max", &options.Max}} {
		value, err := spec.Get(bound.key)
		if err != nil {
			continue
		}
		number, ok := common.GeoNumber(value)
		if !ok {
			return options, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrTypeMismatch,
				"2d index "+bound.key+" must be a number", command)
		}
		*bound.target = number
		if math.IsInf(*bound.target, 0) || math.IsNaN(*bound.target) {
			return options, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue,
				"2d index "+bound.key+" must be finite", command)
		}
	}
	if options.Min >= options.Max || math.IsInf(options.Max-options.Min, 0) {
		return options, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrInvalidOptions,
			"2d index min must be less than max and define a finite range", command)
	}
	return options, nil
}

func parseSphereIndexVersion(value any, command string) (int32, error) {
	const unsupported = "unsupported geo index version; only versions 1, 2, and 3 are supported"
	const fractional = "2dsphereIndexVersion must be exactly representable as a 64-bit integer"
	number, ok := common.GeoNumber(value)
	if !ok {
		return 0, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrTypeMismatch,
			"The field '2dsphereIndexVersion' must be a number", command)
	}
	if !(number >= 1 && number < 4) {
		return 0, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrCannotCreateIndex, unsupported, command)
	}
	if number != math.Trunc(number) {
		return 0, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue, fractional, command)
	}
	return int32(number), nil
}

// processIndexKey processes the document containing the index key (set of "field-order" pairs).
func processIndexKey(command string, keyDoc *types.Document) ([]backends.IndexKeyPair, error) {
	res := make([]backends.IndexKeyPair, 0, keyDoc.Len())

	keyIter := keyDoc.Iterator()
	defer keyIter.Close()

	duplicateChecker := make(map[string]struct{}, keyDoc.Len())

	for {
		field, order, err := keyIter.Next()

		switch {
		case err == nil:
			// do nothing
		case errors.Is(err, iterator.ErrIteratorDone):
			return res, nil
		default:
			return nil, lazyerrors.Error(err)
		}

		if _, ok := duplicateChecker[field]; ok {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrBadValue,
				fmt.Sprintf(
					"Error in specification %s, the field %q appears multiple times",
					types.FormatAnyValue(keyDoc), field,
				),
				command,
			)
		}

		duplicateChecker[field] = struct{}{}

		// Text indexes use the string value "text" instead of a numeric direction.
		if s, ok := order.(string); ok && s == "text" {
			res = append(res, backends.IndexKeyPair{
				Field: field,
				Text:  true,
			})

			continue
		}

		if order == "hashed" {
			res = append(res, backends.IndexKeyPair{Field: field, Hashed: true})
			continue
		}

		// 2dsphere indexes use the string value "2dsphere" instead of a numeric direction.
		// Both geospatial key types are recorded for aggregation index selection.
		if s, ok := order.(string); ok && (s == "2dsphere" || s == "2d") {
			res = append(res, backends.IndexKeyPair{
				Field:    field,
				Sphere2D: s == "2dsphere",
				Plane2D:  s == "2d",
			})

			continue
		}

		var orderParam int64

		if orderParam, err = handlerparams.GetWholeNumberParam(order); err != nil {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrIndexNotFound,
				fmt.Sprintf("can't find index with key: { %s: %q }", field, order),
				command,
			)
		}

		var descending bool

		switch orderParam {
		case 1:
			descending = false
		case -1:
			descending = true
		default:
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrNotImplemented,
				fmt.Sprintf("Index key value %d is not implemented yet", orderParam),
				command,
			)
		}

		res = append(res, backends.IndexKeyPair{
			Field:      field,
			Descending: descending,
		})
	}
}

func validateTextIndexSpec(command string, spec *types.Document, index backends.IndexInfo) error {
	if !hasTextIndexKey(index) {
		return nil
	}
	if index.TextOptions != nil && index.TextOptions.TextIndexVersion == 1 {
		return nil
	}
	var textStarted, textEnded bool
	for _, key := range index.Key {
		if key.Text {
			if textEnded {
				return handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrCannotCreateIndex,
					"Text fields in a compound index must be adjacent", command)
			}
			textStarted = true
		} else if textStarted {
			textEnded = true
		}
	}
	if spec.Has("default_language") && !common.SupportsTextIndexLanguage(index.TextOptions.DefaultLanguage, index.TextOptions.TextIndexVersion) {
		return handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrCannotCreateIndex,
			"Unsupported default language for text index", command)
	}
	if spec.Has("language_override") {
		override := index.TextOptions.LanguageOverride
		if override == "" || strings.HasPrefix(override, "$") || strings.ContainsRune(override, '.') {
			return handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrCannotCreateIndex,
				"Text index language_override must be a nonempty field name without dots or a leading dollar sign", command)
		}
	}
	for field := range index.TextIndexWeights() {
		if field == "$**" {
			continue
		}
		for _, part := range strings.Split(field, ".") {
			if part == "" || strings.HasPrefix(part, "$") {
				return handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrCannotCreateIndex,
					"Text index weights cannot refer to an empty field or a field starting with a dollar sign", command)
			}
		}
	}
	return nil
}

func validateSpatialIndexKey(keys []backends.IndexKeyPair, command string) error {
	var planar int
	var sphere, otherSpecial bool
	for _, key := range keys {
		if key.Plane2D {
			planar++
		}
		sphere = sphere || key.Sphere2D
		otherSpecial = otherSpecial || key.Text || key.Hashed
	}
	switch {
	case planar > 0 && sphere || (planar > 0 || sphere) && otherSpecial:
		return handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrCannotCreateIndex,
			"Cannot use more than one index plugin for a single index", command)
	case planar > 1:
		return handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrorCode(16800),
			"Cannot have two geo fields in a 2d index", command)
	case planar == 1 && !keys[0].Plane2D:
		return handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrorCode(16801),
			"2d has to be first in index", command)
	default:
		return nil
	}
}

// formatIndexKey formats the given index key to a string.
func formatIndexKey(key []backends.IndexKeyPair) string {
	res := make([]string, len(key))

	for i, pair := range key {
		order := "1"
		switch {
		case pair.Hashed:
			order = "hashed"
		case pair.Sphere2D:
			order = "2dsphere"
		case pair.Plane2D:
			order = "2d"
		case pair.Descending:
			order = "-1"
		}

		res[i] = pair.Field + ": " + order
	}

	return strings.Join(res, ", ")
}

func hasTextIndexKey(index backends.IndexInfo) bool {
	return slices.ContainsFunc(index.Key, func(key backends.IndexKeyPair) bool { return key.Text })
}

// indexConflictKey represents the text keys as one position in a compound index.
func indexConflictKey(index backends.IndexInfo) string {
	keys := make([]backends.IndexKeyPair, 0, len(index.Key))
	text := false
	for _, key := range index.Key {
		if !key.Text {
			keys = append(keys, key)
		} else if !text {
			keys = append(keys, backends.IndexKeyPair{Field: "$text", Text: true})
			text = true
		}
	}
	return formatIndexKey(keys)
}

func textIndexOptionsEqual(a, b backends.IndexInfo) bool {
	normalize := func(index backends.IndexInfo) (string, string, int32, map[string]int32) {
		language, override, version := "english", "language", int32(3)

		if opts := index.TextOptions; opts != nil {
			if opts.DefaultLanguage != "" {
				language = opts.DefaultLanguage
			}
			if opts.LanguageOverride != "" {
				override = opts.LanguageOverride
			}
			if opts.TextIndexVersion != 0 {
				version = opts.TextIndexVersion
			}
		}
		return language, override, version, index.TextIndexWeights()
	}
	al, ao, av, aw := normalize(a)
	bl, bo, bv, bw := normalize(b)
	return al == bl && ao == bo && av == bv && maps.Equal(aw, bw)
}

// validateIndexesForCreation validates the given list of indexes to create against the existing ones.
// It filters out duplicate indexes and returns a slice of indexes to create.
// It returns an error if at least one provided index has an invalid specification.
func validateIndexesForCreation(command string, existing, toCreate []backends.IndexInfo) ([]backends.IndexInfo, error) {
	filteredToCreate := make([]backends.IndexInfo, 0, len(toCreate))
	hasText := slices.ContainsFunc(existing, hasTextIndexKey)

	for i, newIdx := range toCreate {
		newKey := indexConflictKey(newIdx)
		newText := hasTextIndexKey(newIdx)

		if newIdx.Name == "" {
			msg := fmt.Sprintf(
				"Error in specification { key: { %s }, name: %q, v: 2 } :: caused by :: index name cannot be empty",
				newKey, newIdx.Name,
			)

			return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrCannotCreateIndex, msg, command)
		}

		if newIdx.Name == backends.DefaultIndexName && newKey != "_id: 1" {
			msg := fmt.Sprintf(
				"The index name '_id_' is reserved for the _id index, which must have key pattern {_id: 1},"+
					" found key: { %s }",
				newKey,
			)

			return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue, msg, command)
		}

		// Iterate backwards to check if the current index is a duplicate of any other index provided in the list earlier.
		for j := i - 1; j >= 0; j-- {
			otherKey := indexConflictKey(toCreate[j])
			otherName := toCreate[j].Name
			sameCollation := indexCollationsEqual(newIdx.Collation, toCreate[j].Collation)

			if newText && newIdx.Name == toCreate[j].Name && newKey == otherKey && sameCollation &&
				!textIndexOptionsEqual(newIdx, toCreate[j]) {
				return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrIndexOptionsConflict,
					"An index with this name exists with different text options", command)
			}

			if otherName == newIdx.Name && otherKey == newKey && sameCollation {
				msg := fmt.Sprintf("Identical index already exists: %s", otherName)

				return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrIndexAlreadyExists, msg, command)
			}

			if newIdx.Name == otherName {
				msg := fmt.Sprintf(
					"An existing index has the same name as the requested index."+
						" When index names are not specified, they are auto generated and can cause conflicts."+
						" Please refer to our documentation. Requested index: { key: { %s }, name: %q },"+
						" existing index: { key: { %s }, name: %q }",
					newKey, newIdx.Name, otherKey, otherName,
				)

				return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrIndexKeySpecsConflict, msg, command)
			}

			if newKey == otherKey && sameCollation && newIdx.Sparse == toCreate[j].Sparse &&
				(!newIdx.Sparse || newIdx.Unique == toCreate[j].Unique) {
				msg := fmt.Sprintf(
					"Index already exists with a different name: %s", otherName,
				)

				return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrIndexOptionsConflict, msg, command)
			}
		}

		alreadyExists := false
		// Check for conflicts with existing indexes.
		for _, existingIdx := range existing {
			existingKey := indexConflictKey(existingIdx)
			sameCollation := indexCollationsEqual(newIdx.Collation, existingIdx.Collation)

			if newText && newIdx.Name == existingIdx.Name && newKey == existingKey && sameCollation &&
				!textIndexOptionsEqual(newIdx, existingIdx) {
				return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrIndexOptionsConflict,
					"An index with this name exists with different text options", command)
			}

			if newIdx.Name == existingIdx.Name && newKey == existingKey && sameCollation &&
				newIdx.Plane2DOptions.WithDefaults() != existingIdx.Plane2DOptions.WithDefaults() {
				return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrIndexOptionsConflict,
					"An index with this name exists with different 2d options", command)
			}

			if newIdx.Name == existingIdx.Name && newKey == existingKey && sameCollation && (newIdx.Sparse != existingIdx.Sparse || newIdx.Sparse && newIdx.Unique != existingIdx.Unique) {
				return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrIndexOptionsConflict,
					"An index with this name exists with different sparse or unique options", command)
			}

			if (newIdx.Name == existingIdx.Name && newKey == existingKey && sameCollation) || newKey == "_id: 1" {
				// Fully identical indexes are ignored, no need to attempt to create them.
				alreadyExists = true
				break
			}

			if newIdx.Name == existingIdx.Name {
				msg := fmt.Sprintf(
					"An existing index has the same name as the requested index."+
						" When index names are not specified, they are auto generated and can cause conflicts."+
						" Please refer to our documentation. Requested index: { key: { %s }, name: %q },"+
						" existing index: { key: { %s }, name: %q }",
					newKey, newIdx.Name, existingKey, existingIdx.Name,
				)

				return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrIndexKeySpecsConflict, msg, command)
			}

			if newKey == existingKey && sameCollation && newIdx.Sparse == existingIdx.Sparse &&
				(!newIdx.Sparse || newIdx.Unique == existingIdx.Unique) {
				msg := fmt.Sprintf("Index already exists with a different name: %s", existingIdx.Name)
				return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrIndexOptionsConflict, msg, command)
			}
		}
		if !alreadyExists {
			if newText && hasText {
				return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrCannotCreateIndex,
					"Only one text index per collection is allowed", command)
			}
			hasText = hasText || newText
			filteredToCreate = append(filteredToCreate, newIdx)
		}
	}

	return filteredToCreate, nil
}
