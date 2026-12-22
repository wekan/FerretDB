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
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/FerretDB/FerretDB/integration/setup"
)

// TestAggregateExprFunction covers the $function aggregation expression
// operator, which runs a user-supplied JavaScript function against the
// evaluated argument expressions using the embedded goja engine.
func TestAggregateExprFunction(t *testing.T) {
	t.Parallel()

	ctx, collection := setup.Setup(t)

	doc := bson.D{
		{"_id", "doc1"},
		{"x", int32(3)},
		{"y", int32(4)},
		{"name", "ferret"},
	}

	_, err := collection.InsertOne(ctx, doc)
	require.NoError(t, err)

	t.Run("Positive", func(t *testing.T) {
		t.Parallel()

		for name, tc := range map[string]struct {
			expr any    // computed expression for field "r"
			res  bson.D // expected single result document
		}{
			"BareNumber":     {expr: bson.D{{"$function", bson.D{{"body", "123"}, {"args", bson.A{}}, {"lang", "js"}}}}, res: bson.D{{"r", float64(123)}}},
			"BareExpression": {expr: bson.D{{"$function", bson.D{{"body", "arguments[0]+1;"}, {"args", bson.A{"$x"}}, {"lang", "js"}}}}, res: bson.D{{"r", float64(4)}}},
			"Statements":     {expr: bson.D{{"$function", bson.D{{"body", "var a=1;return a+1;"}, {"args", bson.A{}}, {"lang", "js"}}}}, res: bson.D{{"r", float64(2)}}},
			"Add": {
				expr: bson.D{{"$function", bson.D{
					{"body", "function(a, b) { return a + b; }"},
					{"args", bson.A{"$x", "$y"}},
					{"lang", "js"},
				}}},
				res: bson.D{{"r", float64(7)}},
			},
			"CodeBody": {
				expr: bson.D{{"$function", bson.D{
					{"body", primitive.JavaScript("function(a, b) { return String(a + b); }")},
					{"args", bson.A{"$x", "$y"}},
					{"lang", "js"},
				}}},
				res: bson.D{{"r", "7"}},
			},
			"Multiply": {
				expr: bson.D{{"$function", bson.D{
					{"body", "function(a, b) { return a * b; }"},
					{"args", bson.A{"$x", "$y"}},
					{"lang", "js"},
				}}},
				res: bson.D{{"r", float64(12)}},
			},
			"StringConcat": {
				expr: bson.D{{"$function", bson.D{
					{"body", "function(s) { return s + '!'; }"},
					{"args", bson.A{"$name"}},
					{"lang", "js"},
				}}},
				res: bson.D{{"r", "ferret!"}},
			},
			"NoArgs": {
				expr: bson.D{{"$function", bson.D{
					{"body", "function() { return 42; }"},
					{"args", bson.A{}},
					{"lang", "js"},
				}}},
				res: bson.D{{"r", float64(42)}},
			},
			"BoolResult": {
				expr: bson.D{{"$function", bson.D{
					{"body", "function(a, b) { return a < b; }"},
					{"args", bson.A{"$x", "$y"}},
					{"lang", "js"},
				}}},
				res: bson.D{{"r", true}},
			},
		} {
			name, tc := name, tc
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				pipeline := bson.A{
					bson.D{{"$project", bson.D{{"_id", false}, {"r", tc.expr}}}},
				}

				cursor, err := collection.Aggregate(ctx, pipeline)
				require.NoError(t, err)
				defer cursor.Close(ctx)

				var res []bson.D
				err = cursor.All(ctx, &res)
				require.NoError(t, err)
				require.Equal(t, []bson.D{tc.res}, res)
			})
		}
	})

	t.Run("Negative", func(t *testing.T) {
		t.Parallel()

		for name, tc := range map[string]struct {
			expr any // computed expression that must fail
		}{
			"MissingBody": {
				expr: bson.D{{"$function", bson.D{
					{"args", bson.A{"$x"}},
					{"lang", "js"},
				}}},
			},
			"WrongLang": {
				expr: bson.D{{"$function", bson.D{
					{"body", "function() { return 1; }"},
					{"args", bson.A{}},
					{"lang", "python"},
				}}},
			},
			"BodyThrows": {
				expr: bson.D{{"$function", bson.D{
					{"body", "function() { throw new Error('boom'); }"},
					{"args", bson.A{}},
					{"lang", "js"},
				}}},
			},
			"InvalidSyntax": {
				expr: bson.D{{"$function", bson.D{
					{"body", "function("},
					{"args", bson.A{}},
					{"lang", "js"},
				}}},
			},
		} {
			name, tc := name, tc
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				pipeline := bson.A{
					bson.D{{"$project", bson.D{{"_id", false}, {"r", tc.expr}}}},
				}

				cursor, err := collection.Aggregate(ctx, pipeline)
				if err == nil {
					// error may surface while draining the cursor
					err = cursor.All(ctx, &[]bson.D{})
					cursor.Close(ctx)
				}

				require.Error(t, err)
			})
		}
	})
}

