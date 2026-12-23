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

package backends_test // to avoid import cycle

import (
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson/primitive"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/clientconn/conninfo"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
	"github.com/FerretDB/FerretDB/internal/util/testutil"
)

// assertEqualRecordID asserts recordIDs of slices are equal and not zero.
func assertEqualRecordID(t *testing.T, expected, actual []*types.Document) {
	require.Len(t, actual, len(expected))

	for i, doc := range actual {
		assert.Equal(t, expected[i].RecordID(), doc.RecordID())
		assert.NotZero(t, doc.RecordID())
	}
}

func TestCollectionInsertAllQueryExplain(t *testing.T) {
	t.Parallel()

	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())

	for name, b := range testBackends(t) {
		name, b := name, b
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dbName := testutil.DatabaseName(t)
			collName, cappedCollName := testutil.CollectionName(t), testutil.CollectionName(t)+"capped"

			db, err := b.Database(dbName)
			require.NoError(t, err)

			coll, err := db.Collection(collName)
			require.NoError(t, err)

			err = db.CreateCollection(ctx, &backends.CreateCollectionParams{
				Name:       cappedCollName,
				CappedSize: 8192,
			})
			require.NoError(t, err)

			cappedColl, err := db.Collection(cappedCollName)
			require.NoError(t, err)

			insertDocs := []*types.Document{
				must.NotFail(types.NewDocument("_id", types.ObjectID{2, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0})),
				must.NotFail(types.NewDocument("_id", types.ObjectID{3, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0})),
				must.NotFail(types.NewDocument("_id", types.ObjectID{1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0})),
			}

			invertedDocs := make([]*types.Document, len(insertDocs))
			copy(invertedDocs, insertDocs)

			slices.Reverse(invertedDocs)

			_, err = coll.InsertAll(ctx, &backends.InsertAllParams{Docs: insertDocs})
			require.NoError(t, err)

			_, err = cappedColl.InsertAll(ctx, &backends.InsertAllParams{Docs: insertDocs})
			require.NoError(t, err)

			t.Run("CappedCollection", func(t *testing.T) {
				t.Parallel()

				sort := must.NotFail(types.NewDocument("$natural", int64(1)))

				queryRes, err := cappedColl.Query(ctx, &backends.QueryParams{
					Sort: sort,
				})
				require.NoError(t, err)

				docs, err := iterator.ConsumeValues[struct{}, *types.Document](queryRes.Iter)
				require.NoError(t, err)
				require.Len(t, docs, len(insertDocs))
				testutil.AssertEqualSlices(t, insertDocs, docs)
				assertEqualRecordID(t, insertDocs, docs)

				explainRes, err := cappedColl.Explain(ctx, &backends.ExplainParams{
					Sort: sort,
				})
				require.NoError(t, err)
				assert.True(t, explainRes.SortPushdown)
			})

			t.Run("CappedCollectionDesc", func(t *testing.T) {
				t.Parallel()

				sort := must.NotFail(types.NewDocument("$natural", int64(-1)))

				queryRes, err := cappedColl.Query(ctx, &backends.QueryParams{
					Sort: sort,
				})
				require.NoError(t, err)

				docs, err := iterator.ConsumeValues[struct{}, *types.Document](queryRes.Iter)
				require.NoError(t, err)
				require.Len(t, docs, len(invertedDocs))
				testutil.AssertEqualSlices(t, invertedDocs, docs)

				assertEqualRecordID(t, invertedDocs, docs)

				explainRes, err := cappedColl.Explain(ctx, &backends.ExplainParams{
					Sort: sort,
				})
				require.NoError(t, err)
				assert.True(t, explainRes.SortPushdown)
			})

			t.Run("CappedCollectionOnlyRecordIDs", func(t *testing.T) {
				t.Parallel()

				sort := must.NotFail(types.NewDocument("$natural", int64(1)))

				queryRes, err := cappedColl.Query(ctx, &backends.QueryParams{
					Sort:          sort,
					OnlyRecordIDs: true,
				})
				require.NoError(t, err)

				docs, err := iterator.ConsumeValues[struct{}, *types.Document](queryRes.Iter)
				require.NoError(t, err)
				testutil.AssertEqualSlices(t, []*types.Document{{}, {}, {}}, docs)
				assertEqualRecordID(t, insertDocs, docs)

				explainRes, err := cappedColl.Explain(ctx, &backends.ExplainParams{
					Sort: sort,
				})
				require.NoError(t, err)
				assert.True(t, explainRes.SortPushdown)
			})

			t.Run("CappedCollectionSortAsc", func(t *testing.T) {
				t.Skip("https://github.com/FerretDB/FerretDB/issues/3181")

				t.Parallel()

				sort := must.NotFail(types.NewDocument("_id", int64(1)))

				queryRes, err := cappedColl.Query(ctx, &backends.QueryParams{Sort: sort})
				require.NoError(t, err)

				docs, err := iterator.ConsumeValues[struct{}, *types.Document](queryRes.Iter)
				require.NoError(t, err)
				expectedDocs := []*types.Document{insertDocs[2], insertDocs[0], insertDocs[1]}
				testutil.AssertEqualSlices(t, expectedDocs, docs)
				assertEqualRecordID(t, expectedDocs, docs)

				explainRes, err := cappedColl.Explain(ctx, &backends.ExplainParams{Sort: sort})

				require.NoError(t, err)
				assert.True(t, explainRes.SortPushdown)
			})

			t.Run("CappedCollectionSortDesc", func(t *testing.T) {
				t.Skip("https://github.com/FerretDB/FerretDB/issues/3181")

				t.Parallel()

				sort := must.NotFail(types.NewDocument("_id", int64(-1)))

				queryRes, err := cappedColl.Query(ctx, &backends.QueryParams{Sort: sort})
				require.NoError(t, err)

				docs, err := iterator.ConsumeValues[struct{}, *types.Document](queryRes.Iter)
				require.NoError(t, err)
				expectedDocs := []*types.Document{insertDocs[1], insertDocs[0], insertDocs[2]}
				testutil.AssertEqualSlices(t, expectedDocs, docs)
				assertEqualRecordID(t, expectedDocs, docs)

				explainRes, err := cappedColl.Explain(ctx, &backends.ExplainParams{Sort: sort})
				require.NoError(t, err)
				assert.True(t, explainRes.SortPushdown)
			})

			t.Run("CappedCollectionFilter", func(t *testing.T) {
				t.Parallel()

				filter := must.NotFail(types.NewDocument("_id", types.ObjectID{1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}))
				sort := must.NotFail(types.NewDocument("$natural", int64(1)))

				queryRes, err := cappedColl.Query(ctx, &backends.QueryParams{
					Filter: filter,
					Sort:   sort,
				})
				require.NoError(t, err)

				docs, err := iterator.ConsumeValues[struct{}, *types.Document](queryRes.Iter)
				require.NoError(t, err)
				testutil.AssertEqualSlices(t, []*types.Document{filter}, docs)
				expectedDocs := []*types.Document{insertDocs[2]}
				testutil.AssertEqualSlices(t, expectedDocs, docs)
				assertEqualRecordID(t, expectedDocs, docs)

				explainRes, err := cappedColl.Explain(ctx, &backends.ExplainParams{
					Filter: filter,
					Sort:   sort,
				})
				require.NoError(t, err)
				assert.True(t, explainRes.FilterPushdown)
				assert.True(t, explainRes.SortPushdown)
			})

			t.Run("NonCappedCollectionOnlyRecordID", func(t *testing.T) {
				t.Parallel()

				queryRes, err := coll.Query(ctx, &backends.QueryParams{OnlyRecordIDs: true})
				require.NoError(t, err)

				docs, err := iterator.ConsumeValues[struct{}, *types.Document](queryRes.Iter)
				require.NoError(t, err)
				testutil.AssertEqualSlices(t, []*types.Document{{}, {}, {}}, docs)
				for _, doc := range docs {
					assert.Zero(t, doc.RecordID())
				}

				explainRes, err := coll.Explain(ctx, new(backends.ExplainParams))
				require.NoError(t, err)
				assert.False(t, explainRes.SortPushdown)
			})
		})
	}
}

