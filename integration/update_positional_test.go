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

package integration

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/FerretDB/FerretDB/integration/setup"
)

// The positional $ operator: the first array element the query matched.
func TestUpdatePositional(t *testing.T) {
	t.Parallel()

	ctx, collection := setup.Setup(t)

	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", "p1"}, {"members", bson.A{
			bson.D{{"userId", "u1"}, {"admin", true}},
			bson.D{{"userId", "u2"}, {"admin", true}},
		}}},
		bson.D{{"_id", "p2"}, {"members", bson.A{
			bson.D{{"userId", "u2"}, {"admin", true}},
		}}},
	})
	require.NoError(t, err)

	member := func(id string, i int) bson.D {
		var doc bson.D
		require.NoError(t, collection.FindOne(ctx, bson.D{{"_id", id}}).Decode(&doc))

		for _, e := range doc {
			if e.Key == "members" {
				return e.Value.(bson.A)[i].(bson.D)
			}
		}

		t.Fatal("no members")

		return nil
	}

	res, err := collection.UpdateOne(ctx, bson.D{{"_id", "p1"}, {"members.userId", "u2"}},
		bson.D{{"$set", bson.D{{"members.$.admin", false}, {"members.$.note", "x"}}}})
	require.NoError(t, err)
	require.Equal(t, &mongo.UpdateResult{MatchedCount: 1, ModifiedCount: 1}, res)
	AssertEqualDocuments(t, bson.D{{"userId", "u1"}, {"admin", true}}, member("p1", 0))
	AssertEqualDocuments(t, bson.D{{"userId", "u2"}, {"admin", false}, {"note", "x"}}, member("p1", 1))

	// Each document's own element: u2 is the second member of p1, the first of p2.
	res, err = collection.UpdateMany(ctx, bson.D{{"members.userId", "u2"}},
		bson.D{{"$set", bson.D{{"members.$.seen", true}}}})
	require.NoError(t, err)
	require.Equal(t, int64(2), res.ModifiedCount)
	AssertEqualDocuments(t, bson.D{{"userId", "u2"}, {"admin", false}, {"note", "x"}, {"seen", true}}, member("p1", 1))
	AssertEqualDocuments(t, bson.D{{"userId", "u2"}, {"admin", true}, {"seen", true}}, member("p2", 0))

	var after bson.D
	err = collection.FindOneAndUpdate(ctx, bson.D{{"_id", "p2"}, {"members", bson.D{{"$elemMatch", bson.D{{"userId", "u2"}}}}}},
		bson.D{{"$unset", bson.D{{"members.$.seen", ""}}}}, options.FindOneAndUpdate().SetReturnDocument(options.After)).Decode(&after)
	require.NoError(t, err)
	AssertEqualDocuments(t, bson.D{{"userId", "u2"}, {"admin", true}}, member("p2", 0))

	// MongoDB's BadValue when the query names no element, and for an upsert.
	for name, run := range map[string]func() error{
		"no match": func() error {
			_, err := collection.UpdateOne(ctx, bson.D{{"_id", "p1"}}, bson.D{{"$set", bson.D{{"members.$.admin", false}}}})
			return err
		},
		"upsert": func() error {
			_, err := collection.UpdateOne(ctx, bson.D{{"_id", "p3"}, {"members.userId", "u9"}},
				bson.D{{"$set", bson.D{{"members.$.admin", false}}}}, options.Update().SetUpsert(true))
			return err
		},
	} {
		err := run()

		var se mongo.ServerError
		require.True(t, errors.As(err, &se), "%s: %v", name, err)
		require.True(t, se.HasErrorCode(2), "%s: BadValue: %v", name, err)
	}

	n, err := collection.CountDocuments(ctx, bson.D{{"_id", "p3"}})
	require.NoError(t, err)
	require.Zero(t, n, "the refused upsert inserts nothing")
}