func TestJavaScriptOperationDeadline(t *testing.T) {
	t.Parallel()
	setup.SkipForMongoDB(t, "FerretDB JavaScript runtime cancellation")
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{Key: "value", Value: 1}})
	require.NoError(t, err)

	// Bound the loop in the script as well, so a failed assertion cannot leave
	// the embedded runtime stuck indefinitely.
	const busy = "const deadline = Date.now() + 1500; while (Date.now() < deadline) {}"
	const predicate = "function() { " + busy + " return true; }"
	const getter = "function() { return { get value() { " + busy + " return 1; } }; }"
	function := func(body string) bson.D {
		return bson.D{{Key: "$function", Value: bson.D{
			{Key: "body", Value: body}, {Key: "args", Value: bson.A{}}, {Key: "lang", Value: "js"},
		}}}
	}
	aggregate := func(stage bson.D) bson.D {
		return bson.D{
			{Key: "aggregate", Value: collection.Name()},
			{Key: "pipeline", Value: bson.A{stage}},
			{Key: "cursor", Value: bson.D{}},
			{Key: "maxTimeMS", Value: int32(30)},
		}
	}
	accumulator := func(callback, body string) bson.M {
		spec := bson.M{
			"init":           "function() { return 0; }",
			"accumulate":     "function(state) { return state + 1; }",
			"accumulateArgs": bson.A{},
			"merge":          "function(left, right) { return left + right; }",
			"finalize":       "function(state) { return state; }",
			"lang":           "js",
		}
		spec[callback] = body
		return bson.M{"$accumulator": spec}
	}
	group := func(callback, body string) bson.D {
		return aggregate(bson.D{{Key: "$group", Value: bson.M{
			"_id": nil, "result": accumulator(callback, body),
		}}})
	}
	for name, command := range map[string]bson.D{
		"where": {
			{Key: "find", Value: collection.Name()},
			{Key: "filter", Value: bson.D{{Key: "$where", Value: predicate}}},
			{Key: "maxTimeMS", Value: int32(30)},
		},
		"function":                  aggregate(bson.D{{Key: "$project", Value: bson.D{{Key: "result", Value: function(predicate)}}}}),
		"getter":                    aggregate(bson.D{{Key: "$project", Value: bson.D{{Key: "result", Value: function(getter)}}}}),
		"match":                     aggregate(bson.D{{Key: "$match", Value: bson.D{{Key: "$expr", Value: function(predicate)}}}}),
		"groupKey":                  aggregate(bson.D{{Key: "$group", Value: bson.M{"_id": function(predicate)}}}),
		"accumulatorInit":           group("init", predicate),
		"accumulatorUpdate":         group("accumulate", predicate),
		"accumulatorFinalizeGetter": group("finalize", getter),
		"bucketAutoAccumulator": aggregate(bson.D{{Key: "$bucketAuto", Value: bson.M{
			"groupBy": "$value", "buckets": 1,
			"output": bson.M{"result": accumulator("accumulate", predicate)},
		}}}),
	} {
		t.Run(name, func(t *testing.T) {
			commandCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			err := collection.Database().RunCommand(commandCtx, command).Err()
			var commandError mongo.CommandError
			require.ErrorAs(t, err, &commandError)
			require.EqualValues(t, 50, commandError.Code)
		})
	}
}