func TestCappedCollectionInsertAllDeleteAll(t *testing.T) {
	t.Parallel()

	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())

	for name, b := range testBackends(t) {
		name, b := name, b
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dbName := testutil.DatabaseName(t)
			collName := testutil.CollectionName(t)

			db, err := b.Database(dbName)
			require.NoError(t, err)

			err = db.CreateCollection(ctx, &backends.CreateCollectionParams{
				Name:       collName,
				CappedSize: 8192,
			})
			require.NoError(t, err)

			coll, err := db.Collection(collName)
			require.NoError(t, err)

			doc1 := must.NotFail(types.NewDocument("_id", int32(1)))
			doc2 := must.NotFail(types.NewDocument("_id", int32(2)))
			doc3 := must.NotFail(types.NewDocument("_id", int32(4)))

			_, err = coll.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{doc1, doc2, doc3}})
			require.NoError(t, err)

			res, err := coll.Query(ctx, nil)
			require.NoError(t, err)

			docs, err := iterator.ConsumeValues[struct{}, *types.Document](res.Iter)
			require.NoError(t, err)
			assertEqualRecordID(t, []*types.Document{doc1, doc2, doc3}, docs)

			params := &backends.DeleteAllParams{
				RecordIDs: []int64{doc1.RecordID(), doc3.RecordID()},
			}
			del, err := coll.DeleteAll(ctx, params)
			require.NoError(t, err)
			require.Equal(t, int32(2), del.Deleted)

			res, err = coll.Query(ctx, nil)
			require.NoError(t, err)

			docs, err = iterator.ConsumeValues[struct{}, *types.Document](res.Iter)
			require.NoError(t, err)
			assertEqualRecordID(t, []*types.Document{doc2}, docs)
		})
	}
}