func TestUpdateDottedArraySelector(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": "array", "group": bson.A{bson.M{"members": bson.M{"score": 5}}}},
		bson.M{"_id": "nested-array", "group": bson.M{"members": bson.A{bson.M{"score": 5}}}},
		bson.M{"_id": "object", "group": bson.M{"members": bson.M{"score": 5}}},
		bson.M{"_id": "nonmatch", "group": bson.A{bson.M{"members": bson.M{"score": 2}}}},
	})
	require.NoError(t, err)

	for field, predicate := range map[string]any{
		"equal": bson.M{"$eq": 5},
		"in":    bson.M{"$in": bson.A{5, 6}},
		"range": bson.M{"$gt": 4, "$lt": 6},
	} {
		result, err := collection.UpdateMany(ctx, bson.M{"group.members.score": predicate},
			bson.M{"$set": bson.M{field: true}})
		require.NoError(t, err)
		require.EqualValues(t, 3, result.MatchedCount, field)
		require.EqualValues(t, 3, result.ModifiedCount, field)
		count, err := collection.CountDocuments(ctx, bson.M{"_id": "nonmatch", field: true})
		require.NoError(t, err)
		require.Zero(t, count, field)
	}
}

func TestUpdatePositionalLogicalMatch(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	logical := func(op string, filters ...bson.D) bson.D {
		clauses := make(bson.A, len(filters))
		for i, filter := range filters {
			clauses[i] = filter
		}
		return bson.D{{op, clauses}}
	}
	a := bson.D{{"rows.a", 1}}
	b := bson.D{{"rows.b", 1}}
	active := bson.D{{"active", true}}
	filters := []struct {
		name   string
		filter bson.D
		index  int
	}{
		{"And", logical("$and", a, b), 1},
		{"NestedAnd", logical("$and", active, logical("$and", b, a)), 1},
		{"ImplicitAnd", bson.D{{"rows.a", 1}, {"rows.b", 1}}, 1},
		{"ReverseImplicitAnd", bson.D{{"rows.b", 1}, {"rows.a", 1}}, 1},
		{"OrDifferentPaths", logical("$or", b, a), -1},
		{"OrWithScalar", logical("$or", active, b), -1},
		{"ElemMatch", logical("$and", active, bson.D{{"rows", bson.M{"$elemMatch": bson.M{"a": 1, "b": 1}}}}), 2},
		{"ElemMatchNegation", bson.D{{"rows", bson.M{"$elemMatch": bson.M{"b": bson.M{"$ne": 0}}}}}, 1},
		{"ElemMatchOr", bson.D{{"rows", bson.M{"$elemMatch": logical("$or", bson.D{{"a", 9}}, bson.D{{"b", 1}})}}}, 1},
		{"ExplicitIndex", bson.D{{"rows.1.b", 1}}, -1},
		{"Negation", bson.D{{"rows.a", bson.M{"$ne": 99}}}, -1},
		{"OrSameField", logical("$or", b, bson.D{{"rows.b", 0}}), 0},
		{"ExpressionOrder", bson.D{{"rows.a", bson.M{"$gt": 0}}, {"rows.b", 1}}, 0},
		{"Range", bson.D{{"rows.a", bson.M{"$gte": 1, "$lte": 0}}}, 0},
	}
	for i, tc := range filters {
		t.Run(tc.name, func(t *testing.T) {
			_, err := collection.InsertOne(ctx, bson.M{"_id": i, "active": true, "rows": bson.A{
				bson.M{"a": 1, "b": 0}, bson.M{"a": 0, "b": 1}, bson.M{"a": 1, "b": 1},
			}})
			require.NoError(t, err)
			filter := append(bson.D{{"_id", i}}, tc.filter...)
			result, err := collection.UpdateOne(ctx, filter, bson.M{"$set": bson.M{"rows.$.selected": true}})
			if tc.index >= 0 {
				require.NoError(t, err)
				require.EqualValues(t, 1, result.ModifiedCount)
			} else {
				var serverErr mongo.ServerError
				require.ErrorAs(t, err, &serverErr)
				require.True(t, serverErr.HasErrorCode(2), "%v", err)
			}
			var stored struct{ Rows []struct{ Selected bool } }
			require.NoError(t, collection.FindOne(ctx, bson.M{"_id": i}).Decode(&stored))
			require.Len(t, stored.Rows, 3)
			for j, row := range stored.Rows {
				require.Equal(t, j == tc.index, row.Selected, "row %d", j)
			}
		})
	}
	_, err := collection.UpdateOne(ctx, bson.M{"_id": 0, "rows.a": 1}, bson.M{"$set": bson.M{"rows.$.selected": false, "rows.0.selected": true}})
	var conflict mongo.ServerError
	require.ErrorAs(t, err, &conflict)
	require.True(t, conflict.HasErrorCode(40), "%v", err)

}