func TestOrdinaryCursorCumulativeMaxTimeMS(t *testing.T) {
	t.Parallel()
	setup.SkipForMongoDB(t, "FerretDB ordinary cursor deadline and JavaScript")
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{bson.M{"v": 1}, bson.M{"v": 2}, bson.M{"v": 3}})
	require.NoError(t, err)

	// Two documents fit the budget, but a third document exceeds it.
	const limitMS = 500
	const callback = "function() { const end = Date.now() + 190; while (Date.now() < end) {} return true; }"
	for name, command := range map[string]bson.D{
		"find": {
			{Key: "find", Value: collection.Name()},
			{Key: "filter", Value: bson.M{"$where": callback}},
			{Key: "batchSize", Value: 0}, {Key: "maxTimeMS", Value: limitMS},
		},
		"aggregate": {
			{Key: "aggregate", Value: collection.Name()},
			{Key: "pipeline", Value: bson.A{bson.M{"$project": bson.M{
				"result": bson.M{"$function": bson.M{"body": callback, "args": bson.A{}, "lang": "js"}},
			}}}},
			{Key: "cursor", Value: bson.M{"batchSize": 0}}, {Key: "maxTimeMS", Value: limitMS},
		},
	} {
		t.Run(name, func(t *testing.T) {
			var batch struct {
				Cursor struct {
					ID         int64
					FirstBatch []bson.M
					NextBatch  []bson.M
				}
			}
			db := collection.Database()
			require.NoError(t, db.RunCommand(ctx, command).Decode(&batch))
			require.NotZero(t, batch.Cursor.ID)
			require.Empty(t, batch.Cursor.FirstBatch)
			cursorID := batch.Cursor.ID
			getMore := bson.D{{Key: "getMore", Value: cursorID}, {Key: "collection", Value: collection.Name()}, {Key: "batchSize", Value: 1}}

			// The cursor remains usable after more than the original budget has
			// elapsed on the client between batches.
			time.Sleep((limitMS + 50) * time.Millisecond)
			for range 2 {
				require.NoError(t, db.RunCommand(ctx, getMore).Decode(&batch))
				require.Len(t, batch.Cursor.NextBatch, 1)
			}
			var commandError mongo.CommandError
			require.ErrorAs(t, db.RunCommand(ctx, getMore).Err(), &commandError)
			require.EqualValues(t, 50, commandError.Code)
			require.ErrorAs(t, db.RunCommand(ctx, getMore).Err(), &commandError)
			require.EqualValues(t, 43, commandError.Code)
		})
	}
}