func TestCollectionUpdateAll(t *testing.T) {
	t.Parallel()

	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())

	for name, b := range testBackends(t) {
		name, b := name, b
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			t.Run("DatabaseDoesNotExist", func(t *testing.T) {
				t.Parallel()

				dbName, collName := testutil.DatabaseName(t), testutil.CollectionName(t)

				db, err := b.Database(dbName)
				require.NoError(t, err)

				coll, err := db.Collection(collName)
				require.NoError(t, err)

				updateRes, err := coll.UpdateAll(ctx, &backends.UpdateAllParams{
					Docs: []*types.Document{
						must.NotFail(types.NewDocument("_id", int32(42))),
					},
				})
				assert.NoError(t, err)
				require.NotNil(t, updateRes)
				assert.Zero(t, updateRes.Updated)

				dbRes, err := b.ListDatabases(ctx, nil)
				require.NoError(t, err)
				require.NotNil(t, dbRes)

				present := slices.ContainsFunc(dbRes.Databases, func(di backends.DatabaseInfo) bool {
					return di.Name == dbName
				})
				assert.False(t, present)

				collRes, err := db.ListCollections(ctx, nil)
				require.NoError(t, err)
				require.NotNil(t, dbRes)

				present = slices.ContainsFunc(collRes.Collections, func(ci backends.CollectionInfo) bool {
					return ci.Name == collName
				})
				assert.False(t, present)
			})

			t.Run("CollectionDoesNotExist", func(t *testing.T) {
				t.Parallel()

				dbName, collName := testutil.DatabaseName(t), testutil.CollectionName(t)
				otherCollName := collName + "_other"

				db, err := b.Database(dbName)
				require.NoError(t, err)

				// to create database
				err = db.CreateCollection(ctx, &backends.CreateCollectionParams{
					Name: otherCollName,
				})
				require.NoError(t, err)

				coll, err := db.Collection(collName)
				require.NoError(t, err)

				updateRes, err := coll.UpdateAll(ctx, &backends.UpdateAllParams{
					Docs: []*types.Document{
						must.NotFail(types.NewDocument("_id", int32(42))),
					},
				})
				assert.NoError(t, err)
				require.NotNil(t, updateRes)
				assert.Zero(t, updateRes.Updated)

				dbRes, err := b.ListDatabases(ctx, nil)
				require.NoError(t, err)
				require.NotNil(t, dbRes)

				present := slices.ContainsFunc(dbRes.Databases, func(di backends.DatabaseInfo) bool {
					return di.Name == dbName
				})
				assert.True(t, present)

				collRes, err := db.ListCollections(ctx, nil)
				require.NoError(t, err)
				require.NotNil(t, dbRes)

				present = slices.ContainsFunc(collRes.Collections, func(ci backends.CollectionInfo) bool {
					return ci.Name == collName
				})
				assert.False(t, present)

				present = slices.ContainsFunc(collRes.Collections, func(ci backends.CollectionInfo) bool {
					return ci.Name == otherCollName
				})
				assert.True(t, present)
			})
		})
	}
}

func TestCollectionStats(t *testing.T) {
	t.Parallel()

	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())

	for name, b := range testBackends(t) {
		name, b := name, b
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			t.Run("DatabaseDoesNotExist", func(t *testing.T) {
				t.Parallel()

				dbName, collName := testutil.DatabaseName(t), testutil.CollectionName(t)

				db, err := b.Database(dbName)
				require.NoError(t, err)

				coll, err := db.Collection(collName)
				require.NoError(t, err)

				_, err = coll.Stats(ctx, nil)
				assertErrorCode(t, err, backends.ErrorCodeCollectionDoesNotExist)
			})

			t.Run("CollectionDoesNotExist", func(t *testing.T) {
				t.Parallel()

				dbName, collName := testutil.DatabaseName(t), testutil.CollectionName(t)
				otherCollName := collName + "_other"

				db, err := b.Database(dbName)
				require.NoError(t, err)

				// to create database
				err = db.CreateCollection(ctx, &backends.CreateCollectionParams{
					Name: otherCollName,
				})
				require.NoError(t, err)

				coll, err := db.Collection(collName)
				require.NoError(t, err)

				_, err = coll.Stats(ctx, nil)
				assertErrorCode(t, err, backends.ErrorCodeCollectionDoesNotExist)
			})

			t.Run("Stats", func(t *testing.T) {
				dbName := testutil.DatabaseName(t)

				db, err := b.Database(dbName)
				require.NoError(t, err)

				var c backends.Collection
				cNames := []string{"collectionOne", "collectionTwo"}
				for _, cName := range cNames {
					err = db.CreateCollection(ctx, &backends.CreateCollectionParams{Name: cName})
					require.NoError(t, err)

					c, err = db.Collection(cName)
					require.NoError(t, err)

					_, err = c.InsertAll(ctx, &backends.InsertAllParams{
						Docs: []*types.Document{must.NotFail(types.NewDocument("_id", types.NewObjectID()))},
					})
					require.NoError(t, err)
				}

				dbStatsRes, err := db.Stats(ctx, &backends.DatabaseStatsParams{
					Refresh: true,
				})
				require.NoError(t, err)
				res, err := c.Stats(ctx, &backends.CollectionStatsParams{
					Refresh: true,
				})
				require.NoError(t, err)
				require.NotZero(t, res.SizeTotal)
				require.Less(t, res.SizeTotal, dbStatsRes.SizeTotal)
				require.NotZero(t, res.SizeCollection)
				require.Less(t, res.SizeCollection, dbStatsRes.SizeCollections)
				require.Equal(t, res.CountDocuments, int64(1))
				require.NotZero(t, res.SizeIndexes)
			})
		})
	}
}