func TestUpdatePositionalCrossArray(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	score := func(value int32) bson.D { return bson.D{{"score", value}} }
	for i, tc := range []struct {
		name, path    string
		before, after any
		both, unset   bool
		code          int
	}{
		{name: "SameLength", path: "rows.$.score", before: bson.A{score(1), score(2)}, after: bson.A{score(1), score(99)}},
		{name: "ShortArray", path: "rows.$.score", before: bson.A{score(1)}, after: bson.A{score(1), score(99)}},
		{name: "EmptyArray", path: "rows.$", before: bson.A{}, after: bson.A{nil, int32(99)}},
		{name: "MissingField", path: "rows.$.score", after: bson.D{{"1", score(99)}}},
		{name: "Object", path: "rows.$.score", before: bson.D{{"1", score(2)}}, after: bson.D{{"1", score(99)}}},
		{name: "Scalar", path: "rows.$", before: int32(4), after: int32(4), code: 28},
		{name: "BothArrays", path: "rows.$.score", before: bson.A{score(1), score(2)}, after: bson.A{score(99), score(2)}, both: true},
		{name: "UnsetPastEnd", path: "rows.$", before: bson.A{int32(1)}, after: bson.A{int32(1)}, unset: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := bson.D{{"_id", i}, {"other", bson.A{10, 20}}}
			if tc.before != nil {
				data = append(data, bson.E{Key: "rows", Value: tc.before})
			}
			_, err := collection.InsertOne(ctx, data)
			require.NoError(t, err)
			filter := bson.D{{"_id", i}, {"other", 20}}
			if tc.both {
				filter = append(filter, bson.E{Key: "rows.score", Value: 1})
			}
			op := "$set"
			if tc.unset {
				op = "$unset"
			}
			result, err := collection.UpdateOne(ctx, filter, bson.M{op: bson.M{tc.path: 99}})
			if tc.code != 0 {
				var serverErr mongo.ServerError
				require.ErrorAs(t, err, &serverErr)
				require.True(t, serverErr.HasErrorCode(tc.code), "%v", err)
			} else {
				require.NoError(t, err)
				require.EqualValues(t, 1, result.MatchedCount)
				if tc.unset {
					require.Zero(t, result.ModifiedCount)
				} else {
					require.EqualValues(t, 1, result.ModifiedCount)
				}
			}
			var got bson.D
			require.NoError(t, collection.FindOne(ctx, bson.M{"_id": i}).Decode(&got))
			require.Equal(t, tc.after, got.Map()["rows"])
		})
	}
	// $ resolves to index 1 from the other array, which collides with the
	// explicitly addressed index even if the two operators differ.
	_, err := collection.UpdateOne(ctx, bson.M{"_id": 0, "other": 20}, bson.M{
		"$inc": bson.M{"rows.$.score": 1}, "$set": bson.M{"rows.1.score": 7},
	})
	var conflict mongo.ServerError
	require.ErrorAs(t, err, &conflict)
	require.True(t, conflict.HasErrorCode(40), "%v", err)

}