func TestAggregateJavaScriptAccumulator(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"seed": 10, "v": 2},
		bson.M{"seed": 100, "v": 4},
		bson.M{"seed": 10, "v": 3},
	})
	require.NoError(t, err)
	spec := bson.M{
		"init":           "function(seed) { return {sum: seed, count: 0}; }",
		"initArgs":       bson.A{"$seed"},
		"accumulate":     "function(state, n) { state.sum += n; state.count++; return state; }",
		"accumulateArgs": bson.M{"$concatArrays": bson.A{bson.A{"$v"}, bson.A{}}},
		"merge":          "function(a, b) { return {sum: a.sum + b.sum, count: a.count + b.count}; }",
		"finalize":       "function(state) { return [state.sum, state.count]; }",
		"lang":           "js",
	}
	runGroup := func(spec bson.M) ([]bson.M, error) {
		t.Helper()
		cursor, err := collection.Aggregate(ctx, bson.A{
			bson.M{"$group": bson.M{"_id": bson.M{"seed": "$seed"}, "result": bson.M{"$accumulator": spec}}},
			bson.M{"$sort": bson.M{"_id.seed": 1}},
		})
		if err != nil {
			return nil, err
		}
		defer cursor.Close(ctx)
		var rows []bson.M
		err = cursor.All(ctx, &rows)
		return rows, err
	}

	rows, err := runGroup(spec)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	for i, want := range [][2]int{{15, 2}, {104, 1}} {
		values := rows[i]["result"].(bson.A)
		require.Len(t, values, len(want))
		for j := range want {
			require.EqualValues(t, want[j], values[j])
		}
	}

	codeSpec := make(bson.M, len(spec))
	for key, value := range spec {
		codeSpec[key] = value
	}
	for _, key := range []string{"init", "accumulate", "merge", "finalize"} {
		codeSpec[key] = primitive.JavaScript(spec[key].(string))
	}
	codeRows, err := runGroup(codeSpec)
	require.NoError(t, err)
	require.Equal(t, rows, codeRows)

	for _, tc := range []struct {
		field string
		value any
		code  int32
	}{
		{"init", "", 4544707},
		{"merge", "", 4544709},
		{"finalize", "$v", 4544701},
		{"accumulate", 1, 4544702},
		{"lang", "python", 4544705},
		{"initArgs", 1, 4544711},
		{"accumulateArgs", "$v", 4544712},
		{"unexpected", 1, 4544706},
	} {
		t.Run(tc.field, func(t *testing.T) {
			rejected := make(bson.M, len(spec))
			for key, val := range spec {
				rejected[key] = val
			}
			rejected[tc.field] = tc.value
			_, err := runGroup(rejected)
			var commandErr mongo.CommandError
			require.ErrorAs(t, err, &commandErr)
			require.Equal(t, tc.code, commandErr.Code)
		})
	}

	runBucketAuto := func(initArgs any, empty bool) ([]bson.M, error) {
		t.Helper()
		pipeline := bson.A{}
		if empty {
			pipeline = append(pipeline, bson.M{"$match": bson.M{"v": -1}})
		}
		pipeline = append(pipeline, bson.M{"$bucketAuto": bson.M{
			"groupBy": "$v", "buckets": 1, "output": bson.M{"sum": bson.M{"$accumulator": bson.M{
				"init": "function(seed) { return seed; }", "accumulate": "function(a,b) { return a+b; }",
				"merge": "function(a,b) { return a+b; }", "accumulateArgs": bson.A{"$v"},
				"initArgs": initArgs, "lang": "js",
			}}},
		}})
		cursor, err := collection.Aggregate(ctx, pipeline)
		if err != nil {
			return nil, err
		}
		defer cursor.Close(ctx)
		var rows []bson.M
		err = cursor.All(ctx, &rows)
		return rows, err
	}
	rows, err = runBucketAuto(bson.A{bson.M{"$add": bson.A{1, 2}}}, false)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.EqualValues(t, 12, rows[0]["sum"])

	_, err = runBucketAuto(bson.A{"$min"}, true)
	var commandErr mongo.CommandError
	require.ErrorAs(t, err, &commandErr)
	require.EqualValues(t, 4544714, commandErr.Code)
}