func TestCollectionCompact(t *testing.T) {
	t.Parallel()

	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())

	for name, b := range testBackends(t) {
		name, b := name, b
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			t.Run("DatabaseDoesNotExist", func(t *testing.T) {
				t.Parallel()

				dbName, collName := testutil.DatabaseName(t), testutil.CollectionName(t)

				db, err := b.Database(dbName)
				require.NoError(t, err)

				coll, err := db.Collection(collName)
				require.NoError(t, err)

				_, err = coll.Compact(ctx, nil)
				assertErrorCode(t, err, backends.ErrorCodeDatabaseDoesNotExist)
			})

			t.Run("CollectionDoesNotExist", func(t *testing.T) {
				t.Parallel()

				dbName, collName := testutil.DatabaseName(t), testutil.CollectionName(t)
				otherCollName := collName + "_other"

				db, err := b.Database(dbName)
				require.NoError(t, err)

				// to create database
				err = db.CreateCollection(ctx, &backends.CreateCollectionParams{
					Name: otherCollName,
				})
				require.NoError(t, err)

				coll, err := db.Collection(collName)
				require.NoError(t, err)

				_, err = coll.Compact(ctx, nil)
				assertErrorCode(t, err, backends.ErrorCodeCollectionDoesNotExist)
			})
		})
	}
}

func TestListCollections(t *testing.T) {
	t.Parallel()

	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())

	for name, b := range testBackends(t) {
		name, b := name, b
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// setup 1 DB with 3 collections respectively
			dbName := "testDB"
			collectionNames := []string{"testCollection2", "testCollection1", "testCollection3"}

			testDB, err := b.Database(dbName)
			require.NoError(t, err)
			for _, collectionName := range collectionNames {
				err = testDB.CreateCollection(ctx, &backends.CreateCollectionParams{Name: collectionName})
				require.NoError(t, err)
			}

			// retrieve database details
			dbRes, err := b.ListDatabases(ctx, &backends.ListDatabasesParams{Name: dbName})
			require.NoError(t, err)
			require.Equal(t, 1, len(dbRes.Databases), "expected len 1 , since only 1 db with name testDB")
			require.Equal(t, dbName, dbRes.Databases[0].Name, "expected name testDB")

			db, err := b.Database(dbRes.Databases[0].Name)
			require.NoError(t, err)

			// test ListCollections with 4 different params
			t.Run("ListCollectionWithGivenName", func(t *testing.T) {
				t.Parallel()
				collRes, err := db.ListCollections(ctx, &backends.ListCollectionsParams{Name: collectionNames[2]})
				require.NoError(t, err)
				require.Equal(t, 1, len(collRes.Collections), "expected len 1 , with name testCollection3")
				require.Equal(t, collectionNames[2], collRes.Collections[0].Name, "expected name testCollection3")
			})

			t.Run("ListCollectionWithDummyName", func(t *testing.T) {
				t.Parallel()
				collRes, err := db.ListCollections(ctx, &backends.ListCollectionsParams{Name: "dummy"})
				require.NoError(t, err)
				require.Equal(t, 0, len(collRes.Collections), "expected len 0 since no collection with name dummy")
			})

			t.Run("ListCollectionWithNilParams", func(t *testing.T) {
				t.Parallel()
				collRes, err := db.ListCollections(ctx, nil)
				require.NoError(t, err)
				require.Equal(t, 3, len(collRes.Collections), "expected full list len 3")
				require.Equal(t, collectionNames[1], collRes.Collections[0].Name, "expected name testCollection1")
				require.Equal(t, collectionNames[0], collRes.Collections[1].Name, "expected name testCollection2")
				require.Equal(t, collectionNames[2], collRes.Collections[2].Name, "expected name testCollection3")
			})

			t.Run("ListCollectionWithEMptyParams", func(t *testing.T) {
				t.Parallel()
				var param backends.ListCollectionsParams
				collRes, err := db.ListCollections(ctx, &param)
				require.NoError(t, err)
				require.Equal(t, 3, len(collRes.Collections), "expected full list len 3")
				require.Equal(t, collectionNames[1], collRes.Collections[0].Name, "expected name testCollection1")
				require.Equal(t, collectionNames[0], collRes.Collections[1].Name, "expected name testCollection2")
				require.Equal(t, collectionNames[2], collRes.Collections[2].Name, "expected name testCollection3")
			})
		})
	}
}

func TestSingleIDEquality(t *testing.T) {
	t.Parallel()
	doc := func(args ...any) *types.Document { return must.NotFail(types.NewDocument(args...)) }
	arr := func(args ...any) *types.Array { return must.NotFail(types.NewArray(args...)) }
	for _, value := range []any{"key", types.NewObjectID(), doc("$eq", "key"), doc("$in", arr("key"))} {
		q := backends.QueryParams{Filter: doc("_id", value)}
		require.True(t, q.SingleIDEquality())
	}
	for _, q := range []backends.QueryParams{
		{},
		{Filter: doc("field", "key")},
		{Filter: doc("_id", "key", "other", true)},
		{Filter: doc("_id", doc("$in", arr("key", "other")))},
		{Filter: doc("_id", doc("$in", arr()))},
		{Filter: doc("_id", doc("$in", arr(types.Regex{Pattern: "key"})))},
		{Filter: doc("_id", doc("$gt", "key"))},
		{Filter: doc("_id", "key"), Min: doc("_id", "a")},
		{Filter: doc("_id", "key"), Max: doc("_id", "z")},
		{Filter: doc("_id", "key"), StartRecordID: 1},
	} {
		require.False(t, q.SingleIDEquality(), "%v", q.Filter)
	}
}

