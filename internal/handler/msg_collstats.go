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
	"fmt"
	"math"

	"github.com/FerretDB/wire"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// MsgCollStats implements `collStats` command.
//
// The passed context is canceled when the client connection is closed.
func (h *Handler) MsgCollStats(connCtx context.Context, msg *wire.OpMsg) (*wire.OpMsg, error) {
	document, err := opMsgDocument(msg)
	if err != nil {
		return nil, lazyerrors.Error(err)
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

	scale := int64(1)

	if raw, err := document.Get("scale"); err == nil {
		factor, err := handlerparams.GetCollectionStatsScale(command, raw)
		if err != nil {
			return nil, err
		}
		scale = int64(factor)
	}

	db, err := h.b.Database(dbName)
	if err != nil {
		if backends.ErrorCodeIs(err, backends.ErrorCodeDatabaseNameIsInvalid) {
			msg := fmt.Sprintf("Invalid database specified '%s'", dbName)
			return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrInvalidNamespace, msg, document.Command())
		}

		return nil, lazyerrors.Error(err)
	}

	c, err := db.Collection(collection)
	if err != nil {
		if backends.ErrorCodeIs(err, backends.ErrorCodeCollectionNameIsInvalid) {
			msg := fmt.Sprintf("Invalid collection name: %s", collection)
			return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrInvalidNamespace, msg, document.Command())
		}

		return nil, lazyerrors.Error(err)
	}

	collectionParam := backends.ListCollectionsParams{Name: collection}
	collections, err := db.ListCollections(connCtx, &collectionParam)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	var found bool
	var cInfo backends.CollectionInfo

	found = len(collections.Collections) > 0
	if found {
		cInfo = collections.Collections[0]
	}

	indexes, err := c.ListIndexes(connCtx, new(backends.ListIndexesParams))
	if backends.ErrorCodeIs(err, backends.ErrorCodeCollectionDoesNotExist) {
		indexes = new(backends.ListIndexesResult)
		err = nil
	}

	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	stats, err := c.Stats(connCtx, &backends.CollectionStatsParams{Refresh: true})
	if backends.ErrorCodeIs(err, backends.ErrorCodeCollectionDoesNotExist) {
		stats = new(backends.CollectionStatsResult)
		err = nil
	}

	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	pairs := []any{
		"ns", dbName + "." + collection,
		"size", stats.SizeCollection / scale,
	}

	if stats.TimeSeries != nil {
		pairs = append(pairs, "timeseries", timeSeriesStatsDocument(dbName, collection, stats.TimeSeries))
	} else {
		pairs = append(pairs, "count", stats.CountDocuments)
		if stats.CountDocuments > 0 {
			pairs = append(pairs, "avgObjSize", stats.SizeCollection/stats.CountDocuments)
		}
	}

	indexSizes := types.MakeDocument(len(stats.IndexSizes))
	for _, indexSize := range stats.IndexSizes {
		indexSizes.Set(indexSize.Name, indexSize.Size/scale)
	}

	// MongoDB uses "numbers" that could be int32 or int64,
	// FerretDB always returns int64 for simplicity.
	pairs = append(pairs,
		"storageSize", stats.SizeCollection/scale,
	)

	if found {
		pairs = append(pairs,
			"freeStorageSize", stats.SizeFreeStorage/scale,
		)
	}

	pairs = append(pairs,
		"nindexes", int64(len(indexes.Indexes)),
		"totalIndexSize", stats.SizeIndexes/scale,
		"totalSize", stats.SizeTotal/scale,
		"indexSizes", indexSizes,
		"scaleFactor", int32(scale),
		"capped", cInfo.Capped(),
	)

	if cInfo.Capped() {
		maxSize := cInfo.CappedSize / scale
		var maxSizeBSON any = maxSize
		if maxSize <= math.MaxInt32 {
			maxSizeBSON = int32(maxSize)
		}
		pairs = append(pairs, "max", cInfo.CappedDocuments, "maxSize", maxSizeBSON)
	}

	pairs = append(pairs,
		"ok", float64(1),
	)

	return documentOpMsg(
		must.NotFail(types.NewDocument(pairs...)),
	)
}

// timeSeriesStatsDocument builds the bucket statistics shared by the command
// and the aggregation stage.
func timeSeriesStatsDocument(db, collection string, stats *backends.TimeSeriesBucketStats) *types.Document {
	doc := must.NotFail(types.NewDocument("bucketsNs", db+".system.buckets."+collection, "bucketCount", stats.Count))
	if stats.Count > 0 {
		doc.Set("avgBucketSize", stats.AverageSize)
	}
	commits := stats.Inserts + stats.Updates
	if commits > 0 {
		doc.Set("numActiveBuckets", stats.Active)
		doc.Set("numBucketInserts", stats.Inserts)
		doc.Set("numBucketUpdates", stats.Updates)
		doc.Set("numBucketsOpenedDueToMetadata", stats.OpenedDueToMetadata)
		doc.Set("numBucketsClosedDueToCount", stats.ClosedDueToCount)
		doc.Set("numBucketsClosedDueToSchemaChange", stats.ClosedDueToSchema)
		doc.Set("numBucketsClosedDueToSize", stats.ClosedDueToSize)
		doc.Set("numBucketsArchivedDueToMemoryThreshold", stats.ArchivedDueToMemoryThreshold)
		doc.Set("numBucketsClosedDueToMemoryThreshold", stats.ClosedDueToMemoryThreshold)
		doc.Set("numBucketsClosedDueToCachePressure", stats.ClosedDueToCachePressure)
		doc.Set("numBucketsKeptOpenDueToLargeMeasurements", stats.KeptOpenDueToLargeMeasurements)
		doc.Set("numBucketsClosedDueToTimeForward", stats.ClosedDueToTimeForward)
		doc.Set("numBucketsReopened", stats.Reopened)
		doc.Set("numBucketsArchivedDueToTimeBackward", stats.ArchivedDueToTimeBackward)
		doc.Set("numBucketsClosedDueToReopening", stats.ClosedDueToReopening)
		doc.Set("numBucketsFetched", stats.Fetched)
		doc.Set("numBucketsQueried", stats.Queried)
		doc.Set("numCompressedBucketsConvertedToUnsorted", stats.ConvertedToUnsorted)
		doc.Set("numBucketQueriesFailed", stats.QueriesFailed)
		doc.Set("numCommits", commits)
		doc.Set("numMeasurementsCommitted", stats.MeasurementsCommitted)
		doc.Set("avgNumMeasurementsPerCommit", stats.MeasurementsCommitted/commits)
	}
	return doc
}