func TestAggregateJavaScriptBSON(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	d := primitive.DateTime(1609556645123)
	_, err := c.InsertOne(ctx, bson.D{{"_id", 1}, {"when", d}, {"obj", bson.D{{"z", d}, {"b", bson.A{d}}, {"a", 3}}}})
	require.NoError(t, err)
	for _, tc := range []struct {
		name, expr string
		want       any
	}{
		{"Date", "d", d},
		{"Methods", "new Date(d.getTime()+1000)", d + 1000},
		{"PreEpoch", "new Date(-123)", primitive.DateTime(-123)},
		{"InvalidDate", "new Date(NaN)", primitive.DateTime(0)},
		{"Native", "d instanceof Date && o.b[0] instanceof Date", true},
		{"FieldOrder", "Object.keys(o)", bson.A{"z", "b", "a"}},
		{"Nested", "{z:o.z, b:[o.b[0],undefined,null],a:o.a+2}", bson.D{{"z", d}, {"b", bson.A{d, primitive.Undefined{}, nil}}, {"a", float64(5)}}},
		{"LargeNumber", "2147483648", float64(2147483648)},
		{"Undefined", "undefined", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := bson.D{{"body", "function(d,o){return " + tc.expr + ";}"}, {"args", bson.A{"$when", "$obj"}}, {"lang", "js"}}
			cur, err := c.Aggregate(ctx, bson.A{bson.D{{"$project", bson.D{{"_id", 0}, {"r", bson.D{{"$function", spec}}}}}}})
			require.NoError(t, err)
			var rows []bson.D
			require.NoError(t, cur.All(ctx, &rows))
			require.Equal(t, []bson.D{{{"r", tc.want}}}, rows)
		})
	}
	t.Run("Accumulator", func(t *testing.T) {
		spec := bson.D{{"init", "function(){return new Date(0)}"}, {"accumulate", "function(state,d){return new Date(state.getTime()+d.getTime())}"}, {"accumulateArgs", bson.A{"$when"}}, {"merge", "function(a,b){return new Date(a.getTime()+b.getTime())}"}, {"finalize", "function(d){return new Date(d.getTime()+1)}"}, {"lang", "js"}}
		cur, err := c.Aggregate(ctx, bson.A{bson.D{{"$group", bson.D{{"_id", nil}, {"r", bson.D{{"$accumulator", spec}}}}}}})
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cur.All(ctx, &rows))
		require.Equal(t, []bson.M{{"_id": nil, "r": d + 1}}, rows)
	})
	t.Run("Where", func(t *testing.T) {
		var result bson.M
		require.NoError(t, c.FindOne(ctx, bson.D{{"$where", "function(){return this.when instanceof Date && this.when.getUTCFullYear()===2021;}"}}).Decode(&result))
		require.Equal(t, d, result["when"])
	})
}

func TestAggregateFunctionValidation(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.D{{"_id", 1}, {"values", bson.A{3, 4}}})
	require.NoError(t, err)
	spec := func(body, args any) bson.D { return bson.D{{"body", body}, {"args", args}, {"lang", "js"}} }
	add := "function(a,b){return a+b}"
	for _, tc := range []struct {
		name       string
		expression any
		code       int32
		runtime    bool
	}{
		{"NotObject", 1, 31260, false},
		{"Array", bson.A{spec(add, bson.A{})}, 31260, false},
		{"MissingBody", bson.D{}, 31261, false},
		{"BodyType", spec(1, bson.A{}), 31262, false},
		{"DynamicBody", spec("$values", bson.A{}), 31432, false},
		{"ComputedBody", spec(bson.D{{"$concat", bson.A{"1", "2"}}}, bson.A{}), 31432, false},
		{"MissingArgs", bson.D{{"body", add}}, 31263, false},
		{"MissingLanguage", bson.D{{"body", add}, {"args", bson.A{}}}, 31418, false},
		{"Language", bson.D{{"body", add}, {"args", bson.A{}}, {"lang", "python"}}, 31419, false},
		{"InvalidArgument", spec(add, bson.A{bson.D{{"$bogus", 1}}}), 168, false},
		{"Scalar", spec(add, 1), 31266, true},
		{"MissingField", spec(add, "$missing"), 31266, true},
		{"NullArgs", spec(add, nil), 31266, true},
		{"ArgumentError", spec(add, bson.D{{"$divide", bson.A{1, 0}}}), 2, true},
		{"CompileBeforeEvaluation", spec("function(", bson.D{{"$divide", bson.A{1, 0}}}), 139, true},
		{"ArgumentBeforeLanguage", bson.D{{"body", add}, {"args", bson.D{{"$bogus", 1}}}}, 168, false},
		{"CompileBeforeArgs", spec("function(", 1), 139, true},
		{"Throw", spec("function(){throw new Error('test')}", bson.A{}), 139, true},
		{"FieldArgs", spec(add, "$values"), 0, true},
		{"ComputedArgs", spec(bson.D{{"$literal", add}}, bson.D{{"$concatArrays", bson.A{bson.A{3}, bson.A{4}}}}), 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, id := range []int{0, 1} {
				cur, err := c.Aggregate(ctx, bson.A{bson.D{{"$match", bson.D{{"_id", id}}}}, bson.D{{"$project", bson.D{{"_id", 0}, {"r", bson.D{{"$function", tc.expression}}}}}}})
				var rows []bson.M
				if err == nil {
					err = cur.All(ctx, &rows)
				}
				if id == 0 && tc.runtime {
					require.NoError(t, err)
					require.Empty(t, rows)
					continue
				}
				if tc.code == 0 {
					require.NoError(t, err)
					require.Equal(t, []bson.M{{"r": float64(7)}}, rows)
					continue
				}
				var ce mongo.CommandError
				require.ErrorAs(t, err, &ce)
				require.Equal(t, tc.code, ce.Code, "%v", err)
			}
		})
	}
}