func TestHashedKeyAccounting(t *testing.T) {
	t.Parallel()
	doc := func(args ...any) *types.Document { return must.NotFail(types.NewDocument(args...)) }
	arr := func(args ...any) *types.Array { return must.NotFail(types.NewArray(args...)) }
	index := backends.IndexInfo{Name: "by_group", Key: []backends.IndexKeyPair{{Field: "group", Hashed: true}}}
	original := doc("group", "key", "tags", doc("$size", int32(2)))
	hinted := backends.QueryParams{Filter: original, IndexHint: index.Name, PlanStats: new(backends.QueryPlanStats)}
	blocked := hinted.ProfileLookup(index, func(*types.Document) bool { return false })
	require.False(t, blocked.KeyPerCandidateLookup(index))
	require.Nil(t, hinted.PlanStats.LookupFilter)
	allowed := hinted.ProfileLookup(index, func(extra *types.Document) bool {
		require.Equal(t, doc("tags", doc("$size", int32(2))), extra)
		return true
	})
	require.True(t, allowed.KeyPerCandidateLookup(index))
	require.Equal(t, doc("group", "key"), hinted.PlanStats.LookupFilter)
	require.Same(t, original, hinted.Filter)
	require.Equal(t, 2, original.Len())
	automatic := backends.QueryParams{Filter: original, PlanStats: new(backends.QueryPlanStats)}
	unmeasured := automatic.ProfileLookup(index, func(*types.Document) bool { return false })
	require.False(t, unmeasured.KeyPerCandidateLookup(index))
	require.Nil(t, automatic.PlanStats.LookupFilter)
	measured := automatic.ProfileLookup(index, func(extra *types.Document) bool { return extra.Has("tags") })
	require.True(t, measured.KeyPerCandidateLookup(index))
	require.Equal(t, doc("group", "key"), automatic.PlanStats.LookupFilter)
	require.Same(t, original, automatic.Filter)
	for _, op := range []string{"$expr", "$jsonSchema", "$where", "$comment"} {
		q := backends.QueryParams{Filter: doc("group", "key", op, false)}
		require.True(t, q.KeyPerCandidateLookup(index))
		require.True(t, q.Filter.Has(op))
		nested := doc("$and", arr(doc("group", "key"), doc("$and", arr(doc(op, false)))))
		q.Filter = nested
		require.True(t, q.KeyPerCandidateLookup(index))
		require.Same(t, nested, q.Filter)
		q.Filter = doc("$and", arr(nested, doc("group", "other")))
		require.False(t, q.KeyPerCandidateLookup(index))
		q.Filter = doc("$and", arr(nested, doc("$or", arr(doc(op, false), doc("extra", true)))))
		require.False(t, q.KeyPerCandidateLookup(index))
		q.Filter = doc("_id", "id", op, false)
		require.True(t, q.SingleIDEquality())
		q.Filter = doc("group", "key", op, false, "extra", true)
		require.False(t, q.KeyPerCandidateLookup(index))
	}
	for _, value := range []any{"key", int32(7), doc("$eq", "key"), doc("$in", arr("key")), doc("$in", arr("a", "b", "a"))} {
		q := backends.QueryParams{Filter: doc("group", value)}
		require.True(t, q.KeyPerCandidateLookup(index))
	}
	for _, q := range []backends.QueryParams{
		{Filter: doc("other", "key")},
		{Filter: doc("group", "key", "other", true)},
		{Filter: doc("group", doc("$in", arr("a", arr("b"))))},
		{Filter: doc("group", doc("$in", arr()))},
		{Filter: doc("group", doc("$lt", "b"))},
		{Filter: doc("group", "a"), Max: doc("group", "b")},
		{Filter: doc("group", "a"), StartRecordID: 2},
	} {
		require.False(t, q.KeyPerCandidateLookup(index))
	}
	compound := backends.IndexInfo{Key: []backends.IndexKeyPair{{Field: "tenant"}, {Field: "group", Hashed: true}, {Field: "rank"}}}
	filter := doc("$and", arr(doc("group", doc("$in", arr("key"))), doc("tenant", doc("$eq", "east"))))
	lookup := backends.QueryParams{Filter: filter}
	prefix, ok := lookup.HashedLookupPrefix(compound)
	require.True(t, ok)
	require.Equal(t, doc("tenant", "east"), prefix)
	require.True(t, lookup.KeyPerCandidateLookup(compound))
	for _, v := range []any{types.Symbol("name"), types.JavaScript("name"), types.MinKeyType{}, types.MaxKeyType{}, types.DBPointer{}, types.CodeWithScope{Scope: doc("a", int32(1))}} {
		q := backends.QueryParams{Filter: doc("tenant", v, "group", "key")}
		got, ok := q.HashedLookupPrefix(compound)
		require.True(t, ok)
		require.Equal(t, doc("tenant", v), got)
	}
	tags := doc("tags", doc("$size", int32(2)))
	nested := doc("$and", arr(filter, tags))
	query := backends.QueryParams{Filter: nested, PlanStats: new(backends.QueryPlanStats)}
	blockedNested := query.ProfileLookup(compound, func(*types.Document) bool { return false })
	require.False(t, blockedNested.KeyPerCandidateLookup(compound))
	require.Nil(t, query.PlanStats.LookupFilter)
	verified := query.ProfileLookup(compound, func(extra *types.Document) bool {
		require.Equal(t, tags, extra)
		return true
	})
	require.True(t, verified.KeyPerCandidateLookup(compound))
	require.Equal(t, doc("tenant", "east"), query.PlanStats.HashPrefix)
	require.Equal(t, doc("group", doc("$in", arr("key")), "tenant", doc("$eq", "east")), query.PlanStats.LookupFilter)
	require.Same(t, nested, query.Filter)
	for _, repeated := range []string{"tenant", "group"} {
		q := backends.QueryParams{Filter: doc("$and", arr(nested, doc(repeated, "other"))), PlanStats: new(backends.QueryPlanStats)}
		rejected := q.ProfileLookup(compound, func(*types.Document) bool { return true })
		require.False(t, rejected.KeyPerCandidateLookup(compound))
		require.Nil(t, q.PlanStats.LookupFilter)
	}
	for _, tenant := range []any{int32(42), int64(42), 42.0, types.Null, types.Binary{}} {
		stats := new(backends.QueryPlanStats)
		q := backends.QueryParams{Filter: doc("tenant", doc("$eq", tenant), "group", "key"), PlanStats: stats}
		require.True(t, q.KeyPerCandidateLookup(compound))
		require.Equal(t, doc("tenant", tenant), stats.HashPrefix)
	}
	tenants := doc("$in", arr("east", types.Null, types.Binary{}))
	multi := backends.QueryParams{Filter: doc("tenant", tenants, "group", "key")}
	prefix, ok = multi.HashedLookupPrefix(compound)
	require.True(t, ok)
	require.Equal(t, doc("tenant", tenants), prefix)
	for _, f := range []*types.Document{
		doc("group", "key"),
		doc("tenant", arr(int32(1)), "group", "key"),
		doc("tenant", "east", "group", "key", "rank", true),
		doc("$and", arr(filter, doc("tenant", "east"))),
		doc("tenant", doc("$in", arr("east", types.Regex{Pattern: "west"})), "group", "key"),
	} {
		query := backends.QueryParams{Filter: f}
		require.False(t, query.KeyPerCandidateLookup(compound))
	}
	q := backends.QueryParams{Filter: doc("group", "key")}
	prefix, ok = q.HashBucketPrefix(compound)
	require.True(t, ok)
	require.Nil(t, prefix)
	gapped := backends.IndexInfo{Key: append([]backends.IndexKeyPair{{Field: "region"}}, compound.Key...)}
	for _, field := range []string{"region", "tenant"} {
		partial := backends.QueryParams{Filter: doc(field, types.Null, "group", "key")}
		require.False(t, partial.KeyPerCandidateLookup(gapped))
		partial.IndexHint = "compound"
		require.True(t, partial.KeyPerCandidateLookup(gapped))
		prefix, ok := partial.HashBucketPrefix(gapped)
		require.True(t, ok)
		require.Equal(t, doc(field, types.Null), prefix)
	}
	for _, f := range []*types.Document{
		doc("region", "east"),
		doc("group", "key", "rank", int32(1)),
		doc("group", "key", "unknown", true),
		doc("$and", arr(doc("group", "key"), doc("group", "other"))),
	} {
		params := backends.QueryParams{Filter: f}
		_, ok := params.HashBucketPrefix(gapped)
		require.False(t, ok)
	}
	index.Sparse = true
	_, ok = q.HashBucketPrefix(index)
	require.False(t, ok)
	require.False(t, q.KeyPerCandidateLookup(index))
	index.Sparse = false
	index.PartialFilterExpression = doc("active", true)
	require.False(t, q.KeyPerCandidateLookup(index))
	index.PartialFilterExpression = nil
	index.Key[0].Hashed = false
	require.False(t, q.KeyPerCandidateLookup(index))
}