func TestAggregateJavaScriptWrappers(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	id, err := primitive.ObjectIDFromHex("64123456abcdef0123456789")
	require.NoError(t, err)
	bin := primitive.Binary{Subtype: 128, Data: []byte{0, 255, 1}}
	ts := primitive.Timestamp{T: 1700000000, I: 7}
	long := int64(9007199254740993)
	decimal, err := primitive.ParseDecimal128("12.340")
	require.NoError(t, err)
	_, err = c.InsertOne(ctx, bson.D{{"_id", id}, {"b", bin}, {"t", ts}, {"l", long}, {"d", decimal}})
	require.NoError(t, err)
	for _, tc := range []struct {
		name, expr string
		want       any
		code       int32
	}{
		{"Identity", "[o,b,t,l,d]", bson.A{id, bin, ts, long, decimal}, 0},
		{"Constructors", "[ObjectId(o.str),new BinData(b.type,b.base64()),Timestamp(t.t,t.i),new NumberLong(l.exactValueString),NumberDecimal('12.340'),NumberInt(3)]", bson.A{id, bin, ts, long, decimal, int32(3)}, 0},
		{"Prototypes", "[o instanceof ObjectId,b instanceof BinData,t instanceof Timestamp,l instanceof NumberLong,d instanceof NumberDecimal]", bson.A{true, true, true, true, true}, 0},
		{"ObjectId", "[o.str,o.valueOf(),o.equals(ObjectId(o.str)),o.equals(o.str),o.getTimestamp()]", bson.A{id.Hex(), id.Hex(), true, false, primitive.NewDateTimeFromTime(id.Timestamp())}, 0},
		{"Binary", "[b.hex(),b.base64(),b.subtype(),b.length(),b.type,b.len]", bson.A{"00ff01", "AP8B", float64(128), float64(3), float64(128), float64(3)}, 0},
		{"Timestamp", "[t.getTime(),t.getInc(),String(t)]", bson.A{float64(ts.T), float64(7), "Timestamp(1700000000, 7)"}, 0},
		{"TimestampUpdate", "(t.i=17,t)", primitive.Timestamp{T: ts.T, I: 17}, 0},
		{"Long", "[l.top,l.bottom,l.exactValueString,l.compare(NumberLong('9007199254740992')),String(l)]", bson.A{float64(2097152), float64(1), "9007199254740993", float64(1), `NumberLong("9007199254740993")`}, 0},
		{"DecimalExact", "[l,NumberInt(4),d].map(x=>NumberDecimal(x).toJSON().$numberDecimal)", bson.A{"9007199254740993", "4", "12.340"}, 0},
		{"DecimalNumbers", "[0,-0,1.1,5e-324,NaN,Infinity,-Infinity].map(x=>NumberDecimal(x).toJSON().$numberDecimal)", bson.A{"0", "-0", "1.10000000000000", "4.94065645841247E-324", "NaN", "Infinity", "-Infinity"}, 0},
		{"DecimalNull", "NumberDecimal(null)", nil, 2},
		{"DecimalBoolean", "NumberDecimal(true)", nil, 2},
		{"DecimalObject", "NumberDecimal({})", nil, 2},
		{"DecimalInexact", "NumberDecimal('1.23456789012345678901234567890123456')", nil, 2},
		{"Serialize", "JSON.stringify([o,b,t,l,d,NumberInt(3)])", `[{"$oid":"64123456abcdef0123456789"},{"$binary":"AP8B","$type":"128"},{"$timestamp":{"t":1700000000,"i":7}},{"$numberLong":"9007199254740993"},{"$numberDecimal":"12.340"},3]`, 0},
		{"ShellText", "[o,b,t,l,d,NumberInt(3)].every(x=>x.tojson()===String(x))", true, 0},
		{"Decimal", "String(d)", `NumberDecimal("12.340")`, 0},
		{"Plain", "({t:1,i:2})", bson.D{{"t", float64(1)}, {"i", float64(2)}}, 0},
		{"Limits", "[NumberLong('-9223372036854775808'),NumberLong('9223372036854775807'),Timestamp(4294967295,4294967295)]", bson.A{int64(-9223372036854775808), int64(9223372036854775807), primitive.Timestamp{T: 4294967295, I: 4294967295}}, 0},
		{"InvalidSubtype", "BinData('0','AQ==')", nil, 2},
		{"InvalidPayload", "BinData(0,123)", nil, 2},
		{"TimestampString", "Timestamp('1',2)", nil, 2},
		{"NumberIntArgs", "NumberInt(1,2)", nil, 2},
		{"NumberDecimalArgs", "NumberDecimal(1,2)", nil, 2},
		{"ShortId", "ObjectId('bad')", nil, 10448},
		{"InvalidHex", "ObjectId('zzzzzzzzzzzzzzzzzzzzzzzz')", nil, 10430},
		{"InvalidBase64", "BinData(0,'???')", nil, 10270},
		{"InvalidTime", "Timestamp(-1,1)", nil, 2},
		{"InvalidLong", "NumberLong('bad')", nil, 2},
		{"InvalidDecimal", "NumberDecimal('bad')", nil, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := bson.D{{"body", "function(o,b,t,l,d){return " + tc.expr + ";}"}, {"args", bson.A{"$_id", "$b", "$t", "$l", "$d"}}, {"lang", "js"}}
			cur, err := c.Aggregate(ctx, bson.A{bson.D{{"$project", bson.D{{"_id", 0}, {"r", bson.D{{"$function", spec}}}}}}})
			var rows []bson.D
			if err == nil {
				err = cur.All(ctx, &rows)
			}
			if tc.code != 0 {
				var ce mongo.CommandError
				require.ErrorAs(t, err, &ce)
				require.Equal(t, tc.code, ce.Code, "%v", err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, []bson.D{{{"r", tc.want}}}, rows)
		})
	}

	t.Run("Where", func(t *testing.T) {
		var row bson.M
		err := c.FindOne(ctx, bson.D{{"$where", "function(){return this._id instanceof ObjectId && this.b.hex()==='00ff01' && this.l.exactValueString==='9007199254740993'}"}}).Decode(&row)
		require.NoError(t, err)
		require.Equal(t, id, row["_id"])
	})
	t.Run("Accumulator", func(t *testing.T) {
		spec := bson.D{{"init", "function(){return NumberLong('0')}"}, {"accumulate", "function(state,x){return state.compare(x)<0?x:state}"}, {"accumulateArgs", bson.A{"$l"}}, {"merge", "function(a,b){return a.compare(b)<0?b:a}"}, {"finalize", "function(x){return NumberLong(x.exactValueString)}"}, {"lang", "js"}}
		cur, err := c.Aggregate(ctx, bson.A{bson.D{{"$group", bson.D{{"_id", nil}, {"r", bson.D{{"$accumulator", spec}}}}}}})
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cur.All(ctx, &rows))
		require.Equal(t, []bson.M{{"_id": nil, "r": long}}, rows)
	})
}