func TestProfileRecordOrder(t *testing.T) {
	t.Parallel()
	docs := make([]*types.Document, 4)
	for i, id := range []int64{5, 12, 30, 30} {
		docs[i] = types.MakeDocument(0)
		docs[i].SetRecordID(id)
		docs[i].Freeze()
	}
	require.NoError(t, backends.OrderProfileRecords(docs, 11))
	for i, want := range []int64{12, 13, 30, 31} {
		require.Equal(t, want, docs[i].RecordID())
	}
	require.Error(t, backends.OrderProfileRecords(docs, math.MaxInt64))
}

func TestProfileLookupConjunction(t *testing.T) {
	t.Parallel()
	doc := func(args ...any) *types.Document { return must.NotFail(types.NewDocument(args...)) }
	arr := func(args ...any) *types.Array { return must.NotFail(types.NewArray(args...)) }
	index := backends.IndexInfo{Name: "by_v", Key: []backends.IndexKeyPair{{Field: "v"}}}
	key := doc("v", "c")
	size := doc("tags", doc("$size", int32(2)))
	filter := doc("$and", arr(key, doc("$and", arr(size))))
	p := backends.QueryParams{Filter: filter, PlanStats: new(backends.QueryPlanStats)}
	p.ProfileLookup(index, func(*types.Document) bool { return false })
	require.Nil(t, p.PlanStats.LookupFilter)
	lookup := p.ProfileLookup(index, func(extra *types.Document) bool {
		require.Equal(t, size, extra)
		return true
	})
	require.Equal(t, doc("$and", arr(key)), lookup.Filter)
	require.Same(t, lookup.Filter, p.PlanStats.LookupFilter)
	require.Equal(t, doc("$and", arr(key, doc("$and", arr(size)))), p.Filter)
	for _, tc := range []struct {
		pair     *types.Array
		measured bool
	}{
		{arr(size, doc("tags", doc("$size", int32(3)))), true},
		{arr(size, doc("tags", "stored")), false},
		{arr(doc("tags", "stored"), size), false},
	} {
		q := backends.QueryParams{Filter: doc("v", "c", "$and", tc.pair), PlanStats: new(backends.QueryPlanStats)}
		proof := func(extra *types.Document) bool {
			cond, _ := extra.Get("tags")
			_, ok := cond.(*types.Document)
			return ok
		}
		result := q.ProfileLookup(index, proof)
		if tc.measured {
			require.Equal(t, key, result.Filter)
			require.Same(t, result.Filter, q.PlanStats.LookupFilter)
		} else {
			require.Nil(t, q.PlanStats.LookupFilter)
			require.Same(t, q.Filter, result.Filter)
		}
	}
	for _, invalid := range []any{arr(), true, arr(false), arr(size, doc("$or", arr(key, size)))} {
		q := backends.QueryParams{Filter: doc("v", "c", "$and", invalid), PlanStats: new(backends.QueryPlanStats)}
		result := q.ProfileLookup(index, func(*types.Document) bool { return true })
		require.Nil(t, q.PlanStats.LookupFilter)
		require.Same(t, q.Filter, result.Filter)
	}
}

func TestHashedDocumentCandidates(t *testing.T) {
	doc := func(args ...any) *types.Document { return must.NotFail(types.NewDocument(args...)) }
	arr := func(args ...any) *types.Array { return must.NotFail(types.NewArray(args...)) }
	decimal := must.NotFail(primitive.ParseDecimal128("7.5"))
	nested := func(a, b any) *types.Document { return doc("z", a, "x", arr(doc("n", b))) }
	literal := nested(7.5, decimal)
	filter := doc("v", literal)
	original := filter.DeepCopy()
	hashes := backends.ScalarEqualityHashes(backends.HashedEqualityValues(filter, "v"))
	require.Len(t, hashes, 4)
	for _, a := range []any{decimal, 7.5} {
		for _, b := range []any{decimal, 7.5} {
			require.Contains(t, hashes, must.NotFail(bson.HashedIndexKey(nested(a, b))))
		}
	}
	require.Equal(t, original, filter)
	for _, bad := range []any{doc("a", arr(7.5, 7.5, 7.5, 7.5, 7.5)), doc("a", types.Binary{B: make([]byte, 65536)}), arr(1.0)} {
		require.Nil(t, backends.ScalarEqualityHashes([]any{literal, bad}))
	}
}

func TestHashUnion(t *testing.T) {
	t.Parallel()
	doc := func(k string, v any) *types.Document { return must.NotFail(types.NewDocument(k, v)) }
	for _, tc := range []struct {
		number  float64
		decimal string
		hash    int64
	}{
		{math.NaN(), "NaN", 4854801880128277513},
		{math.Inf(1), "Infinity", 921523596458303250},
		{math.Inf(-1), "-Infinity", 4532067210535695462},
	} {
		decimal := must.NotFail(primitive.ParseDecimal128(tc.decimal))
		for _, value := range []any{tc.number, decimal} {
			require.Equal(t, []any{tc.hash}, backends.ScalarEqualityHashes([]any{value}))
			require.Equal(t, []any{must.NotFail(bson.HashedIndexKey(doc("a", tc.number)))}, backends.ScalarEqualityHashes([]any{doc("a", value)}))
			operand, _ := backends.HashPrefixJSON(value)
			args, ok := backends.AppendNumericEqualityJSON(nil, operand)
			require.True(t, ok)
			require.Equal(t, []any{`"` + tc.decimal + `"`}, args)
		}
	}
	idx := backends.IndexInfo{Key: []backends.IndexKeyPair{{Field: "_id"}}}
	for _, value := range []any{int64(42), math.NaN(), doc("$in", must.NotFail(types.NewArray("x", math.Inf(-1))))} {
		field, values := backends.OrdinaryUnionValues(idx, doc("_id", value))
		require.Equal(t, "_id", field)
		require.True(t, backends.NumericUnion(values))
	}
	for _, path := range []string{"items.00.key", "items.-1.key", "items..key", "items.$.key"} {
		idx := backends.IndexInfo{Key: []backends.IndexKeyPair{{Field: path}}}
		field, values := backends.OrdinaryUnionValues(idx, doc(path, "x"))
		require.Empty(t, field)
		require.Nil(t, values)
	}
	idx = backends.IndexInfo{Key: []backends.IndexKeyPair{{Field: "score"}}}
	for _, predicate := range []any{doc("$not", doc("$gt", int32(7))), doc("$elemMatch", doc("$gt", int32(7))), must.NotFail(types.NewDocument("literal", true, "$gt", int32(7)))} {
		_, bounds := backends.OrdinaryUnionRange(idx, doc("score", predicate))
		require.Empty(t, bounds)
	}
	for _, tc := range []struct {
		op     string
		value  any
		quoted bool
	}{
		{"$gte", math.NaN(), true}, {"$gt", math.Inf(1), true}, {"$lte", math.Inf(-1), true},
		{"$lt", math.Inf(1), false}, {"$gt", math.Inf(-1), false}, {"$lte", math.MaxFloat64, false},
		{"$gte", must.NotFail(primitive.ParseDecimal128("1E+6144")), true},
	} {
		_, bounds := backends.OrdinaryUnionRange(idx, doc("score", doc(tc.op, tc.value)))
		require.Len(t, bounds, 1)
		require.Equal(t, tc.quoted, bounds[0].QuotedOnly)
		require.Equal(t, !tc.quoted, bounds[0].AllFinite)
	}
	arms := must.NotFail(types.NewArray(doc("score", doc("$gte", int32(4))), doc("score", doc("$lt", int32(5)))))
	_, bounds := backends.OrdinaryUnionRange(idx, doc("$and", arms))
	require.Len(t, bounds, 2)
	require.Less(t, bounds[0].Endpoint, 4.0)
	require.Greater(t, bounds[1].Endpoint, 5.0)
	a, b := doc("x", int32(1)), doc("y", int32(2))
	filter := doc("$or", must.NotFail(types.NewArray(a, b)))
	for _, size := range []int{256, 257} {
		cond, args, keys := backends.HashUnion(filter, func(branch *types.Document) (string, []any, []string) {
			return branch.Command(), make([]any, size), branch.Keys()
		})
		if size == 256 {
			require.Equal(t, "((x) OR (y))", cond)
			require.Len(t, args, 512)
			require.Equal(t, []string{"x", "y"}, keys)
		} else {
			require.Empty(t, cond)
			require.Nil(t, args)
			require.Nil(t, keys)
		}
	}
	require.Nil(t, backends.HashBranches(filter, 1))
	cond, args, keys := backends.HashUnion(filter, func(branch *types.Document) (string, []any, []string) {
		if branch.Has("y") {
			return "", nil, nil
		}
		return "x", []any{1}, []string{"x"}
	})
	require.Empty(t, cond)
	require.Nil(t, args)
	require.Nil(t, keys)
}