func TestAggregateJavaScriptTiming(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.D{{"a", 1}})
	require.NoError(t, err)
	_, err = c.DeleteMany(ctx, bson.D{})
	require.NoError(t, err)
	for _, phase := range []string{"Empty", "Populated"} {
		if phase == "Populated" {
			_, err = c.InsertOne(ctx, bson.D{{"a", 1}})
			require.NoError(t, err)
		}
		for _, callback := range []string{"where", "init", "accumulate", "merge", "finalize"} {
			for _, tc := range []struct {
				name, source string
				code         int32
			}{
				{"Syntax", "function(){", 139},
				{"Throw", "function(){throw Error(123)}", 139},
				{"Constructor", "function(){return ObjectId('bad')}", 10448},
			} {
				t.Run(phase+"/"+callback+"/"+tc.name, func(t *testing.T) {
					var cur *mongo.Cursor
					var err error
					if callback == "where" {
						cur, err = c.Find(ctx, bson.D{{"$where", tc.source}})
					} else {
						spec := bson.M{"init": "function(){return 1}", "accumulate": "function(s){return s}", "accumulateArgs": bson.A{}, "merge": "function(a){return a}", "lang": "js"}
						spec[callback] = tc.source
						cur, err = c.Aggregate(ctx, bson.A{bson.D{{"$group", bson.D{{"_id", nil}, {"r", bson.D{{"$accumulator", spec}}}}}}})
					}
					var rows []bson.D
					if err == nil {
						err = cur.All(ctx, &rows)
					}
					if phase == "Empty" && (callback != "where" || tc.name != "Syntax") || callback == "merge" {
						require.NoError(t, err)
						if phase == "Empty" {
							require.Empty(t, rows)
						} else {
							require.Len(t, rows, 1)
						}
						return
					}
					var ce mongo.CommandError
					require.ErrorAs(t, err, &ce)
					require.Equal(t, tc.code, ce.Code, "%v", err)
				})
			}
		}
	}
	for _, source := range []any{"return this.a===1", "this.a===1;", primitive.JavaScript("function(){return this.a===1}")} {
		require.NoError(t, c.FindOne(ctx, bson.D{{"$where", source}}).Err())
	}
}