func TestIntegerExpressionRange(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		field, op string
		value     any
		sql       string
		bound     int64
	}{
		{"$v", "$gt", int64(math.MaxInt64), ">", math.MaxInt64},
		{"$v", "$gte", int32(-2), ">=", -2},
		{"$v", "$lt", int64(math.MinInt64), "<", math.MinInt64},
		{"$v", "$lte", 2.0, "<=", 2},
		{"$v", "$gt", -2.5, ">=", -2},
		{"$v", "$lte", must.NotFail(primitive.ParseDecimal128("9007199254740993.1")), "<", 9007199254740994},
		{"$v", "$gte", math.Inf(1), "", 0},
		{"$v", "$lt", math.NaN(), "", 0},
		{"$v", "$gte", float64(math.MaxInt64), "", 0},
		{"$v", "$eq", int32(1), "", 0},
		{"$v.part", "$gt", int32(1), "", 0},
		{"$$var", "$gt", int32(1), "", 0},
		{"$v", "$lt", "$$unbound", "", 0},
	} {
		expr := must.NotFail(types.NewDocument(tc.op, must.NotFail(types.NewArray(tc.field, tc.value))))
		filter := must.NotFail(types.NewDocument("$expr", expr))
		got, ok := backends.IntegerExpressionRange(filter)
		require.Equal(t, tc.sql != "", ok, "%v", tc)
		if ok {
			require.Equal(t, backends.ExpressionRange{Field: "v", Operator: tc.sql, Bound: tc.bound}, got)
		}
	}
}

// TestDecimalExclusions verifies both endpoints of every rejected interval.
// No interval may discard a value matching an original cached comparison.
func TestDecimalExclusions(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		op        string
		bound     int64
		threshold string
		lower     bool
	}{
		{">=", 3, "2.00001", true},
		{">=", -2, "-2.99999", true},
		{">", 0, "0", true},
		{"<=", 0, "0", false},
		{"<", -3, "-3.1", false},
		{"<", 4, "3.00001", false},
		{">", math.MinInt64, "-9223372036854775808", true},
		{">=", math.MinInt64, "-9223372036854775808.9", true},
		{"<=", math.MaxInt64, "9223372036854775807", false},
	} {
		r := backends.ExpressionRange{Operator: tc.op, Bound: tc.bound}
		var intervals [][2]string
		require.NoError(t, json.Unmarshal([]byte(r.DecimalExclusions()), &intervals))
		if tc.op == ">=" && tc.bound == math.MinInt64 {
			require.Empty(t, intervals)
			continue
		}
		require.NotEmpty(t, intervals)
		bound := must.NotFail(primitive.ParseDecimal128(tc.threshold))
		want := types.Greater
		if tc.lower {
			want = types.Less
		}
		for _, pair := range intervals {
			require.LessOrEqual(t, pair[0], pair[1])
			for _, v := range pair {
				require.Len(t, v, 32)
				high := must.NotFail(strconv.ParseUint(v[:16], 16, 64))
				low := must.NotFail(strconv.ParseUint(v[16:], 16, 64))
				d := primitive.NewDecimal128(high, low)
				require.Equal(t, want, types.CompareForAggregation(d, bound), "%v: %s (%s)", tc, v, d)
			}
		}
	}
}