func TestJavaScriptLocaleCollation(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{
		bson.M{"_id": 1, "name": "École", "key": "Item2"},
		bson.M{"_id": 2, "name": "ECOLE", "key": "Item10"},
	})
	require.NoError(t, err)
	locale := &options.Collation{Locale: "en", Strength: 1, NumericOrdering: true}
	fn := func(body string, args ...any) bson.M {
		return bson.M{"$function": bson.M{"body": body, "args": bson.A(args), "lang": "js"}}
	}
	eq := bson.M{"$eq": bson.A{"$name", "ecole"}}
	lt := bson.M{"$lt": bson.A{"$key", "item10"}}
	identity := fn("function(s){return s}", "$name")
	run := func(stages ...bson.M) []bson.M {
		t.Helper()
		cur, err := c.Aggregate(ctx, stages, options.Aggregate().SetCollation(locale))
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cur.All(ctx, &rows))
		return rows
	}
	rows := run(bson.M{"$sort": bson.M{"_id": 1}}, bson.M{"$project": bson.M{
		"original": identity, "outside": bson.M{"$eq": bson.A{identity, "ecole"}},
		"inside": fn("function(s, same, first){return [s === 'ecole',same,first]}", "$name", eq, lt),
	}})
	require.Len(t, rows, 2)
	for i, name := range []string{"École", "ECOLE"} {
		require.Equal(t, name, rows[i]["original"])
		require.Equal(t, true, rows[i]["outside"])
		require.Equal(t, bson.A{false, true, i == 0}, rows[i]["inside"])
	}
	acc := bson.M{"init": "function(ok){return ok ? 10 : 0}", "initArgs": bson.A{eq},
		"accumulate": "function(n,first){return first ? n+1 : n}", "accumulateArgs": bson.A{lt},
		"merge": "function(a,b){return a+b}", "lang": "js"}
	rows = run(bson.M{"$group": bson.M{"_id": bson.M{"name": identity}, "n": bson.M{"$accumulator": acc}}})
	require.Len(t, rows, 1)
	require.EqualValues(t, 11, rows[0]["n"])
	var doc bson.M
	require.NoError(t, c.FindOne(ctx, bson.M{"name": "ecole", "$where": "function(){return this.name === 'ECOLE'}"}, options.FindOne().SetCollation(locale)).Decode(&doc))
	require.EqualValues(t, 2, doc["_id"])
}
