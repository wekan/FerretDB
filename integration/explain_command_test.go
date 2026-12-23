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
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/FerretDB/FerretDB/integration/setup"
)

func TestExplainCommandQueryErrors(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)

	for name, tc := range map[string]struct { //nolint:vet // used for testing only
		command bson.D // required, command to run

		err        *mongo.CommandError // required, expected error from MongoDB
		altMessage string              // optional, alternative error message for FerretDB, ignored if empty
		skip       string              // optional, skip test with a specified reason
	}{
		"LimitDocument": {
			command: bson.D{
				{"explain", bson.D{
					{"find", collection.Name()},
					{"limit", bson.D{}},
				}},
			},
			err: &mongo.CommandError{
				Code:    14,
				Name:    "TypeMismatch",
				Message: "BSON field 'FindCommandRequest.limit' is the wrong type 'object', expected types '[long, int, decimal, double']",
			},
			altMessage: "BSON field 'limit' is the wrong type 'object', expected type 'long'",
		},
		"LimitNegative": {
			command: bson.D{
				{"explain", bson.D{
					{"find", collection.Name()},
					{"limit", int64(-1)},
				}},
			},
			err: &mongo.CommandError{
				Code:    51024,
				Name:    "Location51024",
				Message: "BSON field 'limit' value must be >= 0, actual value '-1'",
			},
		},
		"SkipDocument": {
			command: bson.D{
				{"explain", bson.D{
					{"find", collection.Name()},
					{"skip", bson.D{}},
				}},
			},
			err: &mongo.CommandError{
				Code:    14,
				Name:    "TypeMismatch",
				Message: "BSON field 'FindCommandRequest.skip' is the wrong type 'object', expected types '[long, int, decimal, double']",
			},
			altMessage: "BSON field 'skip' is the wrong type 'object', expected type 'long'",
		},
		"SkipNegative": {
			command: bson.D{
				{"explain", bson.D{
					{"find", collection.Name()},
					{"skip", int64(-1)},
				}},
			},
			err: &mongo.CommandError{
				Code:    51024,
				Name:    "Location51024",
				Message: "BSON field 'skip' value must be >= 0, actual value '-1'",
			},
		},
	} {
		name, tc := name, tc
		t.Run(name, func(t *testing.T) {
			if tc.skip != "" {
				t.Skip(tc.skip)
			}

			t.Parallel()

			require.NotNil(t, tc.command, "command must not be nil")
			require.NotNil(t, tc.err, "err must not be nil")

			var res bson.D
			err := collection.Database().RunCommand(ctx, tc.command).Decode(&res)

			assert.Nil(t, res)
			AssertEqualAltCommandError(t, *tc.err, tc.altMessage, err)
		})
	}
}

func TestExplainNonExistentCollection(t *testing.T) {
	t.Parallel()

	ctx, collection := setup.Setup(t)

	var res bson.D
	err := collection.Database().RunCommand(ctx, bson.D{
		{"explain", bson.D{
			{"find", "non-existent"},
		}},
	}).Decode(&res)

	assert.NoError(t, err)
	assert.NotNil(t, res)
}

func TestExplainLimitInt(t *testing.T) {
	t.Parallel()

	ctx, collection := setup.Setup(t)

	var res bson.D
	err := collection.Database().RunCommand(ctx, bson.D{
		{"explain", bson.D{
			{"find", collection.Name()},
			{"limit", int32(1)},
		}},
	}).Decode(&res)

	assert.NoError(t, err)
	assert.NotNil(t, res)
}

// TestExplainQueryOption covers the query used by count and distinct.
func TestExplainQueryOption(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"_id", "matching"}})
	require.NoError(t, err)

	for _, command := range []bson.D{
		{{"count", collection.Name()}},
		{{"distinct", collection.Name()}, {"key", "_id"}},
	} {
		t.Run(command[0].Key, func(t *testing.T) {
			t.Parallel()
			valid := append(append(bson.D{}, command...), bson.E{Key: "query", Value: bson.D{{"_id", "matching"}}})
			var res bson.M
			err := collection.Database().RunCommand(ctx, bson.D{{"explain", valid}, {"verbosity", "queryPlanner"}}).Decode(&res)
			require.NoError(t, err)
			require.Contains(t, res, "queryPlanner")
			if setup.IsSQLite(t) {
				require.Equal(t, !setup.PushdownDisabled(), res["filterPushdown"])
			}

			invalid := append(append(bson.D{}, command...), bson.E{Key: "query", Value: "invalid"})
			err = collection.Database().RunCommand(ctx, bson.D{{"explain", invalid}, {"verbosity", "queryPlanner"}}).Err()
			var cmdErr mongo.CommandError
			require.ErrorAs(t, err, &cmdErr)
			require.EqualValues(t, 14, cmdErr.Code)
		})
	}
}

// TestExplainVerbosity checks top-level mode validation independently of plan details.
func TestExplainVerbosity(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	for _, tc := range []struct {
		name     string
		mode     bson.E
		code     int32
		codeName string
	}{
		{name: "Default"},
		{name: "Null", mode: bson.E{Key: "verbosity", Value: nil}},
		{name: "Planner", mode: bson.E{Key: "verbosity", Value: "queryPlanner"}},
		{name: "Statistics", mode: bson.E{Key: "verbosity", Value: "executionStats"}},
		{name: "AllPlans", mode: bson.E{Key: "verbosity", Value: "allPlansExecution"}},
		{name: "Unknown", mode: bson.E{Key: "verbosity", Value: "invalid"}, code: 2, codeName: "BadValue"},
		{name: "Empty", mode: bson.E{Key: "verbosity", Value: ""}, code: 2, codeName: "BadValue"},
		{name: "NonString", mode: bson.E{Key: "verbosity", Value: int32(1)}, code: 14, codeName: "TypeMismatch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			request := bson.D{{"explain", bson.D{{"find", collection.Name()}}}}
			if tc.mode.Key != "" {
				request = append(request, tc.mode)
			}
			var res bson.M
			err := collection.Database().RunCommand(ctx, request).Decode(&res)
			if tc.code == 0 {
				require.NoError(t, err)
				require.Contains(t, res, "queryPlanner")
				return
			}
			var cmdErr mongo.CommandError
			require.ErrorAs(t, err, &cmdErr)
			require.Equal(t, tc.code, cmdErr.Code)
			require.Equal(t, tc.codeName, cmdErr.Name)
			require.Contains(t, cmdErr.Message, "explain.verbosity")
		})
	}
}

// TestExplainFindExecutionStats verifies that explain consumes the complete result
// without following the requested wire batch size or returning a cursor.
func TestExplainFindExecutionStats(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", 1}, {"group", "a"}},
		bson.D{{"_id", 2}, {"group", "a"}},
		bson.D{{"_id", 3}, {"group", "a"}},
		bson.D{{"_id", 4}, {"group", "b"}},
	})
	require.NoError(t, err)

	for _, tc := range []struct {
		name    string
		options bson.D
		count   int64
	}{
		{name: "All", count: 4},
		{name: "Limit", options: bson.D{{"limit", 1}}, count: 1},
		{name: "FilterSkipSortLimit", options: bson.D{
			{"filter", bson.D{{"group", "a"}}},
			{"skip", 1}, {"sort", bson.D{{"_id", -1}}}, {"limit", 5},
			{"projection", bson.D{{"_id", 0}, {"group", 1}}},
		}, count: 2},
		{name: "Missing", options: bson.D{{"filter", bson.D{{"_id", 5}}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			find := append(bson.D{{"find", collection.Name()}, {"batchSize", 0}}, tc.options...)
			for _, mode := range []string{"queryPlanner", "executionStats", "allPlansExecution", ""} {
				request := bson.D{{"explain", find}}
				if mode != "" {
					request = append(request, bson.E{Key: "verbosity", Value: mode})
				}
				var res struct {
					Stats *struct {
						Success  bool  `bson:"executionSuccess"`
						Returned int64 `bson:"nReturned"`
						Millis   int64 `bson:"executionTimeMillis"`
					} `bson:"executionStats"`
					Cursor bson.Raw `bson:"cursor"`
				}
				err := collection.Database().RunCommand(ctx, request).Decode(&res)
				require.NoError(t, err, "mode %q", mode)
				require.Empty(t, res.Cursor)
				if mode == "queryPlanner" {
					require.Nil(t, res.Stats)
					continue
				}
				require.NotNil(t, res.Stats, "mode %q", mode)
				require.True(t, res.Stats.Success)
				require.Equal(t, tc.count, res.Stats.Returned)
				require.GreaterOrEqual(t, res.Stats.Millis, int64(0))
			}
		})
	}
}

// TestExplainCountExecutionStats compares count-stage statistics with count results.
func TestExplainCountExecutionStats(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", 1}, {"group", "a"}},
		bson.D{{"_id", 2}, {"group", "a"}},
		bson.D{{"_id", 3}, {"group", "a"}},
		bson.D{{"_id", 4}, {"group", "b"}},
	})
	require.NoError(t, err)

	for _, tc := range []struct {
		name    string
		options bson.D
		counted int64
		skipped int64
	}{
		{name: "All", counted: 4},
		{name: "FastSkipLimit", options: bson.D{{"skip", 1}, {"limit", 1}}, counted: 1, skipped: 1},
		{name: "FilteredSkipLimit", options: bson.D{
			{"query", bson.D{{"group", "a"}}}, {"skip", 1}, {"limit", 1},
		}, counted: 1, skipped: 1},
		{name: "FilteredSkipPastEnd", options: bson.D{
			{"query", bson.D{{"group", "a"}}}, {"skip", 10},
		}, skipped: 3},
		{name: "NoMatch", options: bson.D{{"query", bson.D{{"_id", 5}}}}},
		{name: "MissingCollection"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			name := collection.Name()
			if tc.name == "MissingCollection" {
				name += "_missing"
			}
			count := append(bson.D{{"count", name}}, tc.options...)
			var result struct{ N int64 }
			err := collection.Database().RunCommand(ctx, count).Decode(&result)
			require.NoError(t, err)
			require.Equal(t, tc.counted, result.N)

			for _, mode := range []string{"queryPlanner", "executionStats", "allPlansExecution"} {
				var res struct {
					Stats *struct {
						Success  bool  `bson:"executionSuccess"`
						Returned int64 `bson:"nReturned"`
						Millis   int64 `bson:"executionTimeMillis"`
						Stage    struct {
							Counted int64 `bson:"nCounted"`
							Skipped int64 `bson:"nSkipped"`
						} `bson:"executionStages"`
					} `bson:"executionStats"`
				}
				err := collection.Database().RunCommand(ctx, bson.D{{"explain", count}, {"verbosity", mode}}).Decode(&res)
				require.NoError(t, err, "mode %q", mode)
				if mode == "queryPlanner" {
					require.Nil(t, res.Stats)
					continue
				}
				require.NotNil(t, res.Stats, "mode %q", mode)
				require.True(t, res.Stats.Success)
				require.Zero(t, res.Stats.Returned)
				require.GreaterOrEqual(t, res.Stats.Millis, int64(0))
				require.Equal(t, tc.counted, res.Stats.Stage.Counted)
				require.Equal(t, tc.skipped, res.Stats.Stage.Skipped)
			}
		})
	}
}

// TestExplainDistinctExecutionStats distinguishes plan output from unique values.
func TestExplainDistinctExecutionStats(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", 1}, {"group", "a"}, {"obj", bson.D{{"key", 1}}}},
		bson.D{{"_id", 2}, {"group", "a"}, {"obj", bson.D{{"key", 1}}}},
		bson.D{{"_id", 3}, {"group", "a"}, {"obj", bson.D{{"key", bson.A{1, 2, 3}}}}},
		bson.D{{"_id", 4}, {"group", "b"}},
	})
	require.NoError(t, err)

	for _, tc := range []struct {
		name     string
		filter   bson.D
		returned int64
		values   int
	}{
		{name: "All", filter: bson.D{}, returned: 4, values: 3},
		{name: "Filtered", filter: bson.D{{"group", "a"}}, returned: 3, values: 3},
		{name: "DuplicateValues", filter: bson.D{{"_id", bson.D{{"$in", bson.A{1, 2}}}}}, returned: 2, values: 1},
		{name: "Empty", filter: bson.D{{"group", "c"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			values, err := collection.Distinct(ctx, "obj.key", tc.filter)
			require.NoError(t, err)
			require.Len(t, values, tc.values)

			command := bson.D{{"distinct", collection.Name()}, {"key", "obj.key"}}
			if tc.filter != nil {
				command = append(command, bson.E{Key: "query", Value: tc.filter})
			}
			for _, mode := range []string{"queryPlanner", "executionStats", "allPlansExecution"} {
				var res struct {
					Stats *struct {
						Success  bool  `bson:"executionSuccess"`
						Returned int64 `bson:"nReturned"`
						Millis   int64 `bson:"executionTimeMillis"`
					} `bson:"executionStats"`
				}
				err := collection.Database().RunCommand(ctx, bson.D{{"explain", command}, {"verbosity", mode}}).Decode(&res)
				require.NoError(t, err, "mode %q", mode)
				if mode == "queryPlanner" {
					require.Nil(t, res.Stats)
					continue
				}
				require.NotNil(t, res.Stats, "mode %q", mode)
				require.True(t, res.Stats.Success)
				require.Equal(t, tc.returned, res.Stats.Returned)
				require.GreaterOrEqual(t, res.Stats.Millis, int64(0))
			}
		})
	}
}

// TestExplainCandidatesRead measures storage candidates before residual filters and limits.
func TestExplainCandidatesRead(t *testing.T) {
	t.Parallel()
	if setup.IsMongoDB(t) {
		t.Skip("FerretDB execution statistic")
	}
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", 1}, {"group", "a"}},
		bson.D{{"_id", 2}, {"group", "a"}},
		bson.D{{"_id", 3}, {"group", "a"}},
		bson.D{{"_id", 4}, {"group", "b"}},
	})
	require.NoError(t, err)

	residual := bson.D{{"$expr", bson.D{{"$eq", bson.A{"$group", "b"}}}}}
	for _, tc := range []struct {
		name       string
		command    bson.D
		candidates int64
	}{
		{name: "FindResidual", command: bson.D{{"find", collection.Name()}, {"filter", residual}}, candidates: 4},
		{name: "FindLimited", command: bson.D{{"find", collection.Name()}, {"limit", 1}}, candidates: 1},
		{name: "FindMissing", command: bson.D{{"find", collection.Name() + "_missing"}}},
		{name: "CountResidual", command: bson.D{{"count", collection.Name()}, {"query", residual}}, candidates: 4},
		{name: "CountFast", command: bson.D{{"count", collection.Name()}}},
		{name: "DistinctResidual", command: bson.D{{"distinct", collection.Name()}, {"key", "group.value"}, {"query", residual}}, candidates: 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var res struct {
				Stats struct {
					Candidates *int64 `bson:"nCandidatesRead"`
				} `bson:"executionStats"`
			}
			err := collection.Database().RunCommand(ctx, bson.D{{"explain", tc.command}, {"verbosity", "executionStats"}}).Decode(&res)
			require.NoError(t, err)
			require.NotNil(t, res.Stats.Candidates)
			require.Equal(t, tc.candidates, *res.Stats.Candidates)
		})
	}
}

// TestExplainSQLiteIndexesUsed checks indexes selected by the SQL statement that runs.
func TestExplainSQLiteIndexesUsed(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) {
		t.Skip("SQLite execution plans")
	}
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", "first"}, {"group", "a"}, {"value", 1}},
		bson.D{{"_id", "second"}, {"group", "b"}, {"value", 2}},
	})
	require.NoError(t, err)
	const index = "group hashed"
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{"group", "hashed"}}, Options: options.Index().SetName(index),
	})
	require.NoError(t, err)

	filter := bson.D{{"group", "a"}}
	missing := bson.D{{"group", "missing"}}
	for _, tc := range []struct {
		name    string
		command bson.D
		indexes bson.A
	}{
		{name: "FindHashed", command: bson.D{{"find", collection.Name()}, {"filter", filter}}, indexes: bson.A{index}},
		{name: "FindNoMatch", command: bson.D{{"find", collection.Name()}, {"filter", missing}}, indexes: bson.A{index}},
		{name: "FindOrderedHashed", command: bson.D{{"find", collection.Name()}, {"filter", filter}, {"sort", bson.D{{"value", -1}}}}, indexes: bson.A{index}},
		{name: "FindByID", command: bson.D{{"find", collection.Name()}, {"filter", bson.D{{"_id", "first"}}}}, indexes: bson.A{"_id_"}},
		{name: "CountHashed", command: bson.D{{"count", collection.Name()}, {"query", filter}}, indexes: bson.A{index}},
		{name: "DistinctHashed", command: bson.D{{"distinct", collection.Name()}, {"query", filter}, {"key", "value"}}, indexes: bson.A{index}},
		{name: "FindResidual", command: bson.D{{"find", collection.Name()}, {"filter", bson.D{{"$expr", bson.D{{"$eq", bson.A{"$value", 1}}}}}}}, indexes: bson.A{}},
		{name: "CountScalar", command: bson.D{{"count", collection.Name()}}},
		{name: "FindMissing", command: bson.D{{"find", collection.Name() + "_missing"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var res struct {
				Stats bson.M `bson:"executionStats"`
			}
			err := collection.Database().RunCommand(ctx, bson.D{{"explain", tc.command}, {"verbosity", "executionStats"}}).Decode(&res)
			require.NoError(t, err)
			if tc.indexes == nil {
				require.NotContains(t, res.Stats, "indexesUsed")
			} else {
				require.Equal(t, tc.indexes, res.Stats["indexesUsed"])
			}
		})
	}
}

// TestExplainSQLIndexesUsed checks registered names in PostgreSQL and MySQL execution explains.
func TestExplainSQLIndexesUsed(t *testing.T) {
	t.Parallel()
	if !setup.IsPostgreSQL(t) && !setup.IsMySQL(t) {
		t.Skip("PostgreSQL and MySQL execution plans")
	}
	ctx, collection := setup.Setup(t)
	docs := make([]any, 1024)
	for i := range docs {
		docs[i] = bson.D{{"_id", fmt.Sprintf("key%04d", i)}, {"group", fmt.Sprintf("group%04d", i)}, {"value", i}}
	}
	_, err := collection.InsertMany(ctx, docs)
	require.NoError(t, err)
	const index = "group hashed"
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{"group", "hashed"}}, Options: options.Index().SetName(index),
	})
	require.NoError(t, err)

	filter := bson.D{{"group", "group0001"}}
	for _, tc := range []struct {
		name    string
		command bson.D
		indexes bson.A
	}{
		{name: "FindHashed", command: bson.D{{"find", collection.Name()}, {"filter", filter}}, indexes: bson.A{index}},
		{name: "CountHashed", command: bson.D{{"count", collection.Name()}, {"query", filter}}, indexes: bson.A{index}},
		{name: "DistinctHashed", command: bson.D{{"distinct", collection.Name()}, {"query", filter}, {"key", "value"}}, indexes: bson.A{index}},
		{name: "FindByID", command: bson.D{{"find", collection.Name()}, {"filter", bson.D{{"_id", "key0001"}}}}, indexes: bson.A{"_id_"}},
		{name: "FindScan", command: bson.D{{"find", collection.Name()}}, indexes: bson.A{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var res struct {
				Stats bson.M `bson:"executionStats"`
			}
			err := collection.Database().RunCommand(ctx, bson.D{{"explain", tc.command}, {"verbosity", "executionStats"}}).Decode(&res)
			require.NoError(t, err)
			require.Equal(t, tc.indexes, res.Stats["indexesUsed"])
		})
	}
}

// TestExplainAggregateExecutionStats covers complete read-only pipeline execution.
func TestExplainAggregateExecutionStats(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", 1}, {"group", "a"}},
		bson.D{{"_id", 2}, {"group", "a"}},
		bson.D{{"_id", 3}, {"group", "b"}},
	})
	require.NoError(t, err)

	t.Run("MissingCursor", func(t *testing.T) {
		t.Parallel()
		aggregate := bson.D{{"aggregate", collection.Name()}, {"pipeline", bson.A{}}}
		err := collection.Database().RunCommand(ctx, bson.D{{"explain", aggregate}, {"verbosity", "queryPlanner"}}).Err()
		var cmdErr mongo.CommandError
		require.ErrorAs(t, err, &cmdErr)
		require.EqualValues(t, 9, cmdErr.Code)
	})

	for _, tc := range []struct {
		name        string
		pipeline    bson.A
		count       int64
		stageCounts []int64
	}{
		{name: "All", pipeline: bson.A{}, count: 3},
		{name: "Filter", pipeline: bson.A{bson.D{{"$match", bson.D{{"group", "a"}}}}}, count: 2, stageCounts: []int64{2}},
		{name: "Group", pipeline: bson.A{bson.D{{"$group", bson.D{{"_id", "$group"}}}}}, count: 2, stageCounts: []int64{2}},
		{name: "GroupSortLimit", pipeline: bson.A{
			bson.D{{"$group", bson.D{{"_id", "$group"}}}},
			bson.D{{"$sort", bson.D{{"_id", 1}}}},
			bson.D{{"$limit", 1}},
		}, count: 1, stageCounts: []int64{2, 1, 1}},
		{name: "NoMatch", pipeline: bson.A{bson.D{{"$match", bson.D{{"group", "absent"}}}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, mode := range []string{"queryPlanner", "executionStats", "allPlansExecution"} {
				aggregate := bson.D{{"aggregate", collection.Name()}, {"pipeline", tc.pipeline}, {"cursor", bson.D{{"batchSize", 0}}}}
				var res struct {
					Stages []bson.M `bson:"stages"`
					Stats  *struct {
						Success  bool  `bson:"executionSuccess"`
						Returned int64 `bson:"nReturned"`
						Millis   int64 `bson:"executionTimeMillis"`
					} `bson:"executionStats"`
					Cursor bson.Raw `bson:"cursor"`
				}
				err := collection.Database().RunCommand(ctx, bson.D{{"explain", aggregate}, {"verbosity", mode}}).Decode(&res)
				require.NoError(t, err, "mode %q", mode)
				require.Empty(t, res.Cursor)
				if mode == "queryPlanner" {
					require.Nil(t, res.Stats)
					continue
				}
				if setup.IsMongoDB(t) && res.Stats == nil {
					require.NotEmpty(t, res.Stages)
					require.EqualValues(t, tc.count, res.Stages[len(res.Stages)-1]["nReturned"])
					continue
				}
				require.NotNil(t, res.Stats, "mode %q", mode)
				require.True(t, res.Stats.Success)
				require.Equal(t, tc.count, res.Stats.Returned)
				require.GreaterOrEqual(t, res.Stats.Millis, int64(0))
				if !setup.IsMongoDB(t) && tc.stageCounts != nil {
					require.Len(t, res.Stages, len(tc.stageCounts))
					for i, count := range tc.stageCounts {
						stageSpec := tc.pipeline[i].(bson.D)
						require.Contains(t, res.Stages[i], stageSpec[0].Key)
						require.EqualValues(t, count, res.Stages[i]["nReturned"])
						require.Contains(t, res.Stages[i], "executionTimeMillisEstimate")
					}
				}
			}
		})
	}
}

// TestExplainFacetExecutionStats checks independent counters for sibling branches.
func TestExplainFacetExecutionStats(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{bson.D{{"n", 1}}, bson.D{{"n", 2}}, bson.D{{"n", 3}}})
	require.NoError(t, err)

	pipeline := bson.A{bson.D{{"$facet", bson.D{
		{"selected", bson.A{
			bson.D{{"$match", bson.D{{"n", bson.D{{"$gte", 2}}}}}},
			bson.D{{"$limit", 1}},
		}},
		{"total", bson.A{bson.D{{"$count", "n"}}}},
	}}}}
	command := bson.D{{"aggregate", collection.Name()}, {"pipeline", pipeline}, {"cursor", bson.D{}}}
	for _, mode := range []string{"executionStats", "allPlansExecution"} {
		var res struct {
			Stages []struct {
				Facet    map[string][]bson.M `bson:"$facet"`
				Returned int64               `bson:"nReturned"`
			} `bson:"stages"`
		}
		err := collection.Database().RunCommand(ctx, bson.D{{"explain", command}, {"verbosity", mode}}).Decode(&res)
		require.NoError(t, err)
		require.NotEmpty(t, res.Stages)
		stage := res.Stages[len(res.Stages)-1]
		require.EqualValues(t, 1, stage.Returned)
		require.Contains(t, stage.Facet, "selected")
		require.Contains(t, stage.Facet, "total")
		for _, branch := range stage.Facet {
			require.NotEmpty(t, branch)
			last := branch[len(branch)-1]
			require.EqualValues(t, 1, last["nReturned"])
			require.Contains(t, last, "executionTimeMillisEstimate")
		}
		if !setup.IsMongoDB(t) {
			require.Len(t, stage.Facet["selected"], 2)
			require.Contains(t, stage.Facet["selected"][0], "$match")
			require.EqualValues(t, 1, stage.Facet["selected"][0]["nReturned"])
			require.Contains(t, stage.Facet["total"][0], "$count")
		}
	}
}

// TestExplainUnionExecutionStats checks both collection and inline union sources.
func TestExplainUnionExecutionStats(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	foreign := collection.Database().Collection(collection.Name() + "_foreign")
	_, err := collection.InsertOne(ctx, bson.D{{"n", 1}})
	require.NoError(t, err)
	_, err = foreign.InsertMany(ctx, []any{bson.D{{"n", 2}}, bson.D{{"n", 3}}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = foreign.Drop(ctx) })

	match := bson.D{{"$match", bson.D{{"n", 2}}}}
	for _, tc := range []struct {
		name   string
		spec   bson.D
		inline bool
	}{
		{name: "Collection", spec: bson.D{{"coll", foreign.Name()}, {"pipeline", bson.A{match}}}},
		{name: "Inline", inline: true, spec: bson.D{{"pipeline", bson.A{
			bson.D{{"$documents", bson.A{bson.D{{"n", 2}}, bson.D{{"n", 3}}}}},
			match,
		}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, limit := range []int{0, 1, 2} {
				pipeline := bson.A{bson.D{{"$unionWith", tc.spec}}}
				want := int64(2)
				if limit != 0 {
					pipeline = append(pipeline, bson.D{{"$limit", limit}})
					want = int64(limit)
				}
				command := bson.D{{"aggregate", collection.Name()}, {"pipeline", pipeline}, {"cursor", bson.D{}}}
				var res struct {
					Stages []struct {
						Union *struct {
							Pipeline []bson.M `bson:"pipeline"`
						} `bson:"$unionWith"`
						Returned int64 `bson:"nReturned"`
					} `bson:"stages"`
				}
				err := collection.Database().RunCommand(ctx, bson.D{{"explain", command}, {"verbosity", "executionStats"}}).Decode(&res)
				require.NoError(t, err)
				var found bool
				for _, stage := range res.Stages {
					if stage.Union == nil {
						continue
					}
					found = true
					require.Equal(t, want, stage.Returned)
					nested := stage.Union.Pipeline
					require.NotEmpty(t, nested)
					last := nested[len(nested)-1]
					if limit == 1 {
						require.NotContains(t, last, "nReturned")
					} else {
						require.EqualValues(t, 1, last["nReturned"])
						require.Contains(t, last, "executionTimeMillisEstimate")
					}
					if tc.inline {
						require.Len(t, nested, 5)
						for i, name := range []string{"$queue", "$project", "$unwind", "$replaceRoot"} {
							require.Contains(t, nested[i], name)
						}
						switch limit {
						case 0:
							require.EqualValues(t, 2, nested[2]["nReturned"])
						case 1:
							for _, source := range nested[:4] {
								require.NotContains(t, source, "nReturned")
							}
						case 2:
							sourceRows := 1
							if setup.IsMongoDB(t) {
								// The MongoDB union explain consumes the inline source through the match.
								sourceRows = 2
							}
							require.EqualValues(t, sourceRows, nested[2]["nReturned"])
						}
					}
				}
				require.True(t, found)
			}
			if tc.inline {
				command := bson.D{{"aggregate", collection.Name()}, {"pipeline", bson.A{bson.D{{"$unionWith", tc.spec}}}}, {"cursor", bson.D{}}}
				var plan struct {
					Stages []struct {
						Union *struct {
							Pipeline []bson.M
						} `bson:"$unionWith"`
					}
				}
				err := collection.Database().RunCommand(ctx, bson.D{{"explain", command}, {"verbosity", "queryPlanner"}}).Decode(&plan)
				require.NoError(t, err)
				var found bool
				for _, stage := range plan.Stages {
					if stage.Union == nil {
						continue
					}
					found = true
					require.Len(t, stage.Union.Pipeline, 5)
					require.Equal(t, bson.A{bson.M{}}, stage.Union.Pipeline[0]["$queue"])
					require.NotContains(t, stage.Union.Pipeline[2], "nReturned")
				}
				require.True(t, found)
			}

		})
	}
}

// TestExplainScopedInlineUnion verifies source counts across correlated invocations.
func TestExplainScopedInlineUnion(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{bson.D{{"n", 1}}, bson.D{{"n", 2}}})
	require.NoError(t, err)
	union := bson.D{{"$unionWith", bson.D{{"pipeline", bson.A{
		bson.D{{"$documents", bson.A{bson.D{{"n", "$$local"}}, bson.D{{"n", 0}}}}},
	}}}}}
	lookup := bson.D{{"$lookup", bson.D{
		{"as", "joined"}, {"let", bson.D{{"local", "$n"}}},
		{"pipeline", bson.A{bson.D{{"$documents", bson.A{}}}, union}},
	}}}
	command := bson.D{{"aggregate", collection.Name()}, {"pipeline", bson.A{lookup}}, {"cursor", bson.D{}}}
	var res struct{ Stages []bson.M }
	err = collection.Database().RunCommand(ctx, bson.D{{"explain", command}, {"verbosity", "executionStats"}}).Decode(&res)
	require.NoError(t, err)
	last := res.Stages[len(res.Stages)-1]
	lookupPipeline := last["$lookup"].(bson.M)["pipeline"].(bson.A)
	require.Contains(t, lookupPipeline[0].(bson.M), "$documents")
	if setup.IsMongoDB(t) {
		return
	}
	branch := lookupPipeline[1].(bson.M)["$unionWith"].(bson.M)["pipeline"].(bson.A)
	require.Len(t, branch, 4)
	for i, want := range []int{2, 2, 4, 4} {
		require.EqualValues(t, want, branch[i].(bson.M)["nReturned"])
	}
	project := branch[1].(bson.M)["$project"].(bson.M)
	require.Equal(t, bson.A{bson.M{"n": "$$local"}, bson.M{"n": int32(0)}}, project["_tempDocumentsField"])
}

// TestExplainLookupExecutionStats verifies counters accumulate across correlated invocations.
func TestExplainLookupExecutionStats(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{bson.D{{"n", 1}}, bson.D{{"n", 2}}})
	require.NoError(t, err)

	pipeline := bson.A{
		bson.D{{"$documents", bson.A{bson.D{{"n", 1}}, bson.D{{"n", 2}}}}},
		bson.D{{"$match", bson.D{{"$expr", bson.D{{"$eq", bson.A{"$n", "$$local"}}}}}}},
		bson.D{{"$lookup", bson.D{
			{"as", "nested"},
			{"pipeline", bson.A{bson.D{{"$documents", bson.A{bson.D{{"value", 1}}}}}}},
		}}},
	}
	lookup := bson.D{{"$lookup", bson.D{{"as", "joined"}, {"let", bson.D{{"local", "$n"}}}, {"pipeline", pipeline}}}}

	for _, limit := range []bool{false, true} {
		stages := bson.A{lookup}
		want := int64(2)
		if limit {
			stages = append(stages, bson.D{{"$limit", 1}})
			want = 1
		}
		command := bson.D{{"aggregate", collection.Name()}, {"pipeline", stages}, {"cursor", bson.D{}}}
		var res struct {
			Stages []bson.M `bson:"stages"`
		}
		err := collection.Database().RunCommand(ctx, bson.D{{"explain", command}, {"verbosity", "executionStats"}}).Decode(&res)
		require.NoError(t, err)
		var stage bson.M
		for _, candidate := range res.Stages {
			if candidate["$lookup"] != nil {
				stage = candidate
				break
			}
		}
		require.NotNil(t, stage)
		require.EqualValues(t, want, stage["nReturned"])
		if setup.IsMongoDB(t) {
			continue
		}

		foreign := stage["$lookup"].(bson.M)["pipeline"].(bson.A)
		require.Len(t, foreign, 3)
		require.EqualValues(t, want*2, foreign[0].(bson.M)["nReturned"])
		require.EqualValues(t, want, foreign[1].(bson.M)["nReturned"])
		require.EqualValues(t, want, foreign[2].(bson.M)["nReturned"])
		nested := foreign[2].(bson.M)["$lookup"].(bson.M)["pipeline"].(bson.A)
		require.Len(t, nested, 1)
		require.EqualValues(t, want, nested[0].(bson.M)["nReturned"])
		require.Contains(t, nested[0].(bson.M), "executionTimeMillisEstimate")
	}
}

// TestExplainLookupForeignDocumentsExamined checks storage reads are counted once per lookup.
func TestExplainLookupForeignDocumentsExamined(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	foreign := collection.Database().Collection(collection.Name() + "_foreign")
	t.Cleanup(func() { _ = foreign.Drop(ctx) })
	docs := []any{bson.D{{"n", 1}}, bson.D{{"n", 2}}}
	_, err := collection.InsertMany(ctx, docs)
	require.NoError(t, err)
	_, err = foreign.InsertMany(ctx, docs)
	require.NoError(t, err)

	match := bson.D{{"$match", bson.D{{"$expr", bson.D{{"$eq", bson.A{"$n", "$$local"}}}}}}}
	emptyForeign := collection.Name() + "_empty"
	require.NoError(t, collection.Database().CreateCollection(ctx, emptyForeign))
	t.Cleanup(func() { _ = collection.Database().Collection(emptyForeign).Drop(ctx) })

	for _, tc := range []struct {
		foreign               string
		emptyInput            bool
		docs, scans           int64
		mongoDocs, mongoScans int64
	}{
		{foreign: foreign.Name(), docs: 2, scans: 1, mongoDocs: 4, mongoScans: 2},
		{foreign: foreign.Name(), emptyInput: true},
		{foreign: emptyForeign, scans: 1, mongoScans: 2},
		{foreign: collection.Name() + "_missing"},
	} {
		stages := bson.A{}
		if tc.emptyInput {
			stages = append(stages, bson.D{{"$match", bson.D{{"n", -1}}}})
		}
		stages = append(stages, bson.D{{"$lookup", bson.D{
			{"from", tc.foreign}, {"as", "joined"},
			{"let", bson.D{{"local", "$n"}}}, {"pipeline", bson.A{match}},
		}}})
		command := bson.D{{"aggregate", collection.Name()}, {"pipeline", stages}, {"cursor", bson.D{}}}
		var res struct {
			Stages []bson.M `bson:"stages"`
		}
		err := collection.Database().RunCommand(ctx, bson.D{{"explain", command}, {"verbosity", "executionStats"}}).Decode(&res)
		require.NoError(t, err)
		var stage bson.M
		for _, candidate := range res.Stages {
			if candidate["$lookup"] != nil {
				stage = candidate
				break
			}
		}
		require.NotNil(t, stage)
		docsExamined, scans := tc.docs, tc.scans
		if setup.IsMongoDB(t) {
			docsExamined, scans = tc.mongoDocs, tc.mongoScans
		}
		require.EqualValues(t, docsExamined, stage["totalDocsExamined"], tc)
		require.EqualValues(t, scans, stage["collectionScans"], tc)
		require.EqualValues(t, 0, stage["totalKeysExamined"], tc)
		require.Empty(t, stage["indexesUsed"], tc)
	}
}

// TestExplainAggregateMetadataStats covers both synthesized source paths.
func TestExplainAggregateMetadataStats(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"_id", "sample"}})
	require.NoError(t, err)

	for _, source := range []bson.D{
		{{"$indexStats", bson.D{}}},
		{{"$collStats", bson.D{{"count", bson.D{}}}}},
	} {
		t.Run(source[0].Key, func(t *testing.T) {
			t.Parallel()
			command := bson.D{
				{"aggregate", collection.Name()},
				{"pipeline", bson.A{source, bson.D{{"$limit", 1}}}},
				{"cursor", bson.D{}},
			}
			var res struct {
				Stages []bson.M `bson:"stages"`
			}
			err := collection.Database().RunCommand(ctx, bson.D{{"explain", command}, {"verbosity", "executionStats"}}).Decode(&res)
			require.NoError(t, err)
			require.NotEmpty(t, res.Stages)
			require.Contains(t, res.Stages[0], source[0].Key)
			require.EqualValues(t, 1, res.Stages[0]["nReturned"])
			require.Contains(t, res.Stages[0], "executionTimeMillisEstimate")
		})
	}
}

// TestExplainAggregateWriteStages verifies that explain leaves the target collection alone.
func TestExplainAggregateWriteStages(t *testing.T) {
	t.Parallel()
	ctx, source := setup.Setup(t)
	target := source.Database().Collection(source.Name() + "_target")
	_, err := source.InsertOne(ctx, bson.D{{"_id", "source"}})
	require.NoError(t, err)
	_, err = target.InsertOne(ctx, bson.D{{"_id", "existing"}})
	require.NoError(t, err)

	for _, stage := range []string{"$out", "$merge"} {
		t.Run(stage, func(t *testing.T) {
			t.Parallel()
			sink := bson.D{{stage, target.Name()}}
			for _, prefix := range []bson.A{
				{},
				{bson.D{{"$match", bson.D{{"_id", "source"}}}}},
			} {
				aggregate := bson.D{
					{"aggregate", source.Name()},
					{"pipeline", append(append(bson.A{}, prefix...), sink)},
					{"cursor", bson.D{}},
				}
				var res struct {
					Stages []bson.M `bson:"stages"`
				}
				err := source.Database().RunCommand(ctx, bson.D{{"explain", aggregate}, {"verbosity", "executionStats"}}).Decode(&res)
				require.NoError(t, err)
				require.GreaterOrEqual(t, len(res.Stages), 2)
				require.Contains(t, res.Stages[len(res.Stages)-1], stage)
				require.EqualValues(t, 0, res.Stages[len(res.Stages)-1]["nReturned"])
				require.EqualValues(t, 1, res.Stages[len(res.Stages)-2]["nReturned"])
			}

			invalid := bson.D{
				{"aggregate", source.Name()},
				{"pipeline", bson.A{sink, bson.D{{"$limit", 1}}}},
				{"cursor", bson.D{}},
			}
			err := source.Database().RunCommand(ctx, bson.D{{"explain", invalid}, {"verbosity", "executionStats"}}).Err()
			var cmdErr mongo.CommandError
			require.ErrorAs(t, err, &cmdErr)
			require.EqualValues(t, 40601, cmdErr.Code)
			require.Equal(t, "Location40601", cmdErr.Name)

			count, err := target.CountDocuments(ctx, bson.D{})
			require.NoError(t, err)
			require.EqualValues(t, 1, count)
			require.NoError(t, target.FindOne(ctx, bson.D{{"_id", "existing"}}).Err())
		})
	}
}

// TestExplainAggregateWriteTargetValidation verifies that explain validates
// terminal stages even though execution stops before the write.
func TestExplainAggregateWriteTargetValidation(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	db := collection.Database()

	for _, tc := range []struct {
		name  string
		stage bson.D
		code  int32
	}{
		{"OutMissingDB", bson.D{{"$out", bson.D{{"coll", "target"}}}}, 40414},
		{"OutCollectionType", bson.D{{"$out", bson.D{{"db", db.Name()}, {"coll", 1}}}}, 14},
		{"OutUnknownField", bson.D{{"$out", bson.D{{"db", db.Name()}, {"coll", "target"}, {"typo", true}}}}, 40415},
		{"OutSystem", bson.D{{"$out", "system.target"}}, 17385},
		{"MergeMissingInto", bson.D{{"$merge", bson.D{}}}, 40414},
		{"MergeMissingCollection", bson.D{{"$merge", bson.D{{"into", bson.D{{"db", db.Name()}}}}}}, 5786801},
		{"MergeIntoType", bson.D{{"$merge", bson.D{{"into", 1}}}}, 51178},
		{"MergeUnknownField", bson.D{{"$merge", bson.D{{"into", "target"}, {"typo", true}}}}, 40415},
		{"MergeEmptyKeys", bson.D{{"$merge", bson.D{{"into", "target"}, {"on", bson.A{}}}}}, 51187},
		{"MergeKeyType", bson.D{{"$merge", bson.D{{"into", "target"}, {"on", bson.A{1}}}}}, 51134},
		{"MergeDuplicateKeys", bson.D{{"$merge", bson.D{{"into", "target"}, {"on", bson.A{"x", "x"}}}}}, 31465},
		{"MergeUnknownMode", bson.D{{"$merge", bson.D{{"into", "target"}, {"whenMatched", "typo"}}}}, 2},
		{"MergeIncompatibleModes", bson.D{{"$merge", bson.D{
			{"into", "target"}, {"whenMatched", "fail"}, {"whenNotMatched", "discard"},
		}}}, 51181},
		{"MergeLetWithoutPipeline", bson.D{{"$merge", bson.D{{"into", "target"}, {"let", bson.D{{"x", 1}}}}}}, 51199},
		{"MergeReservedNew", bson.D{{"$merge", bson.D{
			{"into", "target"}, {"whenMatched", bson.A{}}, {"let", bson.D{{"new", 1}}},
		}}}, 51273},
		{"MergePipelineNonDocument", bson.D{{"$merge", bson.D{
			{"into", "target"}, {"whenMatched", bson.A{1}},
		}}}, 14},
		{"MergePipelineUnknownStage", bson.D{{"$merge", bson.D{
			{"into", "target"}, {"whenMatched", bson.A{bson.D{{"$imaginary", bson.D{}}}}},
		}}}, 40324},
		{"MergePipelineUnknownVariable", bson.D{{"$merge", bson.D{
			{"into", "target"}, {"whenMatched", bson.A{bson.D{{"$set", bson.D{{"n", "$$unknown"}}}}}},
		}}}, 17276},
		{"MergePipelineDefaultNew", bson.D{{"$merge", bson.D{
			{"into", "target"}, {"whenMatched", bson.A{bson.D{{"$set", bson.D{{"n", "$$new.n"}}}}}},
		}}}, 0},
		{"MergePipelineScopedLet", bson.D{{"$merge", bson.D{
			{"into", "target"}, {"let", bson.D{{"fromSource", "$n"}}},
			{"whenMatched", bson.A{bson.D{{"$set", bson.D{{"n", "$$fromSource"}}}}}},
		}}}, 0},

		{"OutValidObject", bson.D{{"$out", bson.D{{"db", db.Name()}, {"coll", "target"}}}}, 0},
		{"MergeValidObject", bson.D{{"$merge", bson.D{
			{"into", bson.D{{"coll", "target"}}}, {"on", "_id"},
			{"whenMatched", "replace"}, {"whenNotMatched", "discard"},
		}}}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			aggregate := bson.D{{"aggregate", collection.Name()}, {"pipeline", bson.A{tc.stage}}, {"cursor", bson.D{}}}
			if tc.code != 0 {
				var cmdErr mongo.CommandError
				require.ErrorAs(t, db.RunCommand(ctx, aggregate).Err(), &cmdErr)
				require.Equal(t, tc.code, cmdErr.Code)
			}

			for _, mode := range []string{"queryPlanner", "executionStats"} {
				err := db.RunCommand(ctx, bson.D{{"explain", aggregate}, {"verbosity", mode}}).Err()
				if tc.code == 0 {
					require.NoError(t, err)
					continue
				}
				var cmdErr mongo.CommandError
				require.ErrorAs(t, err, &cmdErr)
				require.Equal(t, tc.code, cmdErr.Code)
			}
		})
	}
}

// TestAggregateWriteStagePosition verifies that write stages must be terminal.
func TestAggregateWriteStagePosition(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	for _, name := range []string{"$out", "$merge"} {
		pipeline := bson.A{
			bson.D{{name, "target"}},
			bson.D{{"$match", bson.D{}}},
		}
		command := bson.D{{"aggregate", collection.Name()}, {"pipeline", pipeline}, {"cursor", bson.D{}}}
		var cmdErr mongo.CommandError
		require.ErrorAs(t, collection.Database().RunCommand(ctx, command).Err(), &cmdErr)
		require.EqualValues(t, 40601, cmdErr.Code, name)
	}
}

// TestExplainMergeNestedScopes verifies that validation follows subpipelines
// without executing them or leaking declarations into sibling stages.
func TestExplainMergeNestedScopes(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)

	set := func(value string) bson.D { return bson.D{{"$set", bson.D{{"value", value}}}} }
	lookup := func(bindings bson.D, pipeline bson.A) bson.D {
		return bson.D{{"$lookup", bson.D{
			{"from", "foreign"}, {"as", "found"}, {"let", bindings}, {"pipeline", pipeline},
		}}}
	}
	parent := bson.D{{"local", "$$new.value"}}
	for _, tc := range []struct {
		name     string
		pipeline bson.A
		code     int32
	}{
		{name: "LookupLocal", pipeline: bson.A{lookup(parent, bson.A{set("$$local")})}},
		{name: "LookupInherited", pipeline: bson.A{lookup(parent, bson.A{set("$$new.value")})}},
		{name: "UnknownLookupVariable", pipeline: bson.A{lookup(parent, bson.A{set("$$missing")})}, code: 17276},
		{name: "LookupScopeDoesNotLeak", pipeline: bson.A{lookup(parent, bson.A{set("$$local")}), set("$$local")}, code: 17276},
		{name: "LookupSiblingBinding", pipeline: bson.A{
			lookup(bson.D{{"first", 1}, {"second", "$$first"}}, bson.A{set("$$second")}),
		}, code: 17276},
		{name: "FacetBranch", pipeline: bson.A{
			bson.D{{"$facet", bson.D{{"branch", bson.A{set("$$missing")}}}}},
		}, code: 17276},
		{name: "UnionPipeline", pipeline: bson.A{
			bson.D{{"$unionWith", bson.D{{"coll", "foreign"}, {"pipeline", bson.A{set("$$missing")}}}}},
		}, code: 17276},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			command := bson.D{
				{"aggregate", collection.Name()},
				{"pipeline", bson.A{bson.D{{"$merge", bson.D{{"into", "target"}, {"whenMatched", tc.pipeline}}}}}},
				{"cursor", bson.D{}},
			}
			err := collection.Database().RunCommand(ctx, bson.D{{"explain", command}, {"verbosity", "queryPlanner"}}).Err()
			if tc.code == 0 {
				require.NoError(t, err)
				return
			}
			var cmdErr mongo.CommandError
			require.ErrorAs(t, err, &cmdErr)
			require.Equal(t, tc.code, cmdErr.Code)
		})
	}
}

// TestExplainOutTimeSeries validates parse-time options without creating a destination.
func TestExplainOutTimeSeries(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	db := collection.Database()
	_, err := collection.InsertOne(ctx, bson.D{{"_id", "sample"}})
	require.NoError(t, err)

	for _, tc := range []struct {
		name string
		spec any
		code int32
	}{
		{name: "Null"},
		{name: "Valid", spec: bson.D{{"timeField", "t"}, {"metaField", "m"}, {"granularity", "minutes"}}},
		{name: "CustomBuckets", spec: bson.D{{"timeField", "t"}, {"bucketMaxSpanSeconds", 60}, {"bucketRoundingSeconds", 60}}},
		{name: "DeferredCrossFieldChecks", spec: bson.D{{"timeField", "t.path"}, {"bucketMaxSpanSeconds", 60}, {"bucketRoundingSeconds", 90}}},
		{name: "MissingTimeField", spec: bson.D{}, code: 40414},
		{name: "NullTimeField", spec: bson.D{{"timeField", nil}}, code: 40414},
		{name: "WrongType", spec: bson.D{{"timeField", 1}}, code: 14},
		{name: "BucketType", spec: bson.D{{"timeField", "t"}, {"bucketRoundingSeconds", "60"}}, code: 14},
		{name: "BucketRange", spec: bson.D{{"timeField", "t"}, {"bucketMaxSpanSeconds", 0}}, code: 2},
		{name: "Granularity", spec: bson.D{{"timeField", "t"}, {"granularity", "weeks"}}, code: 2},
		{name: "UnknownField", spec: bson.D{{"timeField", "t"}, {"typo", true}}, code: 40415},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			name := collection.Name() + "_" + tc.name
			aggregate := bson.D{
				{"aggregate", collection.Name()},
				{"pipeline", bson.A{bson.D{{"$out", bson.D{
					{"db", db.Name()}, {"coll", name}, {"timeseries", tc.spec},
				}}}}},
				{"cursor", bson.D{}},
			}
			for _, mode := range []string{"queryPlanner", "executionStats"} {
				err := db.RunCommand(ctx, bson.D{{"explain", aggregate}, {"verbosity", mode}}).Err()
				if tc.code == 0 {
					require.NoError(t, err)
				} else {
					var cmdErr mongo.CommandError
					require.ErrorAs(t, err, &cmdErr)
					require.Equal(t, tc.code, cmdErr.Code)
					if tc.name != "BucketRange" {
						require.Contains(t, cmdErr.Message, "timeseries")
					}
				}
			}
			names, err := db.ListCollectionNames(ctx, bson.D{{"name", name}})
			require.NoError(t, err)
			require.Empty(t, names)
		})
	}
}

// TestExplainMergeDestinationIndex checks exactly the destination metadata used
// to justify explicit merge keys.
func TestExplainMergeDestinationIndex(t *testing.T) {
	t.Parallel()
	ctx, source := setup.Setup(t)
	db := source.Database()
	_, err := source.InsertOne(ctx, bson.D{{"_id", "source"}, {"a", 1}, {"b", 2}})
	require.NoError(t, err)

	pair := bson.D{{"b", -1}, {"a", 1}}
	for _, tc := range []struct {
		name      string
		on        any
		index     *mongo.IndexModel
		wantError bool
	}{
		{name: "MissingCustomKey", on: "a", wantError: true},
		{name: "MissingDefaultKey", on: "_id"},
		{name: "NonUnique", on: "a", index: &mongo.IndexModel{Keys: bson.D{{"a", 1}}}, wantError: true},
		{name: "ExactCompound", on: bson.A{"a", "b"}, index: &mongo.IndexModel{
			Keys: pair, Options: options.Index().SetUnique(true),
		}},
		{name: "ExtraIndexKey", on: "a", index: &mongo.IndexModel{
			Keys: pair, Options: options.Index().SetUnique(true),
		}, wantError: true},
		{name: "DifferentCollation", on: "a", index: &mongo.IndexModel{
			Keys: bson.D{{"a", 1}}, Options: options.Index().SetUnique(true).SetCollation(&options.Collation{Locale: "en"}),
		}, wantError: true},
		{name: "PartialUnique", on: "a", index: &mongo.IndexModel{
			Keys: bson.D{{"a", 1}}, Options: options.Index().SetUnique(true).SetPartialFilterExpression(bson.D{{"b", 2}}),
		}, wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			name := source.Name() + "_" + tc.name
			target := db.Collection(name)
			if tc.index != nil {
				_, err := target.Indexes().CreateOne(ctx, *tc.index)
				require.NoError(t, err)
				defer target.Drop(ctx)
			}
			command := bson.D{
				{"aggregate", source.Name()},
				{"pipeline", bson.A{bson.D{{"$merge", bson.D{
					{"into", bson.D{{"db", db.Name()}, {"coll", name}}}, {"on", tc.on},
				}}}}},
				{"cursor", bson.D{}},
			}
			for _, mode := range []string{"queryPlanner", "executionStats"} {
				err := db.RunCommand(ctx, bson.D{{"explain", command}, {"verbosity", mode}}).Err()
				if tc.wantError {
					var cmdErr mongo.CommandError
					require.ErrorAs(t, err, &cmdErr)
					require.EqualValues(t, 51183, cmdErr.Code)
					require.Equal(t, "Location51183", cmdErr.Name)
				} else {
					require.NoError(t, err)
				}
			}
			if tc.index == nil {
				names, err := db.ListCollectionNames(ctx, bson.D{{"name", name}})
				require.NoError(t, err)
				require.Empty(t, names)
			} else {
				count, err := target.CountDocuments(ctx, bson.D{})
				require.NoError(t, err)
				require.Zero(t, count)
			}
		})
	}
}

// TestExplainMergeCollation compares explicit and implicit locale defaults.
func TestExplainMergeCollation(t *testing.T) {
	t.Parallel()
	ctx, source := setup.Setup(t)
	db := source.Database()
	_, err := source.InsertOne(ctx, bson.D{{"_id", "sample"}, {"key", "text"}})
	require.NoError(t, err)

	for _, tc := range []struct {
		name    string
		locale  string
		request bson.D
		match   bool
	}{
		{name: "EnglishDefaults", locale: "en", request: bson.D{
			{"locale", "en"}, {"strength", int64(3)}, {"caseFirst", "off"}, {"caseLevel", false},
			{"numericOrdering", false}, {"normalization", false}, {"alternate", "non-ignorable"},
			{"backwards", false}, {"maxVariable", "punct"},
		}, match: true},
		{name: "EnglishVersion", locale: "en", request: bson.D{{"locale", "en"}, {"version", "57.1"}}, match: true},
		{name: "EnglishFractionalStrength", locale: "en", request: bson.D{{"locale", "en"}, {"strength", 3.9}}, match: true},
		{name: "EnglishNullDefaults", locale: "en", request: bson.D{{"locale", "en"}, {"strength", nil}, {"caseLevel", nil}}, match: true},
		{name: "SearchDefault", locale: "en@collation=search", request: bson.D{{"locale", "en@collation=search"}, {"normalization", true}}, match: true},
		{name: "SimpleIgnoresOptions", locale: "simple", request: bson.D{{"locale", "simple"}, {"strength", 1}, {"backwards", true}}, match: true},
		{name: "EnglishDifferentStrength", locale: "en", request: bson.D{{"locale", "en"}, {"strength", 2}}},
		{name: "DanishDefault", locale: "da", request: bson.D{{"locale", "da"}, {"caseFirst", "upper"}}, match: true},
		{name: "DanishDifferentCaseFirst", locale: "da", request: bson.D{{"locale", "da"}, {"caseFirst", "off"}}},
		{name: "CanadianFrenchDefault", locale: "fr_CA", request: bson.D{{"locale", "fr_CA"}, {"backwards", true}}, match: true},
		{name: "CanadianFrenchDifferentBackwards", locale: "fr_CA", request: bson.D{{"locale", "fr_CA"}, {"backwards", false}}},
		{name: "ThaiDefaults", locale: "th", request: bson.D{{"locale", "th"}, {"alternate", "shifted"}, {"normalization", true}}, match: true},
		{name: "GreekDefault", locale: "el", request: bson.D{{"locale", "el"}, {"normalization", true}}, match: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			target := db.Collection(source.Name() + "_" + tc.name)
			_, err := target.Indexes().CreateOne(ctx, mongo.IndexModel{
				Keys:    bson.D{{"key", 1}},
				Options: options.Index().SetUnique(true).SetCollation(&options.Collation{Locale: tc.locale}),
			})
			require.NoError(t, err)
			defer target.Drop(ctx)

			aggregate := bson.D{
				{"aggregate", source.Name()},
				{"pipeline", bson.A{bson.D{{"$merge", bson.D{{"into", target.Name()}, {"on", "key"}}}}}},
				{"cursor", bson.D{}},
				{"collation", tc.request},
			}
			err = db.RunCommand(ctx, bson.D{{"explain", aggregate}, {"verbosity", "queryPlanner"}}).Err()
			if tc.match {
				require.NoError(t, err)
			} else {
				var cmdErr mongo.CommandError
				require.ErrorAs(t, err, &cmdErr)
				require.EqualValues(t, 51183, cmdErr.Code)
			}
		})
	}
}

// TestExplainMergeCollationLocale validates locale IDs before checking destination indexes.
func TestExplainMergeCollationLocale(t *testing.T) {
	t.Parallel()
	ctx, source := setup.Setup(t)
	_, err := source.InsertOne(ctx, bson.D{{"key", 1}})
	require.NoError(t, err)
	db := source.Database()
	target := source.Name() + "_missing"

	for _, tc := range []struct {
		name      string
		collation any
		code      int32
	}{
		{name: "Simple", collation: bson.D{{"locale", "simple"}}},
		{name: "CanonicalRegion", collation: bson.D{{"locale", "en_US_POSIX"}}},
		{name: "Stroke", collation: bson.D{{"locale", "zh@collation=stroke"}}},
		{name: "Pinyin", collation: bson.D{{"locale", "zh_Hant@collation=pinyin"}}},
		{name: "RedundantStroke", collation: bson.D{{"locale", "zh_Hant@collation=stroke"}}, code: 2},
		{name: "RedundantPinyin", collation: bson.D{{"locale", "zh@collation=pinyin"}}, code: 2},
		{name: "CanonicalVariant", collation: bson.D{{"locale", "de_AT@collation=phonebook"}}},
		{name: "SearchVariant", collation: bson.D{{"locale", "en@collation=search"}}},
		{name: "EmptyDocument", collation: bson.D{}},
		{name: "NullDocument", collation: nil},
		{name: "NonObject", collation: 1, code: 14},
		{name: "MissingLocale", collation: bson.D{{"strength", 2}}, code: 40414},
		{name: "NullLocale", collation: bson.D{{"locale", nil}}, code: 40414},
		{name: "NonStringLocale", collation: bson.D{{"locale", 1}}, code: 14},
		{name: "EmptyLocale", collation: bson.D{{"locale", ""}}, code: 2},
		{name: "NullByte", collation: bson.D{{"locale", "en\x00"}}, code: 2},
		{name: "UnknownLocale", collation: bson.D{{"locale", "zz"}}, code: 2},
		{name: "FallbackRegion", collation: bson.D{{"locale", "fr_FR"}}, code: 2},
		{name: "NoncanonicalLocale", collation: bson.D{{"locale", "de-AT"}}, code: 2},
		{name: "UnknownVariant", collation: bson.D{{"locale", "de@collation=unknown"}}, code: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, destination := range []any{target, bson.D{{"into", target}, {"on", "_id"}}} {
				command := bson.D{
					{"aggregate", source.Name()}, {"pipeline", bson.A{bson.D{{"$merge", destination}}}},
					{"cursor", bson.D{}}, {"collation", tc.collation},
				}
				err := db.RunCommand(ctx, bson.D{{"explain", command}, {"verbosity", "queryPlanner"}}).Err()
				if tc.code == 0 {
					require.NoError(t, err)
					continue
				}
				var commandErr mongo.CommandError
				require.ErrorAs(t, err, &commandErr)
				require.Equal(t, tc.code, commandErr.Code)
			}
		})
	}
	names, err := db.ListCollectionNames(ctx, bson.D{{"name", target}})
	require.NoError(t, err)
	require.Empty(t, names)
}

// TestExplainMergeCollationOptions checks the dry-run parser against MongoDB.
func TestExplainMergeCollationOptions(t *testing.T) {
	t.Parallel()
	ctx, source := setup.Setup(t)
	_, err := source.InsertOne(ctx, bson.D{{"key", 1}})
	require.NoError(t, err)
	target := source.Name() + "_missing"

	for _, tc := range []struct {
		name string
		spec bson.D
		code int32
	}{
		{name: "UnknownOption", spec: bson.D{{"typo", nil}}, code: 40415},
		{name: "CaseLevelType", spec: bson.D{{"caseLevel", 1}}, code: 14},
		{name: "NumericOrderingType", spec: bson.D{{"numericOrdering", "true"}}, code: 14},
		{name: "NormalizationType", spec: bson.D{{"normalization", bson.A{}}}, code: 14},
		{name: "BackwardsType", spec: bson.D{{"backwards", 1}}, code: 14},
		{name: "BackwardsNull", spec: bson.D{{"backwards", nil}}, code: 14},
		{name: "CaseFirstType", spec: bson.D{{"caseFirst", true}}, code: 14},
		{name: "CaseFirstValue", spec: bson.D{{"caseFirst", "LOWER"}}, code: 2},
		{name: "AlternateValue", spec: bson.D{{"alternate", "none"}}, code: 2},
		{name: "MaxVariableValue", spec: bson.D{{"maxVariable", "symbol"}}, code: 2},
		{name: "StrengthType", spec: bson.D{{"strength", "3"}}, code: 14},
		{name: "StrengthTooSmall", spec: bson.D{{"strength", 0.9}}, code: 2},
		{name: "StrengthTooLarge", spec: bson.D{{"strength", int64(4294967299)}}, code: 2},
		{name: "StrengthFraction", spec: bson.D{{"strength", 5.9}}},
		{name: "BackwardsPrimary", spec: bson.D{{"strength", 1}, {"backwards", true}}, code: 2},
		{name: "DefaultBackwardsPrimary", spec: bson.D{{"locale", "fr_CA"}, {"strength", 1}}, code: 2},
		{name: "DefaultCaseFirstSecondary", spec: bson.D{{"locale", "da"}, {"strength", 2}}, code: 2},
		{name: "ExplicitCaseFirstSecondary", spec: bson.D{{"strength", 2}, {"caseFirst", "lower"}}, code: 2},
		{name: "CaseLevelAllowsCaseFirst", spec: bson.D{{"strength", 2}, {"caseFirst", "lower"}, {"caseLevel", true}}},
		{name: "VersionType", spec: bson.D{{"version", 1}}, code: 14},
		{name: "VersionMismatch", spec: bson.D{{"version", "wrong"}}, code: 161},
		{name: "SimpleIgnoresVersion", spec: bson.D{{"locale", "simple"}, {"version", "wrong"}}},
		{name: "SimpleStillChecksStrength", spec: bson.D{{"locale", "simple"}, {"strength", 7}}, code: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := tc.spec
			if spec[0].Key != "locale" {
				spec = append(bson.D{{"locale", "en"}}, spec...)
			}
			command := bson.D{
				{"aggregate", source.Name()}, {"pipeline", bson.A{bson.D{{"$merge", target}}}},
				{"cursor", bson.D{}}, {"collation", spec},
			}
			err := source.Database().RunCommand(ctx, bson.D{{"explain", command}, {"verbosity", "queryPlanner"}}).Err()
			if tc.code == 0 {
				require.NoError(t, err)
				return
			}
			var cmdErr mongo.CommandError
			require.ErrorAs(t, err, &cmdErr)
			require.Equal(t, tc.code, cmdErr.Code)
		})
	}
}

// TestExplainCollectionlessAggregate verifies that explain handles an explicit
// documents source without opening a collection or returning a cursor.
func TestExplainCollectionlessAggregate(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	db := collection.Database()

	seed := bson.A{bson.M{"n": int32(1)}, bson.M{"n": int32(2)}, bson.M{"n": int32(3)}}
	match := bson.D{{"$match", bson.D{{"n", bson.D{{"$gte", 2}}}}}}
	for _, tc := range []struct {
		name               string
		expr               any
		projected          bson.A
		bindings           bson.D
		last               bson.D
		consumed, returned int
	}{
		{name: "Literal", expr: seed, projected: seed, last: match, consumed: 3, returned: 2},
		{name: "LetAndLimit", expr: "$$seed", projected: seed, bindings: bson.D{{"seed", seed}},
			last: bson.D{{"$limit", 1}}, consumed: 1, returned: 1},
		{name: "EmptySource", expr: bson.A{}, projected: bson.A{}, last: match},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			pipeline := bson.A{bson.D{{"$documents", tc.expr}}, tc.last}
			command := bson.D{{"aggregate", 1}, {"pipeline", pipeline}, {"cursor", bson.D{{"batchSize", 0}}}}
			if tc.bindings != nil {
				command = append(command, bson.E{Key: "let", Value: tc.bindings})
			}
			for _, mode := range []string{"queryPlanner", "executionStats", "allPlansExecution"} {
				t.Run(mode, func(t *testing.T) {
					var result struct {
						Stages []bson.M `bson:"stages"`
						Stats  *struct {
							Returned int64 `bson:"nReturned"`
						} `bson:"executionStats"`
						Cursor bson.Raw `bson:"cursor"`
					}
					err := db.RunCommand(ctx, bson.D{{"explain", command}, {"verbosity", mode}}).Decode(&result)
					require.NoError(t, err)
					require.Len(t, result.Stages, 5)
					require.Empty(t, result.Cursor)
					stages := result.Stages
					require.Contains(t, stages[0], "$queue")
					require.Equal(t, bson.M{
						"_id": true, "_tempDocumentsField": bson.M{"$const": tc.projected},
					}, stages[1]["$project"])
					require.Equal(t, bson.M{"path": "$_tempDocumentsField"}, stages[2]["$unwind"])
					require.Equal(t, bson.M{"newRoot": "$_tempDocumentsField"}, stages[3]["$replaceRoot"])
					require.Contains(t, stages[4], tc.last[0].Key)
					if mode == "queryPlanner" {
						require.Nil(t, result.Stats)
						require.Equal(t, bson.A{bson.M{}}, stages[0]["$queue"])
						for _, stage := range stages {
							require.NotContains(t, stage, "nReturned")
						}
						return
					}

					require.Empty(t, stages[0]["$queue"])
					for i, count := range []int{1, 1, tc.consumed, tc.consumed, tc.returned} {
						require.EqualValues(t, count, stages[i]["nReturned"])
						require.Contains(t, stages[i], "executionTimeMillisEstimate")
					}
					if !setup.IsMongoDB(t) {
						require.NotNil(t, result.Stats)
						require.EqualValues(t, tc.returned, result.Stats.Returned)
					}
				})
			}
		})
	}

	t.Run("RuntimeExpression", func(t *testing.T) {
		t.Parallel()
		expr := bson.A{bson.D{{"random", bson.D{{"$rand", bson.D{}}}}}}
		cmd := bson.D{{"aggregate", 1}, {"pipeline", bson.A{bson.D{{"$documents", expr}}}}, {"cursor", bson.D{}}}
		for _, mode := range []string{"queryPlanner", "executionStats"} {
			var result struct{ Stages []bson.M }
			err := db.RunCommand(ctx, bson.D{{"explain", cmd}, {"verbosity", mode}}).Decode(&result)
			require.NoError(t, err)
			require.Len(t, result.Stages, 4)
			project := result.Stages[1]["$project"].(bson.M)
			require.Equal(t, bson.A{bson.M{"random": bson.M{"$rand": bson.M{}}}}, project["_tempDocumentsField"])
		}
	})

	t.Run("EmptyPipeline", func(t *testing.T) {
		t.Parallel()
		command := bson.D{{"aggregate", 1}, {"pipeline", bson.A{}}, {"cursor", bson.D{}}}
		err := db.RunCommand(ctx, bson.D{{"explain", command}, {"verbosity", "queryPlanner"}}).Err()
		var cmdErr mongo.CommandError
		require.ErrorAs(t, err, &cmdErr)
		require.EqualValues(t, 73, cmdErr.Code)
	})
}

// TestExplainDelete measures single-operation deletes without modifying data.
func TestExplainDelete(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", 1}, {"group", "a"}},
		bson.D{{"_id", 2}, {"group", "a"}},
		bson.D{{"_id", 3}, {"group", "b"}},
	})
	require.NoError(t, err)

	for _, tc := range []struct {
		name   string
		filter bson.D
		limit  int32
		want   int64
	}{
		{name: "Many", filter: bson.D{{"group", "a"}}, want: 2},
		{name: "One", filter: bson.D{{"group", "a"}}, limit: 1, want: 1},
		{name: "None", filter: bson.D{{"group", "absent"}}},
		{name: "Variable", filter: bson.D{{"$expr", bson.D{{"$eq", bson.A{"$group", "$$chosen"}}}}}, want: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			deleteCmd := bson.D{
				{"delete", collection.Name()},
				{"deletes", bson.A{bson.D{{"q", tc.filter}, {"limit", tc.limit}}}},
			}
			if tc.name == "Variable" {
				deleteCmd = append(deleteCmd, bson.E{Key: "let", Value: bson.D{{"chosen", "a"}}})
			}
			for _, mode := range []string{"queryPlanner", "executionStats", "allPlansExecution"} {
				var res struct {
					Stats *struct {
						Success  bool  `bson:"executionSuccess"`
						Returned int64 `bson:"nReturned"`
						Stage    struct {
							WouldDelete int64 `bson:"nWouldDelete"`
						} `bson:"executionStages"`
					} `bson:"executionStats"`
				}
				err := collection.Database().RunCommand(ctx, bson.D{{"explain", deleteCmd}, {"verbosity", mode}}).Decode(&res)
				require.NoError(t, err)
				if mode == "queryPlanner" {
					require.Nil(t, res.Stats)
					continue
				}
				require.NotNil(t, res.Stats)
				require.True(t, res.Stats.Success)
				require.Zero(t, res.Stats.Returned)
				require.Equal(t, tc.want, res.Stats.Stage.WouldDelete)
			}
			count, err := collection.CountDocuments(ctx, bson.D{})
			require.NoError(t, err)
			require.EqualValues(t, 3, count)
		})
	}

	t.Run("BatchLength", func(t *testing.T) {
		t.Parallel()
		op := bson.D{{"q", bson.D{}}, {"limit", 0}}
		for _, batch := range []bson.A{{}, {op, op}} {
			cmd := bson.D{{"delete", collection.Name()}, {"deletes", batch}}
			err := collection.Database().RunCommand(ctx, bson.D{{"explain", cmd}}).Err()
			var cmdErr mongo.CommandError
			require.ErrorAs(t, err, &cmdErr)
			require.EqualValues(t, 16, cmdErr.Code)
			require.Equal(t, "InvalidLength", cmdErr.Name)
		}
	})
}

// TestExplainUpdate checks MongoDB's dry-run counters and verifies that the
// existing documents and collection list survive all execution modes.
func TestExplainUpdate(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	initial := []bson.D{{{"_id", int32(1)}, {"n", int32(1)}}, {{"_id", int32(2)}, {"n", int32(1)}}}
	_, err := collection.InsertMany(ctx, []any{initial[0], initial[1]})
	require.NoError(t, err)

	for _, tc := range []struct {
		name        string
		filter      bson.D
		update      any
		multi       bool
		upsert      bool
		matched     int64
		wouldUpsert int64
	}{
		{name: "Multi", filter: bson.D{{"n", 1}}, update: bson.D{{"$set", bson.D{{"n", 2}}}}, multi: true, matched: 2},
		{name: "NoOp", filter: bson.D{{"n", 1}}, update: bson.D{{"$set", bson.D{{"n", 1}}}}, matched: 1},
		{name: "Pipeline", filter: bson.D{{"n", 1}}, update: bson.A{bson.D{{"$set", bson.D{{"n", 3}}}}}, matched: 1},
		{name: "Upsert", filter: bson.D{{"n", 8}}, update: bson.D{{"$set", bson.D{{"n", 3}}}}, upsert: true, wouldUpsert: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			command := bson.D{
				{"update", collection.Name()},
				{"updates", bson.A{bson.D{{"q", tc.filter}, {"u", tc.update}, {"multi", tc.multi}, {"upsert", tc.upsert}}}},
			}
			for _, mode := range []string{"queryPlanner", "executionStats", "allPlansExecution"} {
				var res struct {
					Stats *struct {
						Success  bool  `bson:"executionSuccess"`
						Returned int64 `bson:"nReturned"`
						Stage    struct {
							Matched  int64 `bson:"nMatched"`
							Modified int64 `bson:"nWouldModify"`
							Upserted int64 `bson:"nWouldUpsert"`
						} `bson:"executionStages"`
					} `bson:"executionStats"`
				}
				err := collection.Database().RunCommand(ctx, bson.D{{"explain", command}, {"verbosity", mode}}).Decode(&res)
				require.NoError(t, err)
				if mode == "queryPlanner" {
					require.Nil(t, res.Stats)
					continue
				}
				require.NotNil(t, res.Stats)
				require.True(t, res.Stats.Success)
				require.Zero(t, res.Stats.Returned)
				require.Equal(t, tc.matched, res.Stats.Stage.Matched)
				require.Equal(t, tc.matched, res.Stats.Stage.Modified)
				require.Equal(t, tc.wouldUpsert, res.Stats.Stage.Upserted)
			}
			cursor, err := collection.Find(ctx, bson.D{}, options.Find().SetSort(bson.D{{"_id", 1}}))
			require.NoError(t, err)
			defer cursor.Close(ctx)
			var docs []bson.D
			require.NoError(t, cursor.All(ctx, &docs))
			require.Equal(t, initial, docs)
		})
	}

	t.Run("MissingCollection", func(t *testing.T) {
		t.Parallel()
		missing := collection.Name() + "_missing"
		cmd := bson.D{
			{"update", missing},
			{"updates", bson.A{bson.D{{"q", bson.D{{"_id", 1}}}, {"u", bson.D{{"$set", bson.D{{"n", 1}}}}}, {"upsert", true}}}},
		}
		require.NoError(t, collection.Database().RunCommand(ctx, bson.D{{"explain", cmd}, {"verbosity", "executionStats"}}).Err())
		names, err := collection.Database().ListCollectionNames(ctx, bson.D{{"name", missing}})
		require.NoError(t, err)
		require.Empty(t, names)
	})
}

// TestExplainFindAndModify measures sorted selection, update, removal, and upsert
// against the same documents without performing any of those writes.
func TestExplainFindAndModify(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	initial := []bson.D{
		{{"_id", int32(1)}, {"group", "a"}, {"value", "not a number"}},
		{{"_id", int32(2)}, {"group", "a"}, {"value", int32(3)}},
	}
	_, err := collection.InsertMany(ctx, []any{initial[0], initial[1]})
	require.NoError(t, err)

	matching := bson.D{{"group", "a"}}
	missing := bson.D{{"_id", 8}}
	increment := bson.D{{"$inc", bson.D{{"value", 1}}}}
	for _, tc := range []struct {
		name     string
		options  bson.D
		returned int64
		matched  int64
		deleted  int64
		upserted int64
	}{
		{name: "SortedUpdate", options: bson.D{
			{"query", matching}, {"sort", bson.D{{"_id", -1}}}, {"update", increment},
		}, returned: 1, matched: 1},
		{name: "Remove", options: bson.D{{"query", matching}, {"remove", true}}, returned: 1, deleted: 1},
		{name: "MissingRemove", options: bson.D{{"query", missing}, {"remove", true}}},
		{name: "Upsert", options: bson.D{{"query", missing}, {"update", increment}, {"upsert", true}}, upserted: 1},
		{name: "ReturnUpsert", options: bson.D{
			{"query", missing}, {"update", increment}, {"upsert", true}, {"new", true},
		}, returned: 1, upserted: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			name := "findAndModify"
			if tc.name == "MissingRemove" {
				name = "findandmodify"
			}
			command := append(bson.D{{name, collection.Name()}}, tc.options...)
			for _, mode := range []string{"queryPlanner", "executionStats", "allPlansExecution"} {
				var res struct {
					Stats *struct {
						Success  bool  `bson:"executionSuccess"`
						Returned int64 `bson:"nReturned"`
						Stage    struct {
							Matched  int64 `bson:"nMatched"`
							Modified int64 `bson:"nWouldModify"`
							Deleted  int64 `bson:"nWouldDelete"`
							Upserted int64 `bson:"nWouldUpsert"`
						} `bson:"executionStages"`
					} `bson:"executionStats"`
				}
				err := collection.Database().RunCommand(ctx, bson.D{{"explain", command}, {"verbosity", mode}}).Decode(&res)
				require.NoError(t, err)
				if mode == "queryPlanner" {
					require.Nil(t, res.Stats)
					continue
				}
				require.NotNil(t, res.Stats)
				require.True(t, res.Stats.Success)
				require.Equal(t, tc.returned, res.Stats.Returned)
				require.Equal(t, tc.matched, res.Stats.Stage.Matched)
				require.Equal(t, tc.matched, res.Stats.Stage.Modified)
				require.Equal(t, tc.deleted, res.Stats.Stage.Deleted)
				require.Equal(t, tc.upserted, res.Stats.Stage.Upserted)
			}
			cursor, err := collection.Find(ctx, bson.D{}, options.Find().SetSort(bson.D{{"_id", 1}}))
			require.NoError(t, err)
			defer cursor.Close(ctx)
			var docs []bson.D
			require.NoError(t, cursor.All(ctx, &docs))
			require.Equal(t, initial, docs)
		})
	}
}

// TestExplainMaxTimeMS verifies MongoDB-compatible deadline parsing.
func TestExplainMaxTimeMS(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	for _, tc := range []struct {
		name    string
		value   any
		message string
	}{
		{name: "Zero", value: 0},
		{name: "Int32Max", value: int64(2147483647)},
		{name: "WholeDouble", value: float64(1000)},
		{name: "Negative", value: -1, message: "is out of range"},
		{name: "TooLarge", value: int64(2147483648), message: "is out of range"},
		{name: "Fractional", value: 1.5, message: "has non-integral value"},
		{name: "Null", message: "must be a number"},
		{name: "String", value: "1", message: "must be a number"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			request := bson.D{
				{"explain", bson.D{{"find", collection.Name()}}},
				{"verbosity", "queryPlanner"}, {"maxTimeMS", tc.value},
			}
			err := collection.Database().RunCommand(ctx, request).Err()
			if tc.message == "" {
				require.NoError(t, err)
				return
			}
			var cmdErr mongo.CommandError
			require.ErrorAs(t, err, &cmdErr)
			require.EqualValues(t, 2, cmdErr.Code)
			require.Equal(t, "BadValue", cmdErr.Name)
			require.Contains(t, cmdErr.Message, tc.message)
		})
	}
}

func TestExplainAggregateCollationValidation(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	for _, tc := range []struct {
		name      string
		pipeline  bson.A
		collation any
		code      int32
	}{
		{"ReadSimple", bson.A{bson.D{{"$limit", 1}}}, bson.D{{"locale", "simple"}}, 0},
		{"ReadInvalidOption", bson.A{bson.D{{"$limit", 1}}}, bson.D{{"locale", "simple"}, {"strength", 7}}, 2},
		{"OutInvalidType", bson.A{bson.D{{"$out", collection.Name() + "_out"}}}, "simple", 14},
	} {
		t.Run(tc.name, func(t *testing.T) {
			command := bson.D{
				{"aggregate", collection.Name()}, {"pipeline", tc.pipeline},
				{"cursor", bson.D{}}, {"collation", tc.collation},
			}
			for _, verbosity := range []string{"queryPlanner", "executionStats"} {
				t.Run(verbosity, func(t *testing.T) {
					err := collection.Database().RunCommand(ctx, bson.D{{"explain", command}, {"verbosity", verbosity}}).Err()
					if tc.code == 0 {
						require.NoError(t, err)
						return
					}
					var cmdErr mongo.CommandError
					require.ErrorAs(t, err, &cmdErr)
					require.Equal(t, tc.code, cmdErr.Code)
				})
			}
		})
	}
}

func TestReadCommandsSimpleCollation(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{bson.D{{"value", "A"}}, bson.D{{"value", "a"}}})
	require.NoError(t, err)
	for _, command := range []bson.D{
		{{"find", collection.Name()}, {"filter", bson.D{{"value", "a"}}}},
		{{"count", collection.Name()}, {"query", bson.D{{"value", "a"}}}},
		{{"distinct", collection.Name()}, {"key", "value"}},
	} {
		name := command[0].Key
		t.Run(name, func(t *testing.T) {
			run := func(collation any, explain bool) *mongo.SingleResult {
				cmd := append(append(bson.D{}, command...), bson.E{Key: "collation", Value: collation})
				if explain {
					cmd = bson.D{{"explain", cmd}, {"verbosity", "queryPlanner"}}
				}
				return collection.Database().RunCommand(ctx, cmd)
			}
			simple := bson.D{{"locale", "simple"}}
			var reply struct {
				Cursor struct{ FirstBatch []bson.M }
				N      float64
				Values []string
			}
			require.NoError(t, run(simple, false).Decode(&reply))
			switch name {
			case "find":
				require.Len(t, reply.Cursor.FirstBatch, 1)
				require.Equal(t, "a", reply.Cursor.FirstBatch[0]["value"])
			case "count":
				require.Equal(t, float64(1), reply.N)
			case "distinct":
				require.ElementsMatch(t, []string{"A", "a"}, reply.Values)
			}
			require.NoError(t, run(simple, true).Err())
			for _, explain := range []bool{false, true} {
				var cmdErr mongo.CommandError
				require.ErrorAs(t, run(bson.D{{"locale", "simple"}, {"strength", 7}}, explain).Err(), &cmdErr)
				require.Equal(t, int32(2), cmdErr.Code)
			}
		})
	}
}

func TestWriteCommandsSimpleCollation(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	simple := &options.Collation{Locale: "simple"}
	invalid := &options.Collation{Locale: "simple", Strength: 7}
	_, err := collection.InsertMany(ctx, []any{bson.D{{"value", "A"}}, bson.D{{"value", "a"}}})
	require.NoError(t, err)
	filter := bson.D{{"value", "a"}}
	update := bson.D{{"$set", bson.D{{"changed", true}}}}

	collation := bson.D{{"locale", "simple"}}
	for _, command := range []bson.D{
		{{"update", collection.Name()}, {"updates", bson.A{bson.D{{"q", filter}, {"u", update}, {"collation", collation}}}}},
		{{"delete", collection.Name()}, {"deletes", bson.A{bson.D{{"q", filter}, {"limit", 1}, {"collation", collation}}}}},
		{{"findAndModify", collection.Name()}, {"query", filter}, {"update", update}, {"collation", collation}},
	} {
		require.NoError(t, collection.Database().RunCommand(ctx, bson.D{{"explain", command}, {"verbosity", "queryPlanner"}}).Err())
	}

	result, err := collection.UpdateMany(ctx, filter, update, options.Update().SetCollation(simple))
	require.NoError(t, err)
	require.Equal(t, int64(1), result.ModifiedCount)
	_, err = collection.UpdateMany(ctx, filter, update, options.Update().SetCollation(invalid))
	var writeErr mongo.WriteException
	require.ErrorAs(t, err, &writeErr)
	require.Len(t, writeErr.WriteErrors, 1)
	require.Equal(t, 2, writeErr.WriteErrors[0].Code)

	bulk, err := collection.BulkWrite(ctx, []mongo.WriteModel{
		mongo.NewUpdateOneModel().SetFilter(filter).SetUpdate(update).SetCollation(invalid),
		mongo.NewUpdateOneModel().SetFilter(filter).SetUpdate(bson.D{{"$set", bson.D{{"bulk", true}}}}).SetCollation(simple),
	}, options.BulkWrite().SetOrdered(false))
	var bulkErr mongo.BulkWriteException
	require.ErrorAs(t, err, &bulkErr)
	require.Len(t, bulkErr.WriteErrors, 1)
	require.Equal(t, 0, bulkErr.WriteErrors[0].Index)
	require.Equal(t, int64(1), bulk.ModifiedCount)

	var found bson.M
	err = collection.FindOneAndUpdate(ctx, filter, update, options.FindOneAndUpdate().SetCollation(simple)).Decode(&found)
	require.NoError(t, err)
	require.Equal(t, "a", found["value"])
	deleted, err := collection.DeleteMany(ctx, filter, options.Delete().SetCollation(simple))
	require.NoError(t, err)
	require.Equal(t, int64(1), deleted.DeletedCount)
	require.NoError(t, collection.FindOne(ctx, bson.D{{"value", "A"}}).Err())
}

func TestCreateSimpleCollation(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	db := collection.Database()
	name := collection.Name() + "_simple"
	simple := bson.D{{"locale", "simple"}}
	require.NoError(t, db.RunCommand(ctx, bson.D{{"create", name}, {"collation", simple}}).Err())
	target := db.Collection(name)
	index := bson.D{{"key", bson.D{{"value", 1}}}, {"name", "value_1"}, {"unique", true}}
	createIndex := func(spec bson.D) error {
		return db.RunCommand(ctx, bson.D{{"createIndexes", name}, {"indexes", bson.A{spec}}}).Err()
	}
	require.NoError(t, createIndex(append(append(bson.D{}, index...), bson.E{Key: "collation", Value: simple})))
	require.NoError(t, createIndex(index))

	cursor, err := target.Indexes().List(ctx)
	require.NoError(t, err)
	var indexes []bson.M
	require.NoError(t, cursor.All(ctx, &indexes))
	require.Len(t, indexes, 2)
	for _, spec := range indexes {
		require.NotContains(t, spec, "collation")
	}
	_, err = target.InsertMany(ctx, []any{bson.D{{"value", "A"}}, bson.D{{"value", "a"}}})
	require.NoError(t, err)

	invalid := bson.D{{"locale", "simple"}, {"strength", 7}}
	for _, err := range []error{
		db.RunCommand(ctx, bson.D{{"create", name + "_invalid"}, {"collation", invalid}}).Err(),
		createIndex(append(append(bson.D{}, index...), bson.E{Key: "collation", Value: invalid})),
	} {
		var cmdErr mongo.CommandError
		require.ErrorAs(t, err, &cmdErr)
		require.Equal(t, int32(2), cmdErr.Code)
	}
}

func TestCreateIndexCollationValidation(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	for _, tc := range []struct {
		name      string
		direction any
		collation bson.D
		code      int32
	}{
		{"Empty", 1, bson.D{}, 2},
		{"MissingLocale", 1, bson.D{{"strength", 1}}, 40414},
		{"InvalidLocale", 1, bson.D{{"locale", "not_a_locale"}}, 2},
		{"InvalidStrength", 1, bson.D{{"locale", "en"}, {"strength", 7}}, 2},
		{"HashedSimple", "hashed", bson.D{{"locale", "simple"}}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := bson.D{{"name", tc.name}, {"key", bson.D{{tc.name, tc.direction}}}, {"collation", tc.collation}}
			err := collection.Database().RunCommand(ctx, bson.D{{"createIndexes", collection.Name()}, {"indexes", bson.A{spec}}}).Err()
			if tc.code == 0 {
				require.NoError(t, err)
				return
			}
			var cmdErr mongo.CommandError
			require.ErrorAs(t, err, &cmdErr)
			require.Equal(t, tc.code, cmdErr.Code)
		})
	}
}

func TestIndexCollationConflicts(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	spec := func(name, field string, collation bson.D) bson.D {
		index := bson.D{{"name", name}, {"key", bson.D{{field, 1}}}}
		if collation != nil {
			index = append(index, bson.E{Key: "collation", Value: collation})
		}
		return index
	}
	create := func(indexes ...any) error {
		return collection.Database().RunCommand(ctx, bson.D{
			{"createIndexes", collection.Name()}, {"indexes", bson.A(indexes)},
		}).Err()
	}
	english := bson.D{{"locale", "en"}}
	englishDefault := bson.D{{"locale", "en"}, {"strength", 3}}
	englishPrimary := bson.D{{"locale", "en"}, {"strength", 1}}
	require.NoError(t, create(spec("binary", "value", nil), spec("english", "value", english)))
	require.NoError(t, create(spec("english", "value", englishDefault)))
	require.NoError(t, create(spec("englishPrimary", "value", englishPrimary)))
	cursor, err := collection.Indexes().List(ctx)
	require.NoError(t, err)
	var indexes []bson.D
	require.NoError(t, cursor.All(ctx, &indexes))
	listed := make(map[string]any, len(indexes))
	for _, index := range indexes {
		spec := index.Map()
		listed[spec["name"].(string)] = spec["collation"]
	}
	require.Nil(t, listed["binary"])
	require.Equal(t, bson.D{
		{"locale", "en"}, {"caseLevel", false}, {"caseFirst", "off"}, {"strength", int32(3)},
		{"numericOrdering", false}, {"alternate", "non-ignorable"}, {"maxVariable", "punct"},
		{"normalization", false}, {"backwards", false}, {"version", "57.1"},
	}, listed["english"])

	for _, tc := range []struct {
		index bson.D
		code  int32
	}{
		{spec("english", "value", englishPrimary), 86},
		{spec("englishDuplicate", "value", englishDefault), 85},
		{spec("binaryDuplicate", "value", bson.D{{"locale", "simple"}}), 85},
	} {
		var cmdErr mongo.CommandError
		require.ErrorAs(t, create(tc.index), &cmdErr)
		require.Equal(t, tc.code, cmdErr.Code)
	}
}

func TestIndexCollationKeyRestrictions(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"value", "sample"}})
	require.NoError(t, err)
	for _, tc := range []struct {
		name string
		key  bson.D
		code int32
	}{
		{"ID", bson.D{{"_id", 1}}, 2},
		{"Text", bson.D{{"value", "text"}}, 67},
		{"Plane", bson.D{{"point", "2d"}}, 67},
		{"Sphere", bson.D{{"point", "2dsphere"}}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := bson.D{{"key", tc.key}, {"name", tc.name}, {"collation", bson.D{{"locale", "en"}}}}
			err := collection.Database().RunCommand(ctx, bson.D{{"createIndexes", collection.Name()}, {"indexes", bson.A{spec}}}).Err()
			if tc.code == 0 {
				require.NoError(t, err)
				return
			}
			var cmdErr mongo.CommandError
			require.ErrorAs(t, err, &cmdErr)
			require.Equal(t, tc.code, cmdErr.Code)
		})
	}
}

// TestExplainFusionExecutionStats covers the named branches in FerretDB's native fusion plan.
func TestExplainFusionExecutionStats(t *testing.T) {
	t.Parallel()
	if setup.IsMongoDB(t) {
		t.Skip("requires the local fusion and vector search implementations")
	}
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", 1}, {"n", 1}, {"embedding", bson.A{1, 0}}},
		bson.D{{"_id", 2}, {"n", 2}, {"embedding", bson.A{0, 1}}},
		bson.D{{"_id", 3}, {"n", 3}, {"embedding", bson.A{-1, 0}}},
	})
	require.NoError(t, err)

	sort := bson.D{{"$sort", bson.D{{"n", -1}}}}
	limit := bson.D{{"$limit", 2}}
	score := bson.D{{"$score", bson.D{{"score", "$n"}}}}
	noMatch := bson.D{{"$match", bson.D{{"_id", -1}}}}
	vector := bson.D{{"$vectorSearch", bson.D{
		{"path", "embedding"}, {"queryVector", bson.A{1, 0}}, {"exact", true}, {"limit", 2},
	}}}

	explain := func(t *testing.T, pipeline bson.A, verbosity string) bson.M {
		t.Helper()
		command := bson.D{{"aggregate", collection.Name()}, {"pipeline", pipeline}, {"cursor", bson.D{}}}
		var response bson.M
		err := collection.Database().RunCommand(ctx, bson.D{{"explain", command}, {"verbosity", verbosity}}).Decode(&response)
		require.NoError(t, err)
		return response
	}
	assertBranch := func(t *testing.T, branch bson.A, expected bson.D) {
		t.Helper()
		require.Len(t, branch, len(expected))
		for i, stage := range branch {
			stat := stage.(bson.M)
			require.Contains(t, stat, expected[i].Key)
			require.EqualValues(t, expected[i].Value, stat["nReturned"])
			require.GreaterOrEqual(t, stat["executionTimeMillisEstimate"], int64(0))
		}
	}

	for _, name := range []string{"$rankFusion", "$scoreFusion"} {
		t.Run(name, func(t *testing.T) {
			recent, empty := bson.A{sort, limit}, bson.A{noMatch, sort}
			expectedRecent := bson.D{{"$sort", 2}, {"$limit", 2}}
			expectedEmpty := bson.D{{"$match", 0}, {"$sort", 0}}
			if name == "$scoreFusion" {
				recent = append(bson.A{score}, recent...)
				empty = bson.A{noMatch, score}
				expectedRecent = append(bson.D{{"$score", 3}}, expectedRecent...)
				expectedEmpty = bson.D{{"$match", 0}, {"$score", 0}}
			}

			input := bson.D{{"pipelines", bson.D{
				{"near", bson.A{vector}}, {"recent", recent}, {"empty", empty},
			}}}
			if name == "$scoreFusion" {
				input = append(input, bson.E{Key: "normalization", Value: "none"})
			}
			fusion := bson.D{{name, bson.D{{"input", input}}}}

			assertFusion := func(t *testing.T, stage bson.M, returned int64) {
				t.Helper()
				require.EqualValues(t, returned, stage["nReturned"])
				require.GreaterOrEqual(t, stage["executionTimeMillisEstimate"], int64(0))
				spec := stage[name].(bson.M)
				pipelines := spec["input"].(bson.M)["pipelines"].(bson.M)
				require.Len(t, pipelines, 3)
				assertBranch(t, pipelines["near"].(bson.A), bson.D{{"$vectorSearch", 2}})
				assertBranch(t, pipelines["recent"].(bson.A), expectedRecent)
				assertBranch(t, pipelines["empty"].(bson.A), expectedEmpty)
			}

			for _, verbosity := range []string{"executionStats", "allPlansExecution"} {
				response := explain(t, bson.A{fusion}, verbosity)
				stages := response["stages"].(bson.A)
				require.Len(t, stages, 1)
				assertFusion(t, stages[0].(bson.M), 3)
			}

			response := explain(t, bson.A{noMatch, bson.D{{"$unionWith", bson.D{
				{"coll", collection.Name()}, {"pipeline", bson.A{fusion}},
			}}}, bson.D{{"$limit", 1}}}, "executionStats")
			stages := response["stages"].(bson.A)
			require.Len(t, stages, 3)
			union := stages[1].(bson.M)["$unionWith"].(bson.M)["pipeline"].(bson.A)
			require.Len(t, union, 1)
			assertFusion(t, union[0].(bson.M), 1)

			planner := explain(t, bson.A{fusion}, "queryPlanner")
			require.NotContains(t, planner, "executionStats")
		})
	}
}

func TestExplainAggregateCommandBindings(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	for _, tc := range []struct {
		name     string
		bindings any
		code     int32
	}{
		{"Constant", bson.D{{"limit", 1}}, 0},
		{"WrongType", "invalid", 14},
		{"FieldReference", bson.D{{"value", "$field"}}, 4890500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, source := range []any{collection.Name(), 1} {
				pipeline := bson.A{}
				if source == 1 {
					pipeline = append(pipeline, bson.D{{"$documents", bson.A{bson.D{{"value", 1}}}}})
				}
				command := bson.D{{"aggregate", source}, {"pipeline", pipeline}, {"cursor", bson.D{}}, {"let", tc.bindings}}
				for _, mode := range []string{"aggregate", "queryPlanner", "executionStats", "allPlansExecution"} {
					request := command
					if mode != "aggregate" {
						request = bson.D{{"explain", command}, {"verbosity", mode}}
					}
					err := collection.Database().RunCommand(ctx, request).Err()
					if tc.code == 0 {
						require.NoError(t, err, "%v %s", source, mode)
						continue
					}
					var cmdErr mongo.CommandError
					require.ErrorAs(t, err, &cmdErr, "%v %s", source, mode)
					require.Equal(t, tc.code, cmdErr.Code, "%v %s", source, mode)
				}
			}
		})
	}
}

func TestExplainAggregateStageVariables(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	project := func(value any) bson.D {
		return bson.D{{"$project", bson.D{{"value", value}}}}
	}
	lookup := func(pipeline bson.A) bson.D {
		return bson.D{{"$lookup", bson.D{
			{"from", collection.Name()}, {"as", "joined"},
			{"let", bson.D{{"local", "$field"}}}, {"pipeline", pipeline},
		}}}
	}
	facet := func(pipeline bson.A) bson.D {
		return bson.D{{"$facet", bson.D{{"branch", pipeline}}}}
	}
	for _, tc := range []struct {
		name     string
		pipeline bson.A
		code     int32
	}{
		{"DefinedCommandVariable", bson.A{project("$$bound")}, 0},
		{"UndefinedVariable", bson.A{project("$$missing")}, 17276},
		{"Literal", bson.A{project(bson.D{{"$literal", "$$missing"}})}, 0},
		{"UnreachableBranch", bson.A{project(bson.D{{"$cond", bson.A{true, 1, "$$missing"}}})}, 17276},
		{"NestedLookupScope", bson.A{lookup(bson.A{facet(bson.A{project("$$local")})})}, 0},
		{"NestedUndefinedVariable", bson.A{lookup(bson.A{facet(bson.A{project("$$missing")})})}, 17276},
		{"LookupVariableOutsideScope", bson.A{lookup(bson.A{project("$$local")}), project("$$local")}, 17276},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, source := range []any{collection.Name(), 1} {
				pipeline := tc.pipeline
				if source == 1 {
					pipeline = append(bson.A{bson.D{{"$documents", bson.A{bson.D{{"field", 1}}}}}}, pipeline...)
				}
				command := bson.D{{"aggregate", source}, {"pipeline", pipeline}, {"cursor", bson.D{}}, {"let", bson.D{{"bound", 5}}}}
				for _, mode := range []string{"queryPlanner", "executionStats", "allPlansExecution"} {
					request := bson.D{{"explain", command}, {"verbosity", mode}}
					err := collection.Database().RunCommand(ctx, request).Err()
					if tc.code == 0 {
						require.NoError(t, err, "%v %s", source, mode)
						continue
					}
					var cmdErr mongo.CommandError
					require.ErrorAs(t, err, &cmdErr, "%v %s", source, mode)
					require.Equal(t, tc.code, cmdErr.Code, "%v %s", source, mode)
				}
			}
		})
	}
}

func TestExplainAggregateConstantExpressions(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	project := func(value any) bson.D {
		return bson.D{{"$project", bson.D{{"value", value}}}}
	}
	divide := func(numerator, divisor any) bson.D {
		return bson.D{{"$divide", bson.A{numerator, divisor}}}
	}
	invalid := project(divide(1, bson.D{{"$subtract", bson.A{5, 5}}}))
	for _, tc := range []struct {
		name  string
		stage bson.D
		code  int32
	}{
		{"FoldedDivision", invalid, 2},
		{"CommandConstant", project(divide(1, "$$zero")), 2},
		{"NestedFacet", bson.D{{"$facet", bson.D{{"branch", bson.A{invalid}}}}}, 2},
		{"DocumentDependent", project(divide("$value", 0)), 0},
		{"UnreachedBranch", project(bson.D{{"$cond", bson.A{true, 1, divide(1, 0)}}}), 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, source := range []any{collection.Name(), 1} {
				pipeline := bson.A{bson.D{{"$match", bson.D{{"_id", -1}}}}, tc.stage}
				if source == 1 {
					pipeline = append(bson.A{bson.D{{"$documents", bson.A{bson.D{{"value", 1}}}}}}, pipeline...)
				}
				command := bson.D{{"aggregate", source}, {"pipeline", pipeline}, {"cursor", bson.D{}}, {"let", bson.D{{"zero", 0}}}}
				for _, mode := range []string{"queryPlanner", "executionStats", "allPlansExecution"} {
					request := bson.D{{"explain", command}, {"verbosity", mode}}
					err := collection.Database().RunCommand(ctx, request).Err()
					if tc.code == 0 {
						require.NoError(t, err, "%v %s", source, mode)
						continue
					}
					var cmdErr mongo.CommandError
					require.ErrorAs(t, err, &cmdErr, "%v %s", source, mode)
					require.Equal(t, tc.code, cmdErr.Code, "%v %s", source, mode)
					require.Contains(t, cmdErr.Message, "can't $divide by zero")
				}
			}
		})
	}
}

func TestExplainAggregateStageShape(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	empty := bson.D{}
	multiple := bson.D{{"$limit", 1}, {"$skip", 1}}
	for _, tc := range []struct {
		name  string
		stage bson.D
	}{
		{"Empty", empty},
		{"MultipleFields", multiple},
		{"NestedFacet", bson.D{{"$facet", bson.D{{"branch", bson.A{empty}}}}}},
		{"NestedLookup", bson.D{{"$lookup", bson.D{{"from", collection.Name()}, {"as", "joined"}, {"pipeline", bson.A{multiple}}}}}},
		{"NestedUnion", bson.D{{"$unionWith", bson.D{{"coll", collection.Name()}, {"pipeline", bson.A{multiple}}}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, source := range []any{collection.Name(), 1} {
				pipeline := bson.A{tc.stage}
				if source == 1 {
					pipeline = append(bson.A{bson.D{{"$documents", bson.A{bson.D{{"value", 1}}}}}}, pipeline...)
				}
				command := bson.D{{"aggregate", source}, {"pipeline", pipeline}, {"cursor", bson.D{}}}
				for _, mode := range []string{"queryPlanner", "executionStats", "allPlansExecution"} {
					request := bson.D{{"explain", command}, {"verbosity", mode}}
					var cmdErr mongo.CommandError
					err := collection.Database().RunCommand(ctx, request).Err()
					require.ErrorAs(t, err, &cmdErr, "%v %s", source, mode)
					require.EqualValues(t, 40323, cmdErr.Code, "%v %s", source, mode)
				}
			}
		})
	}
}

func TestExplainAggregateStageNames(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	unknown := bson.D{{"$ferretUnknownStageForTest", bson.D{}}}
	for _, tc := range []struct {
		name  string
		stage bson.D
	}{
		{"TopLevel", unknown},
		{"Facet", bson.D{{"$facet", bson.D{{"branch", bson.A{unknown}}}}}},
		{"Lookup", bson.D{{"$lookup", bson.D{{"from", collection.Name()}, {"as", "joined"}, {"pipeline", bson.A{unknown}}}}}},
		{"Union", bson.D{{"$unionWith", bson.D{{"coll", collection.Name()}, {"pipeline", bson.A{unknown}}}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, source := range []any{collection.Name(), 1} {
				pipeline := bson.A{tc.stage}
				if source == 1 {
					pipeline = append(bson.A{bson.D{{"$documents", bson.A{bson.D{{"value", 1}}}}}}, pipeline...)
				}
				command := bson.D{{"aggregate", source}, {"pipeline", pipeline}, {"cursor", bson.D{}}}
				for _, mode := range []string{"queryPlanner", "executionStats", "allPlansExecution"} {
					request := bson.D{{"explain", command}, {"verbosity", mode}}
					var cmdErr mongo.CommandError
					err := collection.Database().RunCommand(ctx, request).Err()
					require.ErrorAs(t, err, &cmdErr, "%v %s", source, mode)
					require.EqualValues(t, 40324, cmdErr.Code, "%v %s", source, mode)
					require.Contains(t, cmdErr.Message, "$ferretUnknownStageForTest")
				}
			}
		})
	}
}

func TestExplainAggregateStageArguments(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	scopedLookup := bson.D{{"$lookup", bson.D{
		{"from", collection.Name()}, {"as", "joined"}, {"let", bson.D{{"local", "$value"}}},
		{"pipeline", bson.A{
			bson.D{{"$group", bson.D{{"_id", bson.D{{"$add", bson.A{"$value", "$$local"}}}}}}},
			bson.D{{"$setWindowFields", bson.D{{"output", bson.D{{"total", bson.D{{"$sum", "$$local"}}}}}}}},
		}},
	}}}
	lateDocuments := bson.A{bson.D{{"$limit", 1}}, bson.D{{"$documents", bson.A{}}}}
	repeatedDocuments := bson.A{bson.D{{"$documents", bson.A{}}}, bson.D{{"$documents", bson.A{}}}}
	geoNear := bson.D{{"$geoNear", bson.D{{"near", bson.A{0, 0}}, {"distanceField", "distance"}}}}
	lateGeoNear := bson.A{bson.D{{"$limit", 1}}, geoNear}
	inlineGeoNear := bson.A{bson.D{{"$documents", bson.A{}}}, geoNear}
	for _, tc := range []struct {
		name  string
		stage bson.D
		code  int32
	}{
		{"GroupAndWindowLookupVariable", scopedLookup, 0},
		{"ZeroLimit", bson.D{{"$limit", 0}}, 15958},
		{"UnknownLookupOption", bson.D{{"$lookup", bson.D{{"from", collection.Name()}, {"as", "joined"}, {"localField", "value"}, {"foreignField", "value"}, {"extra", true}}}}, 9},
		{"UnknownPipelineLookupOption", bson.D{{"$lookup", bson.D{{"from", collection.Name()}, {"as", "joined"}, {"pipeline", bson.A{}}, {"extra", true}}}}, 9},
		{"MissingPipelineLookupForeignField", bson.D{{"$lookup", bson.D{{"from", collection.Name()}, {"as", "joined"}, {"pipeline", bson.A{}}, {"localField", "value"}}}}, 9},
		{"MissingPipelineLookupLocalField", bson.D{{"$lookup", bson.D{{"from", collection.Name()}, {"as", "joined"}, {"pipeline", bson.A{}}, {"foreignField", "value"}}}}, 9},
		{"EmptyLookupAs", bson.D{{"$lookup", bson.D{{"from", collection.Name()}, {"as", ""}, {"pipeline", bson.A{}}}}}, 9},
		{"EmptyPipelineLookupLocalField", bson.D{{"$lookup", bson.D{{"from", collection.Name()}, {"as", "joined"}, {"pipeline", bson.A{}}, {"localField", ""}, {"foreignField", "value"}}}}, 9},
		{"EqualityLookupWithLet", bson.D{{"$lookup", bson.D{{"from", collection.Name()}, {"as", "joined"}, {"let", bson.D{{"min", 5}}}, {"localField", "value"}, {"foreignField", "value"}}}}, 9},
		{"EmptyEqualityLookupForeignField", bson.D{{"$lookup", bson.D{{"from", collection.Name()}, {"as", "joined"}, {"localField", "value"}, {"foreignField", ""}}}}, 9},
		{"LookupOut", bson.D{{"$lookup", bson.D{{"from", collection.Name()}, {"as", "joined"}, {"pipeline", bson.A{bson.D{{"$out", "never_written"}}}}}}}, 51047},
		{"LookupMerge", bson.D{{"$lookup", bson.D{{"from", collection.Name()}, {"as", "joined"}, {"pipeline", bson.A{bson.D{{"$merge", "never_written"}}}}}}}, 51047},
		{"UnionOut", bson.D{{"$unionWith", bson.D{{"coll", collection.Name()}, {"pipeline", bson.A{bson.D{{"$out", "never_written"}}}}}}}, 31441},
		{"UnionMerge", bson.D{{"$unionWith", bson.D{{"coll", collection.Name()}, {"pipeline", bson.A{bson.D{{"$merge", "never_written"}}}}}}}, 31441},
		{"InlineUnionOut", bson.D{{"$unionWith", bson.D{{"pipeline", bson.A{bson.D{{"$documents", bson.A{}}}, bson.D{{"$out", "never_written"}}}}}}}, 31441},
		{"InlineLookupMerge", bson.D{{"$lookup", bson.D{{"as", "joined"}, {"pipeline", bson.A{bson.D{{"$documents", bson.A{}}}, bson.D{{"$merge", "never_written"}}}}}}}, 51047},
		{"LateGeoNearInUnion", bson.D{{"$unionWith", bson.D{{"coll", collection.Name()}, {"pipeline", lateGeoNear}}}}, 40603},
		{"GeoNearAfterInlineUnionSource", bson.D{{"$unionWith", bson.D{{"pipeline", inlineGeoNear}}}}, 40603},
		{"LateDocumentsInLookup", bson.D{{"$lookup", bson.D{{"from", collection.Name()}, {"as", "joined"}, {"pipeline", lateDocuments}}}}, 40602},
		{"LateDocumentsInInlineLookup", bson.D{{"$lookup", bson.D{{"as", "joined"}, {"pipeline", lateDocuments}}}}, 9},
		{"LateDocumentsInUnion", bson.D{{"$unionWith", bson.D{{"coll", collection.Name()}, {"pipeline", lateDocuments}}}}, 40602},
		{"LateDocumentsInInlineUnion", bson.D{{"$unionWith", bson.D{{"pipeline", lateDocuments}}}}, 9},
		{"RepeatedDocumentsInInlineLookup", bson.D{{"$lookup", bson.D{{"as", "joined"}, {"pipeline", repeatedDocuments}}}}, 40602},
		{"RepeatedDocumentsInInlineUnion", bson.D{{"$unionWith", bson.D{{"pipeline", repeatedDocuments}}}}, 40602},
		{"EmptyLookupFrom", bson.D{{"$lookup", bson.D{{"from", ""}, {"as", "joined"}, {"pipeline", bson.A{}}}}}, 73},
		{"MissingLookupFromWithoutDocuments", bson.D{{"$lookup", bson.D{{"as", "joined"}, {"pipeline", bson.A{}}}}}, 9},
		{"LookupFromWithDocuments", bson.D{{"$lookup", bson.D{{"from", collection.Name()}, {"as", "joined"}, {"pipeline", bson.A{bson.D{{"$documents", bson.A{}}}}}}}}, 73},
		{"EmptyUnionName", bson.D{{"$unionWith", ""}}, 73},
		{"EmptyUnionCollection", bson.D{{"$unionWith", bson.D{{"coll", ""}}}}, 73},
		{"MissingUnionCollectionAndPipeline", bson.D{{"$unionWith", bson.D{}}}, 9},
		{"MissingUnionCollectionWithoutDocuments", bson.D{{"$unionWith", bson.D{{"pipeline", bson.A{}}}}}, 9},
		{"UnionCollectionWithDocuments", bson.D{{"$unionWith", bson.D{{"coll", collection.Name()}, {"pipeline", bson.A{bson.D{{"$documents", bson.A{}}}}}}}}, 73},
		{"NonObjectLookup", bson.D{{"$lookup", 1}}, 9},
		{"NonArrayLookupPipeline", bson.D{{"$lookup", bson.D{{"from", collection.Name()}, {"as", "joined"}, {"pipeline", 1}}}}, 14},
		{"NonObjectLookupLet", bson.D{{"$lookup", bson.D{{"from", collection.Name()}, {"as", "joined"}, {"let", 1}, {"pipeline", bson.A{}}}}}, 9},
		{"MissingLookupAs", bson.D{{"$lookup", bson.D{{"from", collection.Name()}, {"pipeline", bson.A{}}}}}, 9},
		{"NonObjectUnion", bson.D{{"$unionWith", 1}}, 9},
		{"NonStringUnionCollection", bson.D{{"$unionWith", bson.D{{"coll", 1}}}}, 14},
		{"NonArrayUnionPipeline", bson.D{{"$unionWith", bson.D{{"coll", collection.Name()}, {"pipeline", 1}}}}, 14},
		{"UnknownUnionOption", bson.D{{"$unionWith", bson.D{{"coll", collection.Name()}, {"extra", true}}}}, 40415},
		{"NonObjectFacet", bson.D{{"$facet", 1}}, 40169},
		{"EmptyFacet", bson.D{{"$facet", bson.D{}}}, 40169},
		{"NonArrayFacetBranch", bson.D{{"$facet", bson.D{{"branch", 1}}}}, 40170},
		{"NonObjectFacetStage", bson.D{{"$facet", bson.D{{"branch", bson.A{1}}}}}, 40171},
		{"DisallowedFacetStage", bson.D{{"$facet", bson.D{{"branch", bson.A{bson.D{{"$out", "never_written"}}}}}}}, 40600},
		{"EmptyFacetBranch", bson.D{{"$facet", bson.D{{"branch", bson.A{}}}}}, 0},
		{"NonObjectGroup", bson.D{{"$group", 1}}, 15947},
		{"MissingGroupKey", bson.D{{"$group", bson.D{}}}, 15955},
		{"InvalidAccumulator", bson.D{{"$group", bson.D{{"_id", nil}, {"total", 1}}}}, 40234},
		{"RankWithoutSort", bson.D{{"$setWindowFields", bson.D{{"output", bson.D{{"rank", bson.D{{"$rank", bson.D{}}}}}}}}}, 5371602},
		{"GroupCommandVariable", bson.D{{"$group", bson.D{{"_id", bson.D{{"$add", bson.A{"$value", "$$step"}}}}}}}, 0},
		{"WindowCommandVariable", bson.D{{"$setWindowFields", bson.D{{"output", bson.D{{"total", bson.D{{"$sum", "$$step"}}}}}}}}, 0},
		{"EmptyProjection", bson.D{{"$project", bson.D{}}}, 51272},
		{"MixedProjection", bson.D{{"$project", bson.D{{"include", 1}, {"exclude", 0}}}}, 31254},
		{"NonObjectSet", bson.D{{"$set", 1}}, 40272},
		{"NonObjectAddFields", bson.D{{"$addFields", 1}}, 40272},
		{"NonObjectMatch", bson.D{{"$match", 1}}, 15959},
		{"NonObjectReplaceRoot", bson.D{{"$replaceRoot", 1}}, 40229},
		{"MissingNewRoot", bson.D{{"$replaceRoot", bson.D{}}}, 40414},
		{"UnknownReplaceRootField", bson.D{{"$replaceRoot", bson.D{{"newRoot", "$$ROOT"}, {"extra", true}}}}, 40415},
		{"NegativeSkip", bson.D{{"$skip", -1}}, 5107200},
		{"EmptySort", bson.D{{"$sort", bson.D{}}}, 15976},
		{"EmptyCountField", bson.D{{"$count", ""}}, 40157},
		{"MissingSampleSize", bson.D{{"$sample", bson.D{}}}, 28749},
		{"EmptyUnsetPaths", bson.D{{"$unset", bson.A{}}}, 31119},
		{"UnwindWithoutPrefix", bson.D{{"$unwind", "value"}}, 28818},
		{"NestedFacet", bson.D{{"$facet", bson.D{{"branch", bson.A{bson.D{{"$limit", 0}}}}}}}, 15958},
		{"NestedLookup", bson.D{{"$lookup", bson.D{{"from", collection.Name()}, {"as", "joined"}, {"pipeline", bson.A{bson.D{{"$limit", 0}}}}}}}, 15958},
		{"NestedUnion", bson.D{{"$unionWith", bson.D{{"coll", collection.Name()}, {"pipeline", bson.A{bson.D{{"$limit", 0}}}}}}}, 15958},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, source := range []any{collection.Name(), 1} {
				pipeline := bson.A{tc.stage}
				if source == 1 {
					pipeline = append(bson.A{bson.D{{"$documents", bson.A{bson.D{{"value", 1}}}}}}, pipeline...)
				}
				command := bson.D{{"aggregate", source}, {"pipeline", pipeline}, {"cursor", bson.D{}}, {"let", bson.D{{"step", 1}}}}
				modes := []string{"queryPlanner", "executionStats", "allPlansExecution"}
				if tc.code == 51047 || tc.code == 31441 || tc.code == 40602 || tc.code == 40603 || tc.name == "LateDocumentsInInlineLookup" || tc.name == "LateDocumentsInInlineUnion" {
					modes = append(modes, "aggregate")
				}
				for _, mode := range modes {
					request := command
					if mode != "aggregate" {
						request = bson.D{{"explain", command}, {"verbosity", mode}}
					}
					var cmdErr mongo.CommandError
					err := collection.Database().RunCommand(ctx, request).Err()
					if tc.code == 0 {
						require.NoError(t, err, "%v %s", source, mode)
						continue
					}
					require.ErrorAs(t, err, &cmdErr, "%v %s", source, mode)
					require.Equal(t, tc.code, cmdErr.Code, "%v %s", source, mode)
				}
			}
		})
	}
}

func TestExplainLookupGeoNearPlacement(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"_id", 1}})
	require.NoError(t, err)
	geoNear := bson.D{{"$geoNear", bson.D{{"near", bson.A{0, 0}}, {"distanceField", "distance"}}}}
	for _, tc := range []struct {
		name   string
		lookup bson.D
	}{
		{"Collection", bson.D{{"from", collection.Name()}, {"as", "joined"}, {"pipeline", bson.A{bson.D{{"$limit", 1}}, geoNear}}}},
		{"Inline", bson.D{{"as", "joined"}, {"pipeline", bson.A{bson.D{{"$documents", bson.A{bson.D{{"value", 1}}}}}, geoNear}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, id := range []int{0, 1} {
				pipeline := bson.A{bson.D{{"$match", bson.D{{"_id", id}}}}, bson.D{{"$lookup", tc.lookup}}}
				command := bson.D{{"aggregate", collection.Name()}, {"pipeline", pipeline}, {"cursor", bson.D{}}}
				for _, mode := range []string{"aggregate", "queryPlanner", "executionStats", "allPlansExecution"} {
					request := command
					if mode != "aggregate" {
						request = bson.D{{"explain", command}, {"verbosity", mode}}
					}
					err := collection.Database().RunCommand(ctx, request).Err()
					if id == 0 || mode == "queryPlanner" {
						require.NoError(t, err, "id=%d %s", id, mode)
						continue
					}
					var cmdErr mongo.CommandError
					require.ErrorAs(t, err, &cmdErr, "id=%d %s", id, mode)
					require.EqualValues(t, 40603, cmdErr.Code, "id=%d %s", id, mode)
				}
			}
		})
	}
}

func TestExplainGeoNearPlacement(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	geoNear := bson.D{{"$geoNear", bson.D{{"near", bson.A{0, 0}}, {"distanceField", "distance"}}}}
	for _, source := range []any{collection.Name(), 1} {
		pipeline := bson.A{bson.D{{"$limit", 1}}, geoNear}
		if source == 1 {
			pipeline[0] = bson.D{{"$documents", bson.A{bson.D{{"value", 1}}}}}
		}
		command := bson.D{{"aggregate", source}, {"pipeline", pipeline}, {"cursor", bson.D{}}}
		for _, mode := range []string{"aggregate", "queryPlanner", "executionStats", "allPlansExecution"} {
			request := command
			if mode != "aggregate" {
				request = bson.D{{"explain", command}, {"verbosity", mode}}
			}
			var cmdErr mongo.CommandError
			err := collection.Database().RunCommand(ctx, request).Err()
			require.ErrorAs(t, err, &cmdErr, "%v %s", source, mode)
			require.EqualValues(t, 40603, cmdErr.Code, "%v %s", source, mode)
		}
	}
}

func TestExplainGeoNearOptions(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	near := bson.A{0, 0}
	point := bson.D{{"type", "Point"}, {"coordinates", near}}
	_, err := collection.InsertOne(ctx, bson.D{{"location", point}})
	require.NoError(t, err)
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"location", "2dsphere"}}})
	require.NoError(t, err)
	for _, tc := range []struct {
		name string
		spec any
		code int32
	}{
		{"NonObject", 1, 10065},
		{"MissingNear", bson.D{{"distanceField", "distance"}}, 5860400},
		{"UnknownOption", bson.D{{"near", near}, {"distanceField", "distance"}, {"extra", true}}, 2},
		{"WrongKeyType", bson.D{{"near", near}, {"distanceField", "distance"}, {"key", 1}}, 14},
		{"WrongDistanceFieldType", bson.D{{"near", near}, {"distanceField", 1}}, 16606},
		{"WrongQueryType", bson.D{{"near", near}, {"distanceField", "distance"}, {"query", 1}}, 14},
		{"WrongNearType", bson.D{{"near", 1}, {"distanceField", "distance"}}, 5860401},
		{"EmptyKey", bson.D{{"near", point}, {"distanceField", "distance"}, {"key", ""}}, 2},
		{"EmptyDistanceField", bson.D{{"near", point}, {"distanceField", ""}}, 40352},
		{"EmptyIncludeLocs", bson.D{{"near", point}, {"distanceField", "distance"}, {"includeLocs", ""}}, 40352},
		{"TrailingDotDistance", bson.D{{"near", point}, {"distanceField", "result."}}, 40353},
		{"LeadingDotInclude", bson.D{{"near", point}, {"distanceField", "distance"}, {"includeLocs", ".point"}}, 15998},
		{"DottedDistanceWithEmptyComponent", bson.D{{"near", point}, {"distanceField", "result..distance"}}, 15998},
		{"DottedIncludeWithEmptyComponent", bson.D{{"near", point}, {"distanceField", "distance"}, {"includeLocs", "result..point"}}, 15998},
		{"DollarPrefixedDistance", bson.D{{"near", point}, {"distanceField", "$distance"}}, 16410},
		{"DollarPrefixedIncludeComponent", bson.D{{"near", point}, {"distanceField", "distance"}, {"includeLocs", "result.$point"}}, 16410},
		{"NullByteDistance", bson.D{{"near", point}, {"distanceField", "distance\x00name"}}, 16411},
		{"OneCoordinate", bson.D{{"near", bson.A{0}}, {"distanceField", "distance"}}, 2},
		{"NonNumericCoordinate", bson.D{{"near", bson.A{"x", 0}}, {"distanceField", "distance"}}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pipeline := bson.A{bson.D{{"$geoNear", tc.spec}}}
			cmd := bson.D{{"aggregate", collection.Name()}, {"pipeline", pipeline}, {"cursor", bson.D{}}}
			for _, mode := range []string{"aggregate", "queryPlanner", "executionStats", "allPlansExecution"} {
				request := cmd
				if mode != "aggregate" {
					request = bson.D{{"explain", cmd}, {"verbosity", mode}}
				}
				var cmdErr mongo.CommandError
				err := collection.Database().RunCommand(ctx, request).Err()
				require.ErrorAs(t, err, &cmdErr, "%s", mode)
				require.Equal(t, tc.code, cmdErr.Code, "%s", mode)
			}
		})
	}
}

func TestExplainGeoNearIndexes(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	point := bson.D{{"type", "Point"}, {"coordinates", bson.A{0, 0}}}
	_, err := collection.InsertOne(ctx, bson.D{{"first", point}, {"second", point}})
	require.NoError(t, err)
	explain := func(key string, near any) error {
		spec := bson.D{{"near", near}, {"distanceField", "distance"}}
		if key != "" {
			spec = append(spec, bson.E{Key: "key", Value: key})
		}
		command := bson.D{
			{"aggregate", collection.Name()}, {"pipeline", bson.A{bson.D{{"$geoNear", spec}}}},
			{"cursor", bson.D{}}, {"let", bson.D{{"origin", point}}},
		}
		return collection.Database().RunCommand(ctx, bson.D{{"explain", command}, {"verbosity", "queryPlanner"}}).Err()
	}
	requireCode := func(t *testing.T, code int32, err error) {
		t.Helper()
		var cmdErr mongo.CommandError
		require.ErrorAs(t, err, &cmdErr)
		require.Equal(t, code, cmdErr.Code)
	}
	t.Run("MissingIndex", func(t *testing.T) { requireCode(t, 27, explain("", point)) })
	t.Run("MissingExplicitKey", func(t *testing.T) { requireCode(t, 291, explain("missing", point)) })
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"first", "2dsphere"}}})
	require.NoError(t, err)
	t.Run("SingleIndex", func(t *testing.T) { require.NoError(t, explain("", "$$origin")) })
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"second", "2dsphere"}}})
	require.NoError(t, err)
	t.Run("AmbiguousIndexes", func(t *testing.T) { requireCode(t, 27, explain("", point)) })
	t.Run("UnindexedKey", func(t *testing.T) { requireCode(t, 291, explain("missing", point)) })
	t.Run("ExplicitKey", func(t *testing.T) { require.NoError(t, explain("second", point)) })
}

func TestExplainUnionGeoNearIndexes(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	foreign := collection.Database().Collection(collection.Name() + "_geo")
	t.Cleanup(func() { _ = foreign.Drop(ctx) })
	point := bson.D{{"type", "Point"}, {"coordinates", bson.A{0, 0}}}
	_, err := collection.InsertOne(ctx, bson.D{{"location", point}})
	require.NoError(t, err)
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"location", "2dsphere"}}})
	require.NoError(t, err)
	_, err = foreign.InsertOne(ctx, bson.D{{"location", point}})
	require.NoError(t, err)
	explain := func(spec bson.D) error {
		union := bson.D{{"coll", foreign.Name()}, {"pipeline", bson.A{bson.D{{"$geoNear", spec}}}}}
		cmd := bson.D{
			{"aggregate", collection.Name()}, {"pipeline", bson.A{bson.D{{"$unionWith", union}}}},
			{"cursor", bson.D{}}, {"let", bson.D{{"origin", point}}},
		}
		return collection.Database().RunCommand(ctx, bson.D{{"explain", cmd}, {"verbosity", "queryPlanner"}}).Err()
	}
	t.Run("MalformedOptions", func(t *testing.T) {
		var cmdErr mongo.CommandError
		require.ErrorAs(t, explain(bson.D{{"distanceField", "distance"}}), &cmdErr)
		require.EqualValues(t, 5860400, cmdErr.Code)
	})
	t.Run("MissingForeignIndex", func(t *testing.T) {
		var cmdErr mongo.CommandError
		require.ErrorAs(t, explain(bson.D{{"near", point}, {"distanceField", "distance"}}), &cmdErr)
		require.EqualValues(t, 27, cmdErr.Code)
	})
	_, err = foreign.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"location", "2dsphere"}}})
	require.NoError(t, err)
	t.Run("ForeignIndexAndCommandVariable", func(t *testing.T) {
		require.NoError(t, explain(bson.D{{"near", "$$origin"}, {"key", "location"}, {"distanceField", "distance"}}))
	})
}

func TestExplainGeoNearHint(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	point := bson.D{{"type", "Point"}, {"coordinates", bson.A{0, 0}}}
	_, err := collection.InsertOne(ctx, bson.D{{"first", point}, {"second", point}})
	require.NoError(t, err)
	_, err = collection.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{"first", "2dsphere"}}},
		{Keys: bson.D{{"second", "2dsphere"}}},
		{Keys: bson.D{{"hidden", "2dsphere"}}, Options: options.Index().SetName("hidden_geo").SetHidden(true)},
		{Keys: bson.D{{"first", "2dsphere"}, {"tag", 1}}, Options: options.Index().SetName("geo_tag")},
	})
	require.NoError(t, err)
	for _, tc := range []struct {
		name, key string
		hint      any
		code      int32
	}{
		{"AmbiguousWithHint", "", "first_2dsphere", 27},
		{"MatchingHint", "first", "first_2dsphere", 0},
		{"MatchingPattern", "first", bson.D{{"first", "2dsphere"}}, 0},
		{"ConflictingHint", "first", "second_2dsphere", 291},
		{"MissingHint", "first", "missing", 2},
		{"NonGeoHint", "first", "_id_", 291},
		{"NaturalAscending", "first", bson.D{{"$natural", 1}}, 2},
		{"NaturalDescending", "first", bson.D{{"$natural", -1}}, 2},
		{"NaturalAmbiguous", "", bson.D{{"$natural", 1}}, 27},
		{"HiddenHint", "first", "hidden_geo", 2},
		{"CompoundPattern", "first", bson.D{{"first", "2dsphere"}, {"tag", 1}}, 0},
		{"ReversedCompoundPattern", "first", bson.D{{"tag", 1}, {"first", "2dsphere"}}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := bson.D{{"near", point}, {"distanceField", "distance"}}
			if tc.key != "" {
				spec = append(spec, bson.E{Key: "key", Value: tc.key})
			}
			command := bson.D{{"aggregate", collection.Name()}, {"pipeline", bson.A{bson.D{{"$geoNear", spec}}}}, {"cursor", bson.D{}}, {"hint", tc.hint}}
			for _, mode := range []string{"aggregate", "queryPlanner", "executionStats", "allPlansExecution"} {
				request := command
				if mode != "aggregate" {
					request = bson.D{{"explain", command}, {"verbosity", mode}}
				}
				err := collection.Database().RunCommand(ctx, request).Err()
				if tc.code == 0 {
					require.NoError(t, err, "%s", mode)
					continue
				}
				var cmdErr mongo.CommandError
				require.ErrorAs(t, err, &cmdErr, "%s", mode)
				require.Equal(t, tc.code, cmdErr.Code, "%s", mode)
			}
		})
	}
}

func TestExplainGeoNearMixedIndexBounds(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"location", bson.A{0, 0}}, {"sphereOnly", bson.A{0, 0}}})
	require.NoError(t, err)
	_, err = collection.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{"location", "2d"}}, Options: options.Index().SetMin(-10).SetMax(10)},
		{Keys: bson.D{{"location", "2dsphere"}}},
		{Keys: bson.D{{"sphereOnly", "2dsphere"}}},
	})
	require.NoError(t, err)
	for _, tc := range []struct {
		name, hint, key string
		x               int
		spherical       bool
		code            int32
	}{
		{"PlanarWithinBounds", "location_2d", "", 0, false, 0},
		{"LegacyPointWithOnlySphericalIndex", "", "sphereOnly", 0, false, 291},
		{"LegacyPointWithSphericalHint", "location_2dsphere", "", 0, false, 291},
		{"ExplicitKeyLegacyPointWithSphericalHint", "location_2dsphere", "location", 0, false, 291},
		{"SphericalHintOutsidePlanarBounds", "location_2dsphere", "", 20, true, 0},
		{"ExplicitKeySphericalHintOutsidePlanarBounds", "location_2dsphere", "location", 20, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := bson.D{{"near", bson.A{tc.x, 0}}, {"distanceField", "distance"}, {"spherical", tc.spherical}}
			if tc.key != "" {
				spec = append(spec, bson.E{Key: "key", Value: tc.key})
			}
			command := bson.D{{"aggregate", collection.Name()}, {"pipeline", bson.A{bson.D{{"$geoNear", spec}}}}, {"cursor", bson.D{}}}
			if tc.hint != "" {
				command = append(command, bson.E{Key: "hint", Value: tc.hint})
			}
			for _, mode := range []string{"aggregate", "queryPlanner", "executionStats", "allPlansExecution"} {
				request := command
				if mode != "aggregate" {
					request = bson.D{{"explain", command}, {"verbosity", mode}}
				}
				err := collection.Database().RunCommand(ctx, request).Err()
				if tc.code != 0 {
					var cmdErr mongo.CommandError
					require.ErrorAs(t, err, &cmdErr, "%s", mode)
					require.Equal(t, tc.code, cmdErr.Code, "%s", mode)
				} else {
					require.NoError(t, err, "%s", mode)
				}
			}
		})
	}
}

func TestExplainGeoNearPlanarBounds(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"location", bson.A{0, 0}}})
	require.NoError(t, err)
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{"location", "2d"}}, Options: options.Index().SetMin(-10).SetMax(10),
	})
	require.NoError(t, err)
	for _, tc := range []struct {
		name string
		x    int
		code int32
	}{
		{"BelowMinimum", -11, 16433},
		{"AtMinimum", -10, 0},
		{"AtMaximum", 10, 0},
		{"AboveMaximum", 11, 16433},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := bson.D{{"near", bson.A{tc.x, 0}}, {"distanceField", "distance"}}
			command := bson.D{{"aggregate", collection.Name()}, {"pipeline", bson.A{bson.D{{"$geoNear", spec}}}}, {"cursor", bson.D{}}}
			for _, mode := range []string{"aggregate", "queryPlanner", "executionStats", "allPlansExecution"} {
				request := command
				if mode != "aggregate" {
					request = bson.D{{"explain", command}, {"verbosity", mode}}
				}
				err := collection.Database().RunCommand(ctx, request).Err()
				if tc.code == 0 || mode == "queryPlanner" {
					require.NoError(t, err, "%s", mode)
					continue
				}
				var cmdErr mongo.CommandError
				require.ErrorAs(t, err, &cmdErr, "%s", mode)
				require.Equal(t, tc.code, cmdErr.Code, "%s", mode)
			}
		})
	}
}

func TestFindLocaleCollation(t *testing.T) {
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{
		bson.M{"_id": 1, "letter": "Ä", "name": "École", "label": "item10", "tags": bson.A{"x", "B"}},
		bson.M{"_id": 2, "letter": "Å", "name": "ECOLE", "label": "item2", "tags": bson.A{"a", "Z"}},
		bson.M{"_id": 3, "letter": "Z", "name": "Other", "label": "item1", "tags": bson.A{"y"}},
	})
	require.NoError(t, err)
	_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"name", 1}}})
	require.NoError(t, err)
	locale := &options.Collation{Locale: "en", Strength: 1, NumericOrdering: true}
	filter := bson.M{"name": "ecole"}
	for _, limit := range []int64{0, 1} {
		cur, err := c.Find(ctx, filter, options.Find().SetCollation(locale).SetSort(bson.D{{"label", 1}}).SetBatchSize(1).SetLimit(limit).SetProjection(bson.M{"name": 1}))
		require.NoError(t, err)
		var got []bson.M
		require.NoError(t, cur.All(ctx, &got))
		want := []bson.M{{"_id": int32(2), "name": "ECOLE"}, {"_id": int32(1), "name": "École"}}
		if limit == 1 {
			want = want[:1]
		}
		require.Equal(t, want, got)
	}
	cur, err := c.Find(ctx, bson.M{"$and": bson.A{bson.M{"label": bson.M{"$gte": "ITEM2"}}, bson.M{"tags": bson.M{"$in": bson.A{"b", "A"}}}}}, options.Find().SetCollation(locale).SetSort(bson.D{{"tags", 1}}))
	require.NoError(t, err)
	var got []bson.M
	require.NoError(t, cur.All(ctx, &got))
	require.Len(t, got, 2)
	require.EqualValues(t, 2, got[0]["_id"])
	require.EqualValues(t, 1, got[1]["_id"])
	require.Equal(t, bson.A{"x", "B"}, got[1]["tags"])
	var reply bson.M
	cmd := bson.D{{"find", c.Name()}, {"filter", filter}, {"collation", bson.D{{"locale", "en"}, {"strength", 1}, {"numericOrdering", true}}}}
	require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"explain", cmd}, {"verbosity", "executionStats"}}).Decode(&reply))
	require.EqualValues(t, 2, reply["executionStats"].(bson.M)["nReturned"])
	require.ErrorIs(t, c.FindOne(ctx, filter, options.FindOne().SetCollation(&options.Collation{Locale: "simple"})).Err(), mongo.ErrNoDocuments)
	// A cursor without a sort continues filtering on getMore.
	cur, err = c.Find(ctx, filter, options.Find().SetCollation(locale).SetBatchSize(1))
	require.NoError(t, err)
	got = nil
	require.NoError(t, cur.All(ctx, &got))
	require.Len(t, got, 2)
	require.ElementsMatch(t, []any{"École", "ECOLE"}, []any{got[0]["name"], got[1]["name"]})
	// Swedish sorts Å before Ä, both after Z. A binary sort would
	// place Ä before Å. This query has no filter to transform.
	cur, err = c.Find(ctx, bson.M{}, options.Find().SetSort(bson.D{{"letter", 1}}).SetCollation(&options.Collation{Locale: "sv"}))
	require.NoError(t, err)
	got = nil
	require.NoError(t, cur.All(ctx, &got))
	require.Len(t, got, 3)
	require.Equal(t, []any{"Z", "Å", "Ä"}, []any{got[0]["letter"], got[1]["letter"], got[2]["letter"]})
	cur, err = c.Find(ctx, filter, options.Find().SetCollation(locale).SetReturnKey(true).SetHint(bson.D{{"$natural", 1}}))
	require.NoError(t, err)
	got = nil
	require.NoError(t, cur.All(ctx, &got))
	require.Equal(t, []bson.M{{}, {}}, got)
}

func TestCountDistinctLocaleCollation(t *testing.T) {
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{
		bson.M{"name": "École", "label": "Item10", "tags": bson.A{"Item10", "Item2", "item2"}, "obj": bson.M{"v": "É"}, "nested": bson.A{bson.A{"É"}}},
		bson.M{"name": "ECOLE", "label": "Item2", "tags": bson.A{"ITEM10"}, "obj": bson.M{"v": "e"}, "nested": bson.A{bson.A{"e"}}},
		bson.M{"name": "other", "tags": bson.A{"item1"}},
	})
	require.NoError(t, err)
	_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"name", 1}}})
	require.NoError(t, err)
	locale := bson.D{{"locale", "en"}, {"strength", 1}, {"numericOrdering", true}}
	query := bson.M{"name": bson.M{"$eq": "ecole", "$type": "string"}}
	count := bson.D{{"count", c.Name()}, {"query", query}, {"collation", locale}}
	distinct := bson.D{{"distinct", c.Name()}, {"key", "tags"}, {"query", query}, {"collation", locale}}
	run := func(cmd bson.D) bson.M {
		t.Helper()
		var reply bson.M
		require.NoError(t, c.Database().RunCommand(ctx, cmd).Decode(&reply))
		return reply
	}
	coll := &options.Collation{Locale: "en", Strength: 1, NumericOrdering: true}
	n, err := c.CountDocuments(ctx, query, options.Count().SetCollation(coll).SetSkip(1).SetLimit(1))
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	agg, err := c.Aggregate(ctx, mongo.Pipeline{
		{{"$match", query}}, {{"$sort", bson.D{{"name", 1}, {"_id", 1}}}}, {{"$count", "total"}},
	}, options.Aggregate().SetCollation(coll))
	require.NoError(t, err)
	var totals []bson.M
	require.NoError(t, agg.All(ctx, &totals))
	require.Len(t, totals, 1)
	require.EqualValues(t, 2, totals[0]["total"])
	sorted, err := c.Aggregate(ctx, mongo.Pipeline{
		{{"$match", query}}, {{"$sort", bson.D{{"label", 1}}}}, {{"$limit", 1}},
	}, options.Aggregate().SetCollation(coll))
	require.NoError(t, err)
	var rows []bson.M
	require.NoError(t, sorted.All(ctx, &rows))
	require.Len(t, rows, 1)
	require.Equal(t, "Item2", rows[0]["label"])
	require.EqualValues(t, 2, run(count)["n"])
	require.EqualValues(t, 1, run(append(count, bson.E{Key: "skip", Value: 1}, bson.E{Key: "limit", Value: 1}))["n"])
	require.EqualValues(t, 0, run(bson.D{{"count", c.Name()}, {"query", query}})["n"])
	values := run(distinct)["values"].(bson.A)
	require.Len(t, values, 2)
	require.Contains(t, []string{"Item2", "item2"}, values[0])
	require.Contains(t, []string{"Item10", "ITEM10"}, values[1])
	for _, key := range []string{"obj", "nested", "obj.v"} {
		result := run(bson.D{{"distinct", c.Name()}, {"key", key}, {"collation", locale}})["values"].(bson.A)
		require.Len(t, result, 1)
		v := result[0]
		switch key {
		case "obj":
			v = v.(bson.M)["v"]
		case "nested":
			v = v.(bson.A)[0]
		}
		require.Contains(t, []string{"É", "e"}, v)
	}
	if setup.IsMongoDB(t) {
		return
	}
	for _, cmd := range []bson.D{count, distinct} {
		stats := run(bson.D{{"explain", cmd}, {"verbosity", "executionStats"}})["executionStats"].(bson.M)
		if cmd[0].Key == "count" {
			require.EqualValues(t, 2, stats["executionStages"].(bson.M)["nCounted"])
		} else {
			require.EqualValues(t, 2, stats["nReturned"])
		}
		invalid := append(bson.D{}, cmd...)
		for i := range invalid {
			if invalid[i].Key == "query" {
				invalid[i].Value = bson.M{"name": bson.M{"$unsupported": "string"}}
			}
		}
		for _, bad := range []bson.D{invalid, {{"explain", invalid}}} {
			var failure mongo.CommandError
			require.ErrorAs(t, c.Database().RunCommand(ctx, bad).Err(), &failure)
			require.EqualValues(t, 238, failure.Code)
		}
	}
}

func TestGroupLocaleCollation(t *testing.T) {
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{
		bson.M{"_id": 1, "name": "École", "label": "Item10", "tags": bson.A{"Blue", "RED"}},
		bson.M{"_id": 2, "name": "ECOLE", "label": "Item2", "tags": bson.A{"blue", "red"}},
		bson.M{"_id": 3, "name": "Third", "label": "Item3", "tags": bson.A{"Green"}},
	})
	require.NoError(t, err)
	locale := options.Aggregate().SetCollation(&options.Collation{Locale: "en", Strength: 1, NumericOrdering: true})
	run := func(key any, opts ...*options.AggregateOptions) []bson.M {
		t.Helper()
		cur, err := c.Aggregate(ctx, mongo.Pipeline{
			{{"$sort", bson.D{{"_id", 1}}}},
			{{"$group", bson.D{
				{"_id", key}, {"n", bson.M{"$sum": 1}},
				{"names", bson.M{"$addToSet": "$name"}}, {"all", bson.M{"$push": "$name"}},
				{"min", bson.M{"$min": "$label"}}, {"max", bson.M{"$max": "$label"}},
				{"low", bson.M{"$minN": bson.M{"input": "$label", "n": 2}}},
				{"high", bson.M{"$maxN": bson.M{"input": "$label", "n": 2}}},
				{"first", bson.M{"$top": bson.M{"sortBy": bson.D{{"label", 1}}, "output": "$name"}}},
				{"last", bson.M{"$bottom": bson.M{"sortBy": bson.D{{"label", 1}}, "output": "$name"}}},
			}}},
			{{"$sort", bson.D{{"n", -1}}}},
		}, opts...)
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cur.All(ctx, &rows))
		return rows
	}
	require.Len(t, run("$name"), 3)
	for _, key := range []any{"$name", bson.M{"school": "$name"}, "$tags"} {
		rows := run(key, locale)
		require.Len(t, rows, 2)
		row := rows[0]
		require.EqualValues(t, 2, row["n"])
		require.Equal(t, bson.A{"École"}, row["names"])
		require.Equal(t, bson.A{"École", "ECOLE"}, row["all"])
		require.Equal(t, "Item2", row["min"])
		require.Equal(t, "Item10", row["max"])
		require.Equal(t, bson.A{"Item2", "Item10"}, row["low"])
		require.Equal(t, bson.A{"Item10", "Item2"}, row["high"])
		require.Equal(t, "ECOLE", row["first"])
		require.Equal(t, "École", row["last"])
		switch key {
		case "$name":
			require.Equal(t, "École", row["_id"])
		case "$tags":
			require.Equal(t, bson.A{"Blue", "RED"}, row["_id"])
		default:
			require.Equal(t, bson.M{"school": "École"}, row["_id"])
		}
	}
	if setup.IsMongoDB(t) {
		return
	}
	cur, err := c.Aggregate(ctx, mongo.Pipeline{
		{{"$sort", bson.D{{"_id", 1}}}},
		{{"$group", bson.D{{"_id", nil}, {"tags", bson.M{"$setUnion": "$tags"}}}}},
	}, locale)
	require.NoError(t, err)
	var rows []bson.M
	require.NoError(t, cur.All(ctx, &rows))
	require.Len(t, rows, 1)
	require.ElementsMatch(t, bson.A{"Blue", "RED", "Green"}, rows[0]["tags"])
	values := bson.A{"Item10", "Item2", "item2"}
	cur, err = c.Aggregate(ctx, mongo.Pipeline{
		{{"$limit", 1}},
		{{"$set", bson.M{"items": values}}},
		{{"$addFields", bson.M{"ordered": bson.M{"$sortArray": bson.M{"input": "$items", "sortBy": 1}}}}},
		{{"$project", bson.M{"items": 1, "ordered": 1,
			"first": bson.M{"$top": bson.M{"input": "$items", "sortBy": 1}},
			"high":  bson.M{"$maxN": bson.M{"input": "$items", "n": 1}},
			"low":   bson.M{"$minN": bson.M{"input": "$items", "n": 1}},
			"last":  bson.M{"$bottomN": bson.M{"input": "$items", "n": 1, "sortBy": 1}},
		}}},
	}, locale)
	require.NoError(t, err)
	rows = nil
	require.NoError(t, cur.All(ctx, &rows))
	require.Len(t, rows, 1)
	require.Equal(t, values, rows[0]["items"])
	require.Equal(t, bson.A{"Item2", "item2", "Item10"}, rows[0]["ordered"])
	require.Equal(t, "Item2", rows[0]["first"])
	require.Equal(t, bson.A{"Item10"}, rows[0]["high"])
	require.Equal(t, bson.A{"Item2"}, rows[0]["low"])
	require.Equal(t, bson.A{"Item10"}, rows[0]["last"])
	rows = run(bson.M{"$eq": bson.A{"$name", "ecole"}}, locale)
	require.Len(t, rows, 2)
	require.Equal(t, true, rows[0]["_id"])
	require.EqualValues(t, 2, rows[0]["n"])
	_, err = c.Aggregate(ctx, mongo.Pipeline{{{"$group", bson.M{"_id": bson.M{"$meta": "textScore"}}}}}, locale)
	var failure mongo.CommandError
	require.ErrorAs(t, err, &failure)
	require.EqualValues(t, 40218, failure.Code)
}

func TestWindowLocaleCollation(t *testing.T) {
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{
		bson.M{"_id": 1, "team": "École", "label": "Item10"},
		bson.M{"_id": 2, "team": "ECOLE", "label": "Item2"},
		bson.M{"_id": 3, "team": "ecole", "label": "item2"},
		bson.M{"_id": 4, "team": "Other", "label": "Item20"},
	})
	require.NoError(t, err)
	locale := options.Aggregate().SetCollation(&options.Collation{Locale: "en", Strength: 1, NumericOrdering: true})
	window := bson.M{"partitionBy": "$team", "sortBy": bson.D{{"label", 1}}, "output": bson.M{
		"pos": bson.M{"$rank": bson.M{}}, "dense": bson.M{"$denseRank": bson.M{}},
		"high": bson.M{"$max": "$label"}, "low": bson.M{"$min": "$label"},
	}}
	pipeline := mongo.Pipeline{{{"$setWindowFields", window}}, {{"$sort", bson.D{{"_id", 1}}}}}
	run := func(opts ...*options.AggregateOptions) []bson.M {
		t.Helper()
		cur, err := c.Aggregate(ctx, pipeline, opts...)
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cur.All(ctx, &rows))
		require.Len(t, rows, 4)
		return rows
	}
	rows := run(locale)
	for i, rank := range []int{3, 1, 1, 1} {
		require.EqualValues(t, rank, rows[i]["pos"])
		require.EqualValues(t, []int{2, 1, 1, 1}[i], rows[i]["dense"])
	}
	require.Equal(t, "École", rows[0]["team"])
	require.Contains(t, []string{"Item2", "item2"}, rows[0]["low"])
	require.Equal(t, "Item10", rows[1]["high"])
	require.Equal(t, "Item20", rows[3]["low"])
	for _, row := range run() {
		require.EqualValues(t, 1, row["pos"])
	}
	window["partitionBy"] = bson.M{"$eq": bson.A{"$team", "ecole"}}
	rows = run(locale)
	require.EqualValues(t, 3, rows[0]["pos"])
	require.EqualValues(t, 1, rows[3]["pos"])
	window["partitionBy"] = bson.M{"$concat": bson.A{"Team ", "$team"}}
	rows = run(locale)
	require.EqualValues(t, 3, rows[0]["pos"])
	window["partitionBy"] = bson.M{"$meta": "textScore"}
	_, err = c.Aggregate(ctx, pipeline, locale)
	var failure mongo.CommandError
	require.ErrorAs(t, err, &failure)
	require.EqualValues(t, 40218, failure.Code)
}

func TestExpressionLocaleCollation(t *testing.T) {
	ctx, c := setup.Setup(t)
	items := bson.A{"Item10", "Item2", "ITEM2"}
	_, err := c.InsertOne(ctx, bson.M{"_id": 1, "items": items, "name": "École", "nested": bson.A{bson.M{"name": "École"}}})
	require.NoError(t, err)
	locale := options.Aggregate().SetCollation(&options.Collation{Locale: "en", Strength: 1, NumericOrdering: true})
	project := bson.M{
		"items": 1, "nested": 1,
		"constantMember":   bson.M{"$in": bson.A{"$nested", bson.A{bson.A{bson.M{"name": "ecole"}}}}},
		"constantPosition": bson.M{"$indexOfArray": bson.A{bson.A{"ecole", "z", "ECOLE", "École"}, "$name", 1, 4}},
		"equal":            bson.M{"$eq": bson.A{"$nested", bson.A{bson.M{"name": "ecole"}}}},
		"different":        bson.M{"$ne": bson.A{"$name", "ecole"}},
		"member":           bson.M{"$in": bson.A{"item2", "$items"}},
		"index":            bson.M{"$indexOfArray": bson.A{"$items", "item2", 2, 3}},
		"excluded":         bson.M{"$indexOfArray": bson.A{"$items", "item2", 0, 1}},
		"low":              bson.M{"$min": "$items"}, "high": bson.M{"$max": "$items"},
	}
	for _, op := range []string{"cmp", "gt", "gte", "lt", "lte"} {
		project[op] = bson.M{"$" + op: bson.A{"Item2", "Item10"}}
	}
	run := func(opts ...*options.AggregateOptions) bson.M {
		t.Helper()
		cur, err := c.Aggregate(ctx, mongo.Pipeline{{{"$project", project}}}, opts...)
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cur.All(ctx, &rows))
		require.Len(t, rows, 1)
		return rows[0]
	}
	row := run(locale)
	want := bson.M{
		"items": items, "nested": bson.A{bson.M{"name": "École"}},
		"constantMember": true, "constantPosition": int32(2),
		"equal": true, "different": false, "member": true,
		"index": int32(2), "excluded": int32(-1),
		"low": "Item2", "high": "Item10",
		"cmp": int32(-1), "gt": false, "gte": false, "lt": true, "lte": true,
	}
	for k, v := range want {
		require.Equal(t, v, row[k], k)
	}
	binary := run()
	require.Equal(t, false, binary["constantMember"])
	require.EqualValues(t, 3, binary["constantPosition"])
	require.Equal(t, false, binary["equal"])
	require.Equal(t, false, binary["member"])
	require.EqualValues(t, -1, binary["index"])
	require.EqualValues(t, 1, binary["cmp"])
}

func TestSetLocaleCollation(t *testing.T) {
	ctx, c := setup.Setup(t)
	items := bson.A{"Item10", "Item2", "ITEM2"}
	_, err := c.InsertOne(ctx, bson.M{"_id": 1, "items": items, "name": "École", "nested": bson.A{bson.M{"label": "Café"}}})
	require.NoError(t, err)
	locale := options.Aggregate().SetCollation(&options.Collation{Locale: "en", Strength: 1, NumericOrdering: true})
	same := bson.M{"$eq": bson.A{"$name", "ecole"}}
	constant := bson.M{"$eq": bson.A{"A", "a"}}
	other := bson.A{"item2", "Item3"}
	equal := bson.M{"$setEquals": bson.A{"$items", bson.A{"item2", "ITEM10", "Item2"}}}
	subset := bson.M{"$setIsSubset": bson.A{"$items", bson.A{"item10", "item2"}}}
	matches := bson.M{"$eq": bson.A{"$$this", "item2"}}
	labels := bson.A{bson.M{"label": "CAFE"}, bson.M{"label": "cafe"}}
	project := bson.M{
		"nestedEqual":  bson.M{"$setEquals": bson.A{labels, "$nested"}},
		"nestedSubset": bson.M{"$setIsSubset": bson.A{"$nested", labels}},
		"mapped":       bson.M{"$map": bson.M{"input": "$items", "in": matches}},
		"filtered":     bson.M{"$filter": bson.M{"input": "$items", "cond": matches}},
		"reduced":      bson.M{"$reduce": bson.M{"input": "$items", "initialValue": false, "in": bson.M{"$or": bson.A{"$$value", matches}}}},
		"bound":        bson.M{"$let": bson.M{"vars": bson.M{"school": "$name"}, "in": bson.M{"$eq": bson.A{"$$school", "ecole"}}}},
		"items":        1,
		"union":        bson.M{"$setUnion": bson.A{"$items", other}},
		"intersection": bson.M{"$setIntersection": bson.A{"$items", other}},
		"difference":   bson.M{"$setDifference": bson.A{"$items", other}},
		"nested":       bson.M{"$setUnion": bson.A{"$nested", bson.A{bson.M{"label": "CAFE"}}}},
		"equal":        equal, "subset": subset,
		"branch":   bson.M{"$cond": bson.A{bson.M{"$and": bson.A{same, subset}}, "$name", "different"}},
		"fallback": bson.M{"$ifNull": bson.A{"$missing", same}},
		"choice":   bson.M{"$switch": bson.M{"branches": bson.A{bson.M{"case": bson.M{"$or": bson.A{false, equal}}, "then": "$name"}}, "default": "different"}},
		"folded":   bson.M{"$cond": bson.A{constant, "same", "different"}},
		"negated":  bson.M{"$not": bson.A{same}},
		"all":      bson.M{"$allElementsTrue": bson.A{bson.A{same, constant}}},
		"any":      bson.M{"$anyElementTrue": bson.A{bson.A{false, same}}},
	}
	run := func(opts ...*options.AggregateOptions) bson.M {
		t.Helper()
		cur, err := c.Aggregate(ctx, mongo.Pipeline{{{"$project", project}}}, opts...)
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cur.All(ctx, &rows))
		require.Len(t, rows, 1)
		return rows[0]
	}
	row := run(locale)
	want := bson.M{
		"nestedEqual": true, "nestedSubset": true,
		"mapped": bson.A{false, true, true}, "filtered": bson.A{"Item2", "ITEM2"},
		"reduced": true, "bound": true,
		"items": items, "union": bson.A{"Item2", "Item3", "Item10"},
		"intersection": bson.A{"Item2"}, "difference": bson.A{"Item10"},
		"nested": bson.A{bson.M{"label": "Café"}}, "equal": true, "subset": true,
		"branch": "École", "fallback": true, "choice": "École", "folded": "same",
		"negated": false, "all": true, "any": true,
	}
	for k, v := range want {
		require.Equal(t, v, row[k], k)
	}
	binary := run()
	require.Equal(t, false, binary["nestedEqual"])
	require.Equal(t, false, binary["nestedSubset"])
	require.Equal(t, false, binary["equal"])
	require.Equal(t, false, binary["subset"])
	require.Equal(t, "different", binary["folded"])
	require.Len(t, binary["union"], 5)
}

func TestLookupLocaleCollation(t *testing.T) {
	ctx, c := setup.Setup(t)
	foreign := c.Database().Collection(c.Name() + "_foreign")
	t.Cleanup(func() { _ = foreign.Drop(ctx) })
	_, err := c.InsertMany(ctx, []any{
		bson.M{"_id": 1, "key": "École"},
		bson.M{"_id": 2, "key": bson.A{"ecole", "BETA", "Beta"}},
		bson.M{"_id": 3, "key": "other"},
	})
	require.NoError(t, err)
	_, err = foreign.InsertMany(ctx, []any{
		bson.M{"_id": 1, "name": "ECOLE", "label": "Item10"},
		bson.M{"_id": 2, "name": "ecole", "label": "Item2"},
		bson.M{"_id": 3, "name": bson.A{"beta", "Béta"}, "label": "Item3"},
	})
	require.NoError(t, err)
	locale := options.Aggregate().SetCollation(&options.Collation{Locale: "en", Strength: 1, NumericOrdering: true})
	join := bson.M{"from": foreign.Name(), "as": "joined", "localField": "key", "foreignField": "name"}
	run := func(id int, opts ...*options.AggregateOptions) bson.A {
		t.Helper()
		cur, err := c.Aggregate(ctx, mongo.Pipeline{{{"$match", bson.M{"_id": id}}}, {{"$lookup", join}}}, opts...)
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cur.All(ctx, &rows))
		require.Len(t, rows, 1)
		return rows[0]["joined"].(bson.A)
	}
	require.Empty(t, run(1))
	require.Len(t, run(1, locale), 2)
	require.Len(t, run(2, locale), 3)
	require.Empty(t, run(3, locale))
	join["pipeline"] = bson.A{bson.M{"$match": bson.M{"name": "Ecole"}}, bson.M{"$sort": bson.M{"label": 1}}}
	rows := run(2, locale)
	require.Len(t, rows, 2)
	require.Equal(t, "ecole", rows[0].(bson.M)["name"])
	require.Equal(t, "ECOLE", rows[1].(bson.M)["name"])
	delete(join, "localField")
	delete(join, "foreignField")
	join["let"] = bson.M{"wanted": "$key"}
	join["pipeline"] = bson.A{bson.M{"$match": bson.M{"$expr": bson.M{"$eq": bson.A{"$name", "$$wanted"}}}}}
	require.Len(t, run(1, locale), 2)
	require.Empty(t, run(1))
	cur, err := c.Aggregate(ctx, mongo.Pipeline{
		{{"$match", bson.M{"$expr": bson.M{"$eq": bson.A{"$key", "ecole"}}}}},
		{{"$unionWith", bson.M{"coll": foreign.Name(), "pipeline": bson.A{bson.M{"$match": bson.M{"name": "École"}}}}}},
		{{"$count", "n"}},
	}, locale)
	require.NoError(t, err)
	var counts []bson.M
	require.NoError(t, cur.All(ctx, &counts))
	require.Len(t, counts, 1)
	require.EqualValues(t, 3, counts[0]["n"])

	join["pipeline"] = bson.A{bson.M{"$match": bson.M{"name": bson.M{"$eq": "ecole", "$type": "string"}}}}
	require.Len(t, run(1, locale), 2)
	join["pipeline"] = bson.A{bson.M{"$match": bson.M{"name": bson.M{"$unsupported": "string"}}}}
	_, err = c.Aggregate(ctx, mongo.Pipeline{{{"$lookup", join}}}, locale)
	var failure mongo.CommandError
	require.ErrorAs(t, err, &failure)
	require.EqualValues(t, 238, failure.Code)
}

func TestGraphLocaleCollation(t *testing.T) {
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{
		bson.M{"_id": 1, "name": "École", "next": bson.A{"CAFE", "skip"}, "status": "Open"},
		bson.M{"_id": 2, "name": "Café", "next": "ECOLE", "status": "OPEN"},
		bson.M{"_id": 3, "name": "skip", "status": "closed"},
	})
	require.NoError(t, err)
	graph := bson.M{"from": c.Name(), "as": "nodes", "connectFromField": "next", "connectToField": "name", "depthField": "depth",
		"startWith":               bson.M{"$cond": bson.A{bson.M{"$eq": bson.A{"$name", "ecole"}}, "ecole", "missing"}},
		"restrictSearchWithMatch": bson.M{"status": "open"}}
	pipeline := mongo.Pipeline{{{"$match", bson.M{"_id": 1}}}, {{"$graphLookup", graph}}}
	run := func(opts ...*options.AggregateOptions) bson.A {
		t.Helper()
		cur, err := c.Aggregate(ctx, pipeline, opts...)
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cur.All(ctx, &rows))
		require.Len(t, rows, 1)
		return rows[0]["nodes"].(bson.A)
	}
	require.Empty(t, run())
	locale := options.Aggregate().SetCollation(&options.Collation{Locale: "en", Strength: 1})
	nodes := run(locale)
	require.Len(t, nodes, 2)
	depths := map[string]int64{}
	for _, node := range nodes {
		doc := node.(bson.M)
		depths[doc["name"].(string)] = doc["depth"].(int64)
	}
	require.Equal(t, map[string]int64{"École": 0, "Café": 1}, depths)
	graph["maxDepth"] = 0
	require.Len(t, run(locale), 1)
	graph["restrictSearchWithMatch"] = bson.M{"status": bson.M{"$regex": "^Open$"}}
	require.Len(t, run(locale), 1)
	graph["restrictSearchWithMatch"] = bson.M{"status": bson.M{"$type": "string", "$eq": "open"}}
	require.Len(t, run(locale), 1)
	graph["restrictSearchWithMatch"] = bson.M{"status": bson.M{"$unsupported": "string"}}
	_, err = c.Aggregate(ctx, pipeline, locale)
	var failure mongo.CommandError
	require.ErrorAs(t, err, &failure)
	require.EqualValues(t, 238, failure.Code)
}

func TestMixedLocaleCollation(t *testing.T) {
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{
		bson.M{"_id": 1, "name": "École", "status": "OPEN", "label": "Item2"},
		bson.M{"_id": 2, "name": "ECOLE", "status": "Open", "label": "Item3"},
		bson.M{"_id": 3, "name": "Ecole", "status": "closed", "label": "Item4"},
		bson.M{"_id": 4, "name": "other", "status": "open", "label": "Item1"},
		bson.M{"_id": 5, "name": "ecole", "status": "open", "label": "Item20"},
	})
	require.NoError(t, err)
	locale := &options.Collation{Locale: "en", Strength: 1, NumericOrdering: true}
	filter := bson.M{
		"status": "open",
		"$expr":  bson.M{"$eq": bson.A{"$name", "ecole"}},
		"$and": bson.A{
			bson.M{"$or": bson.A{bson.M{"$expr": bson.M{"$lt": bson.A{"$label", "Item10"}}}, bson.M{"status": "special"}}},
			bson.M{"$nor": bson.A{bson.M{"$expr": bson.M{"$eq": bson.A{"$name", "other"}}}}},
		},
	}
	cur, err := c.Find(ctx, filter, options.Find().SetCollation(locale).SetBatchSize(1))
	require.NoError(t, err)
	var rows []bson.M
	require.NoError(t, cur.All(ctx, &rows))
	require.Len(t, rows, 2)
	require.ElementsMatch(t, []string{"École", "ECOLE"}, []string{rows[0]["name"].(string), rows[1]["name"].(string)})
	require.ErrorIs(t, c.FindOne(ctx, filter).Err(), mongo.ErrNoDocuments)
	n, err := c.CountDocuments(ctx, filter, options.Count().SetCollation(locale))
	require.NoError(t, err)
	require.EqualValues(t, 2, n)
	values, err := c.Distinct(ctx, "label", filter, options.Distinct().SetCollation(locale))
	require.NoError(t, err)
	require.ElementsMatch(t, []any{"Item2", "Item3"}, values)
	spec := bson.M{"locale": "en", "strength": 1, "numericOrdering": true}
	var result bson.M
	require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"count", c.Name()}, {"query", filter}, {"collation", spec}}).Decode(&result))
	require.EqualValues(t, 2, result["n"])
	cmd := bson.D{{"find", c.Name()}, {"filter", filter}, {"collation", spec}}
	require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"explain", cmd}, {"verbosity", "executionStats"}}).Decode(&result))
	require.EqualValues(t, 2, result["executionStats"].(bson.M)["nReturned"])
	// Command variables are evaluated before scanning, under the same locale.
	let := bson.M{"wanted": bson.M{"$cond": bson.A{bson.M{"$eq": bson.A{"É", "e"}}, "ecole", "missing"}}}
	bound := bson.M{"status": "open", "$expr": bson.M{"$eq": bson.A{"$name", "$$wanted"}}}
	cur, err = c.Find(ctx, bound, options.Find().SetCollation(locale).SetLet(let))
	require.NoError(t, err)
	rows = nil
	require.NoError(t, cur.All(ctx, &rows))
	require.Len(t, rows, 3)
	bad := bson.M{"status": "open", "$or": bson.A{bson.M{"$expr": bson.M{"$meta": "textScore"}}}}
	_, err = c.Find(ctx, bad, options.Find().SetCollation(locale))
	var failure mongo.CommandError
	require.ErrorAs(t, err, &failure)
	require.EqualValues(t, 40218, failure.Code)
}

func TestProjectionLocaleCollation(t *testing.T) {
	ctx, c := setup.Setup(t)
	items := bson.A{"Item10", "Item2", "ITEM2"}
	_, err := c.InsertMany(ctx, []any{
		bson.M{"_id": 1, "name": "École", "items": items, "tags": bson.A{bson.M{"name": "red"}, bson.M{"name": "Blúe"}}},
		bson.M{"_id": 2, "name": "ECOLE", "items": items},
	})
	require.NoError(t, err)
	locale := &options.Collation{Locale: "en", Strength: 1, NumericOrdering: true}
	projection := bson.M{
		"_id":      bson.M{"$eq": bson.A{"$name", "ecole"}},
		"original": "$name",
		"low":      bson.M{"$min": "$items"},
		"chosen":   bson.M{"$cond": bson.A{bson.M{"$eq": bson.A{"A", "a"}}, "$name", "missing"}},
		"info":     bson.M{"matches": bson.M{"$in": bson.A{"item2", "$items"}}},
		"items":    bson.M{"$slice": 1},
		"tags":     bson.M{"$elemMatch": bson.M{"name": "blue"}},
	}
	cur, err := c.Find(ctx, bson.M{}, options.Find().SetSort(bson.D{{"_id", 1}}).SetBatchSize(1).SetProjection(projection).SetCollation(locale))
	require.NoError(t, err)
	var rows []bson.M
	require.NoError(t, cur.All(ctx, &rows))
	require.Len(t, rows, 2)
	for i, name := range []string{"École", "ECOLE"} {
		require.Equal(t, true, rows[i]["_id"])
		require.Equal(t, name, rows[i]["original"])
		require.Equal(t, name, rows[i]["chosen"])
		require.Equal(t, "Item2", rows[i]["low"])
		require.Equal(t, bson.M{"matches": true}, rows[i]["info"])
		require.Equal(t, bson.A{"Item10"}, rows[i]["items"])
	}
	require.Equal(t, bson.A{bson.M{"name": "Blúe"}}, rows[0]["tags"])
	require.NotContains(t, rows[1], "tags")
	var result bson.M
	err = c.FindOne(ctx, bson.M{"items": "item2"}, options.FindOne().SetProjection(bson.D{{"_id", 0}, {"items.$", 1}, {"lowest", bson.M{"$min": "$items"}}}).SetCollation(locale)).Decode(&result)
	require.NoError(t, err)
	require.Equal(t, bson.M{"items": bson.A{"Item2"}, "lowest": "Item2"}, result)
	result = nil
	require.NoError(t, c.FindOne(ctx, bson.M{"_id": 1}, options.FindOne().SetProjection(projection)).Decode(&result))
	require.Equal(t, false, result["_id"])
	require.Equal(t, "missing", result["chosen"])
	require.NotContains(t, result, "tags")
	typed := bson.M{"tags": bson.M{"$elemMatch": bson.M{"name": bson.M{"$type": "string", "$eq": "blue"}}}}
	result = nil
	require.NoError(t, c.FindOne(ctx, bson.M{"name": "ecole", "tags.name": "blue"}, options.FindOne().SetProjection(typed).SetCollation(locale)).Decode(&result))
	require.Equal(t, bson.A{bson.M{"name": "Blúe"}}, result["tags"])
	bad := bson.M{"tags": bson.M{"$elemMatch": bson.M{"name": bson.M{"$unsupported": "string"}}}}
	_, err = c.Find(ctx, bson.M{}, options.Find().SetProjection(bad).SetCollation(locale))
	var failure mongo.CommandError
	require.ErrorAs(t, err, &failure)
	require.EqualValues(t, 238, failure.Code)
}

func TestTailableLocaleCollation(t *testing.T) {
	ctx, base := setup.Setup(t)
	db := base.Database()
	for _, await := range []bool{false, true} {
		t.Run(fmt.Sprintf("awaitData=%t", await), func(t *testing.T) {
			name := fmt.Sprintf("tail_%t", await)
			require.NoError(t, db.CreateCollection(ctx, name, options.CreateCollection().SetCapped(true).SetSizeInBytes(1<<20)))
			c := db.Collection(name)
			t.Cleanup(func() { _ = c.Drop(ctx) })
			insert := func(id int, school, label string) {
				t.Helper()
				_, err := c.InsertOne(ctx, bson.M{"_id": id, "school": school, "label": label})
				require.NoError(t, err)
			}
			insert(1, "other", "Item1")
			cmd := bson.D{
				{"find", name}, {"tailable", true}, {"awaitData", await}, {"batchSize", 1},
				{"sort", bson.D{{"$natural", 1}}},
				{"filter", bson.M{"school": "ecole", "label": bson.M{"$lt": "Item10"}}},
				{"projection", bson.M{"school": 1, "second": bson.M{"$eq": bson.A{"$label", "item2"}}}},
				{"collation", bson.M{"locale": "en", "strength": 1, "numericOrdering": true}},
			}
			var cursorID int64
			read := func(command bson.D, batch string) bson.A {
				t.Helper()
				var res struct{ Cursor bson.M }
				require.NoError(t, db.RunCommand(ctx, command).Decode(&res))
				id := res.Cursor["id"].(int64)
				require.NotZero(t, id)
				if cursorID != 0 {
					require.Equal(t, cursorID, id)
				}
				cursorID = id
				return res.Cursor[batch].(bson.A)
			}
			require.Empty(t, read(cmd, "firstBatch"))
			t.Cleanup(func() { _ = db.RunCommand(ctx, bson.D{{"killCursors", name}, {"cursors", bson.A{cursorID}}}).Err() })
			more := func() bson.A {
				t.Helper()
				get := bson.D{{"getMore", cursorID}, {"collection", name}, {"batchSize", 1}}
				if await {
					get = append(get, bson.E{Key: "maxTimeMS", Value: 250})
				}
				return read(get, "nextBatch")
			}
			insert(2, "École", "Item2")
			insert(3, "ecole", "Item20")
			insert(4, "ECOLE", "Item3")
			require.Equal(t, bson.A{bson.M{"_id": int32(2), "school": "École", "second": true}}, more())
			require.Equal(t, bson.A{bson.M{"_id": int32(4), "school": "ECOLE", "second": false}}, more())
			require.Empty(t, more())
			insert(5, "Ecole", "ITEM2")
			require.Equal(t, bson.A{bson.M{"_id": int32(5), "school": "Ecole", "second": true}}, more())
			cmd[4].Value = bson.D{{"school", 1}}
			var failure mongo.CommandError
			require.ErrorAs(t, db.RunCommand(ctx, cmd).Err(), &failure)
			require.EqualValues(t, 2, failure.Code)
		})
	}
}

func TestRegexLocaleCollation(t *testing.T) {
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{
		bson.M{"_id": 1, "name": "École", "tags": bson.A{"Blue", "BLUE", "Réd"}, "nested": bson.A{bson.A{"Blúe"}}},
		bson.M{"_id": 2, "name": "ECOLE", "tags": bson.A{"blue"}},
		bson.M{"_id": 3, "name": "Écho", "tags": bson.A{"gray"}},
	})
	require.NoError(t, err)
	locale := &options.Collation{Locale: "en", Strength: 1}
	prefix := primitive.Regex{Pattern: "^É"}
	mixed := bson.M{"name": bson.M{"$eq": "ecole", "$regex": "^É"}}
	check := func(filter bson.M, ids ...int32) {
		t.Helper()
		cur, err := c.Find(ctx, filter, options.Find().SetCollation(locale))
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cur.All(ctx, &rows))
		var got []int32
		for _, row := range rows {
			got = append(got, row["_id"].(int32))
		}
		require.ElementsMatch(t, ids, got, "%v", filter)
	}
	check(mixed, 1)
	check(bson.M{"name": prefix}, 1, 3)
	check(bson.M{"name": bson.M{"$regex": "^e", "$options": "i"}}, 2)
	check(bson.M{"name": bson.M{"$not": prefix}}, 2)
	check(bson.M{"name": bson.M{"$in": bson.A{prefix, "ecole"}}}, 1, 2, 3)
	check(bson.M{"name": bson.M{"$nin": bson.A{prefix, "ecole"}}})
	check(bson.M{"tags": bson.M{"$all": bson.A{"red", primitive.Regex{Pattern: "^BLUE$"}}}}, 1)
	check(bson.M{"nested.0": bson.A{"blue"}}, 1)
	check(bson.M{"tags": bson.M{"$elemMatch": bson.M{"$eq": "blue", "$regex": "^B"}}}, 1)
	n, err := c.CountDocuments(ctx, mixed, options.Count().SetCollation(locale))
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	values, err := c.Distinct(ctx, "name", mixed, options.Distinct().SetCollation(locale))
	require.NoError(t, err)
	require.Equal(t, []any{"École"}, values)
	var row bson.M
	pattern := bson.M{"input": "$name", "regex": "^É"}
	projection := bson.M{
		"tags":    bson.M{"$elemMatch": bson.M{"$eq": "blue", "$regex": "^BLUE$"}},
		"matched": bson.M{"$regexMatch": pattern},
		"first":   bson.M{"$regexFind": pattern},
		"all":     bson.M{"$regexFindAll": pattern},
	}
	require.NoError(t, c.FindOne(ctx, mixed, options.FindOne().SetProjection(projection).SetCollation(locale)).Decode(&row))
	require.Equal(t, bson.A{"BLUE"}, row["tags"])
	require.Equal(t, true, row["matched"])
	require.Equal(t, "É", row["first"].(bson.M)["match"])
	require.Equal(t, bson.A{row["first"]}, row["all"])
	_, err = c.Find(ctx, bson.M{"name": bson.M{"$regex": "("}}, options.Find().SetCollation(locale))
	require.Error(t, err)
}

func TestStringLocaleCollation(t *testing.T) {
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{
		bson.M{"_id": 1, "name": " École ", "label": "Item2", "year": 2024},
		bson.M{"_id": 2, "name": "ECOLE", "label": "Item10", "year": 2024},
	})
	require.NoError(t, err)
	locale := &options.Collation{Locale: "en", Strength: 1, NumericOrdering: true}
	trimmed := bson.M{"$trim": bson.M{"input": "$name"}}
	key := bson.M{"$concat": bson.A{trimmed, "-", bson.M{"$toString": "$year"}}}
	same := bson.M{"$eq": bson.A{key, "ecole-2024"}}
	projection := bson.M{
		"same": same, "key": key,
		"upper":      bson.M{"$toUpper": "$label"},
		"lower":      bson.M{"$toLower": "$label"},
		"ascii":      bson.M{"$strcasecmp": bson.A{"$label", "ITEM2"}},
		"bytes":      bson.M{"$strLenBytes": trimmed},
		"points":     bson.M{"$strLenCP": trimmed},
		"prefix":     bson.M{"$substrCP": bson.A{trimmed, 0, 1}},
		"raw":        bson.M{"$substrBytes": bson.A{trimmed, 0, 2}},
		"exact":      bson.M{"$replaceAll": bson.M{"input": trimmed, "find": "e", "replacement": "!"}},
		"split":      bson.M{"$split": bson.A{trimmed, "e"}},
		"offset":     bson.M{"$indexOfCP": bson.A{trimmed, "e"}},
		"byteOffset": bson.M{"$indexOfBytes": bson.A{trimmed, "e"}},
		"rank":       bson.M{"$add": bson.A{1, bson.M{"$cond": bson.A{same, 2, 0}}}},
	}
	var row bson.M
	err = c.FindOne(ctx, bson.M{"_id": 1, "$expr": same}, options.FindOne().SetProjection(projection).SetCollation(locale)).Decode(&row)
	require.NoError(t, err)
	want := bson.M{"_id": int32(1), "same": true, "key": "École-2024", "upper": "ITEM2", "lower": "item2", "ascii": int32(0),
		"bytes": int32(6), "points": int32(5), "prefix": "É", "raw": "É", "exact": "Écol!", "split": bson.A{"Écol", ""},
		"offset": int32(4), "byteOffset": int32(5), "rank": int32(3)}
	require.Equal(t, want, row)
	pipeline := mongo.Pipeline{
		{{"$sort", bson.D{{"_id", 1}}}},
		{{"$group", bson.M{"_id": key, "labels": bson.M{"$push": "$label"}}}},
		{{"$project", bson.M{"first": bson.M{"$arrayElemAt": bson.A{bson.M{"$sortArray": bson.M{"input": "$labels", "sortBy": 1}}, 0}}, "size": bson.M{"$size": "$labels"}}}},
	}
	run := func(opts ...*options.AggregateOptions) []bson.M {
		t.Helper()
		cur, err := c.Aggregate(ctx, pipeline, opts...)
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cur.All(ctx, &rows))
		return rows
	}
	require.Len(t, run(), 2)
	require.Equal(t, []bson.M{{"_id": "École-2024", "first": "Item2", "size": int32(2)}}, run(options.Aggregate().SetCollation(locale)))
	// Validate command variables even when the pipeline never reads them.
	bindings := bson.M{"hidden": bson.M{"$cond": bson.A{true, "ok", bson.M{"$function": bson.M{"body": "function(){return 1}", "args": bson.A{}, "lang": "js"}}}}}
	cur, err := c.Aggregate(ctx, pipeline, options.Aggregate().SetCollation(locale).SetLet(bindings))
	require.NoError(t, err)
	require.NoError(t, cur.Close(ctx))
	bindings["hidden"] = bson.M{"$cond": bson.A{true, "ok", bson.M{"$meta": "unknown"}}}
	_, err = c.Aggregate(ctx, pipeline, options.Aggregate().SetCollation(locale).SetLet(bindings))
	var failure mongo.CommandError
	require.ErrorAs(t, err, &failure)
	require.EqualValues(t, 238, failure.Code)

}

func TestBucketLocaleCollation(t *testing.T) {
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{
		bson.M{"_id": 1, "label": "Item2", "name": "École"},
		bson.M{"_id": 2, "label": "ITEM2", "name": "ecole"},
		bson.M{"_id": 3, "label": "item10", "name": "Beta"},
		bson.M{"_id": 4, "label": "Item20", "name": "Other"},
	})
	require.NoError(t, err)
	locale := options.Aggregate().SetCollation(&options.Collation{Locale: "en", Strength: 1, NumericOrdering: true})
	fixed := bson.M{"groupBy": "$label", "boundaries": bson.A{"item2", "Item10", "Item20"}, "default": "Other",
		"output": bson.M{"names": bson.M{"$addToSet": "$name"}, "n": bson.M{"$sum": 1}}}
	auto := bson.M{"groupBy": "$label", "buckets": 4}
	facet := bson.M{
		"fixed":  bson.A{bson.M{"$bucket": fixed}},
		"auto":   bson.A{bson.M{"$bucketAuto": auto}},
		"counts": bson.A{bson.M{"$sortByCount": "$name"}},
	}
	cur, err := c.Aggregate(ctx, mongo.Pipeline{{{"$sort", bson.D{{"_id", 1}}}}, {{"$facet", facet}}}, locale)
	require.NoError(t, err)
	var rows []bson.M
	require.NoError(t, cur.All(ctx, &rows))
	require.Len(t, rows, 1)
	bins := rows[0]["fixed"].(bson.A)
	require.Len(t, bins, 3)
	for i, label := range []string{"item2", "Item10", "Other"} {
		bin := bins[i].(bson.M)
		require.Equal(t, label, bin["_id"])
		require.EqualValues(t, []int{2, 1, 1}[i], bin["n"])
		require.Equal(t, bson.A{[]string{"École", "Beta", "Other"}[i]}, bin["names"])
	}
	bins = rows[0]["auto"].(bson.A)
	require.Len(t, bins, 3)
	require.Equal(t, bson.M{"min": "Item2", "max": "item10"}, bins[0].(bson.M)["_id"])
	require.EqualValues(t, 2, bins[0].(bson.M)["count"])
	require.Equal(t, bson.M{"min": "Item20", "max": "Item20"}, bins[2].(bson.M)["_id"])
	counts := rows[0]["counts"].(bson.A)
	require.Len(t, counts, 3)
	require.Equal(t, "École", counts[0].(bson.M)["_id"])
	require.EqualValues(t, 2, counts[0].(bson.M)["count"])
	invalid := func(stage bson.M, code int, opts ...*options.AggregateOptions) {
		t.Helper()
		_, err := c.Aggregate(ctx, mongo.Pipeline{{{"$facet", bson.M{"branch": bson.A{stage}}}}}, opts...)
		var failure mongo.CommandError
		require.ErrorAs(t, err, &failure)
		require.EqualValues(t, code, failure.Code)
	}
	invalid(bson.M{"$bucket": fixed}, 40194)
	fixed["default"] = "ITEM3"
	invalid(bson.M{"$bucket": fixed}, 40199, locale)
	fixed["boundaries"] = bson.A{"Ecole", "ÉCOLE"}
	invalid(bson.M{"$bucket": fixed}, 40194, locale)
	invalid(bson.M{"$bucketAuto": bson.M{"groupBy": "$label", "buckets": 2, "output": bson.M{"n": bson.M{"$sum": bson.M{"$meta": "textScore"}}}}}, 40218, locale)
}

func TestSeriesLocaleCollation(t *testing.T) {
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{
		bson.M{"_id": 1, "site": "École", "tick": 1, "reading": 10, "label": "Item2", "state": "Ready"},
		bson.M{"_id": 2, "site": "ECOLE", "tick": 3, "reading": 30, "label": "Item10"},
		bson.M{"_id": 3, "site": "Other", "tick": 2, "label": "Item3"},
	})
	require.NoError(t, err)
	locale := options.Aggregate().SetCollation(&options.Collation{Locale: "en", Strength: 1, NumericOrdering: true})
	run := func(p mongo.Pipeline, opts ...*options.AggregateOptions) []bson.M {
		t.Helper()
		cur, err := c.Aggregate(ctx, p, opts...)
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cur.All(ctx, &rows))
		return rows
	}
	fields := bson.A{"site"}
	same := bson.M{"$eq": bson.A{"$site", "ecole"}}
	series := mongo.Pipeline{
		{{"$densify", bson.M{"field": "tick", "partitionByFields": fields, "range": bson.M{"step": 1, "bounds": "partition"}}}},
		{{"$fill", bson.M{"partitionByFields": fields, "sortBy": bson.M{"tick": 1}, "output": bson.M{
			"reading": bson.M{"method": "linear"}, "state": bson.M{"method": "locf"}, "selected": bson.M{"value": same},
		}}}},
		{{"$sort", bson.D{{"site", 1}, {"tick", 1}}}},
	}
	require.Len(t, run(series), 3)
	rows := run(series, locale)
	require.Len(t, rows, 4)
	require.Equal(t, "École", rows[1]["site"])
	require.EqualValues(t, 2, rows[1]["tick"])
	require.EqualValues(t, 20, rows[1]["reading"])
	require.Equal(t, true, rows[1]["selected"])
	require.Equal(t, "ECOLE", rows[2]["site"])
	require.Equal(t, "Ready", rows[2]["state"])
	require.Nil(t, rows[3]["state"])
	require.Equal(t, false, rows[3]["selected"])
	fill := bson.M{"partitionBy": same, "sortBy": bson.M{"label": 1}, "output": bson.M{"state": bson.M{"method": "locf"}}}
	rows = run(mongo.Pipeline{
		{{"$fill", fill}},
		{{"$match", bson.M{"_id": 2}}},
		{{"$replaceRoot", bson.M{"newRoot": bson.M{"values": bson.A{"ready", "stop"}, "state": "$state"}}}},
		{{"$unwind", "$values"}},
		{{"$replaceWith", bson.M{"ok": bson.M{"$eq": bson.A{"$values", "$state"}}, "drop": "$values"}}},
		{{"$unset", "drop"}},
	}, locale)
	require.Equal(t, []bson.M{{"ok": true}, {"ok": false}}, rows)
	fill["partitionBy"] = bson.M{"$meta": "textScore"}
	_, err = c.Aggregate(ctx, mongo.Pipeline{{{"$fill", fill}}}, locale)
	var failure mongo.CommandError
	require.ErrorAs(t, err, &failure)
	require.EqualValues(t, 40218, failure.Code)
}

func TestDeleteLocaleCollation(t *testing.T) {
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{
		bson.M{"_id": "A", "name": "École", "label": "Item2"},
		bson.M{"_id": "a", "name": "ECOLE", "label": "Item20"},
		bson.M{"_id": "B", "name": "ecole", "label": "Item3"},
		bson.M{"_id": "C", "name": "other", "label": "Item1"},
	})
	require.NoError(t, err)
	locale := bson.M{"locale": "en", "strength": 1, "numericOrdering": true}
	query := bson.M{"name": "ecole", "$expr": bson.M{"$lt": bson.A{"$label", "$$bound"}}}
	op := bson.M{"q": query, "limit": 0, "collation": locale}
	cmd := bson.D{{"delete", c.Name()}, {"deletes", bson.A{op}}, {"let", bson.M{"bound": "item10"}}}
	explain := func(want int) {
		t.Helper()
		var reply bson.M
		err := c.Database().RunCommand(ctx, bson.D{{"explain", cmd}, {"verbosity", "executionStats"}}).Decode(&reply)
		require.NoError(t, err)
		require.EqualValues(t, want, reply["executionStats"].(bson.M)["executionStages"].(bson.M)["nWouldDelete"])
	}
	explain(2)
	op["limit"] = 1
	explain(1)
	n, err := c.CountDocuments(ctx, bson.M{})
	require.NoError(t, err)
	require.EqualValues(t, 4, n)
	op["limit"] = 0
	var result bson.M
	require.NoError(t, c.Database().RunCommand(ctx, cmd).Decode(&result))
	require.EqualValues(t, 2, result["n"])
	require.NoError(t, c.FindOne(ctx, bson.M{"_id": "a"}).Err())
	require.ErrorIs(t, c.FindOne(ctx, bson.M{"_id": "A"}).Err(), mongo.ErrNoDocuments)
	batch := bson.A{
		bson.M{"q": bson.M{"name": "OTHER"}, "limit": 1, "collation": locale},
		bson.M{"q": bson.M{"name": "ecole"}, "limit": 0},
		bson.M{"q": bson.M{}, "limit": 0, "collation": locale, "hint": "missing_index"},
		bson.M{"q": bson.M{}, "limit": 0, "collation": bson.M{"locale": "en", "strength": 7}},
	}
	err = c.Database().RunCommand(ctx, bson.D{{"delete", c.Name()}, {"deletes", batch}, {"ordered", false}}).Err()
	var failure mongo.WriteException
	require.ErrorAs(t, err, &failure)
	require.Len(t, failure.WriteErrors, 2)
	for i, code := range []int{2, 2} {
		require.EqualValues(t, i+2, failure.WriteErrors[i].Index)
		require.EqualValues(t, code, failure.WriteErrors[i].Code)
	}
	n, err = c.CountDocuments(ctx, bson.M{})
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	require.NoError(t, c.FindOne(ctx, bson.M{"_id": "a"}).Err())
	deleted, err := c.DeleteOne(ctx, bson.M{"_id": "A"}, options.Delete().SetCollation(&options.Collation{Locale: "en", Strength: 1}))
	require.NoError(t, err)
	require.EqualValues(t, 1, deleted.DeletedCount)
}

func TestUpdateLocaleCollation(t *testing.T) {
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{bson.M{"_id": "A", "name": "École", "rank": "x2"}, bson.M{"_id": "a", "name": "ECOLE", "rank": "x10"}})
	require.NoError(t, err)
	locale := bson.M{"locale": "en", "strength": 1, "numericOrdering": true}
	q := bson.M{"name": "ecole"}
	pipeline := bson.A{bson.M{"$set": bson.M{"same": bson.M{"$eq": bson.A{"$name", "ecole"}}}}}
	op := bson.M{"q": q, "u": pipeline, "multi": true, "collation": locale}
	cmd := bson.D{{"update", c.Name()}, {"updates", bson.A{op}}}
	explain := func(command bson.D, key string, want int) {
		t.Helper()
		var reply bson.M
		require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"explain", command}, {"verbosity", "executionStats"}}).Decode(&reply))
		require.EqualValues(t, want, reply["executionStats"].(bson.M)["executionStages"].(bson.M)[key])
	}
	explain(cmd, "nMatched", 2)
	require.ErrorIs(t, c.FindOne(ctx, bson.M{"same": true}).Err(), mongo.ErrNoDocuments)
	cmd[1].Value = bson.A{op, bson.M{"q": q, "u": bson.M{"$set": bson.M{"same": false}}, "multi": true}}
	var reply bson.M
	require.NoError(t, c.Database().RunCommand(ctx, cmd).Decode(&reply))
	require.EqualValues(t, 2, reply["n"])
	n, err := c.CountDocuments(ctx, bson.M{"same": true})
	require.NoError(t, err)
	require.EqualValues(t, 2, n)
	fam := bson.D{{"findAndModify", c.Name()}, {"query", q}, {"collation", locale}, {"sort", bson.M{"rank": 1}}, {"update", bson.M{"$set": bson.M{"chosen": true}}}, {"new", true}}
	explain(fam, "nMatched", 1)
	require.ErrorIs(t, c.FindOne(ctx, bson.M{"chosen": true}).Err(), mongo.ErrNoDocuments)
	require.NoError(t, c.Database().RunCommand(ctx, fam).Decode(&reply))
	chosen := reply["value"].(bson.M)
	require.Equal(t, "A", chosen["_id"])
	require.Equal(t, true, chosen["chosen"])
	remove := append(fam[:4:4], bson.E{Key: "remove", Value: true})
	explain(remove, "nWouldDelete", 1)
	require.NoError(t, c.Database().RunCommand(ctx, remove).Decode(&reply))
	require.Equal(t, "A", reply["value"].(bson.M)["_id"])
	require.NoError(t, c.FindOne(ctx, bson.M{"_id": "a"}).Err())
	op["hint"] = "missing_index"
	cmd[1].Value = bson.A{op, bson.M{"q": q, "u": bson.M{"$inc": bson.M{"count": 1}}, "collation": locale, "upsert": true}}
	err = c.Database().RunCommand(ctx, append(cmd, bson.E{Key: "ordered", Value: false})).Err()
	var failure mongo.WriteException
	require.ErrorAs(t, err, &failure)
	require.Len(t, failure.WriteErrors, 1)
	require.EqualValues(t, 2, failure.WriteErrors[0].Code)
	require.NoError(t, c.FindOne(ctx, bson.M{"_id": "a", "count": 1}).Err())
}

func TestModifierLocaleCollation(t *testing.T) {
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.M{"_id": 1, "low": "item10", "high": "Item2", "tags": bson.A{"École"}, "remove": bson.A{"École", "x"}, "others": bson.A{"École", "x"}, "list": bson.A{"item10"}, "items": bson.A{bson.M{"name": "x"}, bson.M{"name": "École"}}})
	require.NoError(t, err)
	opts := options.Update().SetCollation(&options.Collation{Locale: "en", Strength: 1, NumericOrdering: true})
	_, err = c.UpdateOne(ctx, bson.M{"items.name": "ecole"}, bson.M{
		"$set": bson.M{"items.$.selected": true},
		"$min": bson.M{"low": "Item2"}, "$max": bson.M{"high": "item10"},
		"$addToSet": bson.M{"tags": bson.M{"$each": bson.A{"ecole", "B", "b"}}},
		"$pull":     bson.M{"remove": "ecole"}, "$pullAll": bson.M{"others": bson.A{"ecole"}},
		"$push": bson.M{"list": bson.M{"$each": bson.A{"Item2"}, "$sort": 1}},
	}, opts)
	require.NoError(t, err)
	opts.SetArrayFilters(options.ArrayFilters{Filters: []any{bson.M{"entry.name": "ecole"}}})
	_, err = c.UpdateOne(ctx, bson.M{}, bson.M{"$set": bson.M{"items.$[entry].filtered": true}}, opts)
	require.NoError(t, err)
	var doc bson.M
	require.NoError(t, c.FindOne(ctx, bson.M{}).Decode(&doc))
	require.Equal(t, "Item2", doc["low"])
	require.Equal(t, "item10", doc["high"])
	require.Equal(t, bson.A{"École", "B"}, doc["tags"])
	require.Equal(t, bson.A{"x"}, doc["remove"])
	require.Equal(t, bson.A{"x"}, doc["others"])
	require.Equal(t, bson.A{"Item2", "item10"}, doc["list"])
	require.Equal(t, bson.A{bson.M{"name": "x"}, bson.M{"name": "École", "selected": true, "filtered": true}}, doc["items"])
}

func TestHintLocaleCollation(t *testing.T) {
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{bson.M{"_id": 1, "name": "École"}, bson.M{"_id": 2, "name": "ECOLE", "rank": 1}, bson.M{"_id": 3, "name": "other", "rank": 2}})
	require.NoError(t, err)
	key := bson.D{{"rank", 1}}
	_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: key, Options: options.Index().SetName("ranked").SetSparse(true)})
	require.NoError(t, err)
	locale := bson.M{"locale": "en", "strength": 1}
	q := bson.M{"name": "ecole"}
	run := func(cmd bson.D) bson.M {
		t.Helper()
		var reply bson.M
		require.NoError(t, c.Database().RunCommand(ctx, cmd).Decode(&reply))
		return reply
	}
	explain := func(cmd bson.D, field string) {
		t.Helper()
		stats := run(bson.D{{"explain", cmd}, {"verbosity", "executionStats"}})["executionStats"].(bson.M)
		require.EqualValues(t, 1, stats["executionStages"].(bson.M)[field])
	}
	find := bson.D{{"find", c.Name()}, {"filter", q}, {"collation", locale}, {"hint", "ranked"}}
	batch := run(find)["cursor"].(bson.M)["firstBatch"].(bson.A)
	require.Len(t, batch, 1)
	require.EqualValues(t, 2, batch[0].(bson.M)["_id"])
	count := bson.D{{"count", c.Name()}, {"query", q}, {"collation", locale}, {"hint", key}}
	require.EqualValues(t, 1, run(count)["n"])
	explain(count, "nCounted")
	distinct := bson.D{{"distinct", c.Name()}, {"key", "_id"}, {"query", q}, {"collation", locale}, {"hint", "ranked"}}
	require.Equal(t, bson.A{int32(2)}, run(distinct)["values"])
	for _, cmd := range []bson.D{find, distinct} {
		stats := run(bson.D{{"explain", cmd}, {"verbosity", "executionStats"}})["executionStats"].(bson.M)
		require.EqualValues(t, 1, stats["nReturned"])
	}
	agg := bson.D{{"aggregate", c.Name()}, {"pipeline", bson.A{bson.M{"$match": q}, bson.M{"$count": "n"}}}, {"cursor", bson.M{}}, {"collation", locale}, {"hint", key}}
	require.EqualValues(t, 1, run(agg)["cursor"].(bson.M)["firstBatch"].(bson.A)[0].(bson.M)["n"])
	update := bson.D{{"update", c.Name()}, {"updates", bson.A{bson.M{"q": q, "u": bson.M{"$set": bson.M{"marked": true}}, "multi": true, "hint": key, "collation": locale}}}}
	explain(update, "nMatched")
	require.EqualValues(t, 1, run(update)["n"])
	fam := bson.D{{"findAndModify", c.Name()}, {"query", q}, {"update", bson.M{"$inc": bson.M{"visits": 1}}}, {"hint", "ranked"}, {"collation", locale}}
	explain(fam, "nMatched")
	before := run(fam)["value"].(bson.M)
	require.EqualValues(t, 2, before["_id"])
	require.Equal(t, true, before["marked"])
	del := bson.D{{"delete", c.Name()}, {"deletes", bson.A{bson.M{"q": q, "limit": 0, "collation": locale, "hint": "ranked"}}}}
	explain(del, "nWouldDelete")
	require.EqualValues(t, 1, run(del)["n"])
	require.NoError(t, c.FindOne(ctx, bson.M{"_id": 1, "marked": bson.M{"$exists": false}}).Err())
	for _, cmd := range []bson.D{find, count, distinct, agg, fam} {
		for i := range cmd {
			if cmd[i].Key == "hint" {
				cmd[i].Value = "missing_index"
			}
		}
		var failure mongo.CommandError
		require.ErrorAs(t, c.Database().RunCommand(ctx, cmd).Err(), &failure)
		require.EqualValues(t, 2, failure.Code)
	}
}

func TestBoundsLocaleCollation(t *testing.T) {
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{
		bson.M{"_id": 1, "name": "École10"},
		bson.M{"_id": 2, "name": "ECOLE2"},
		bson.M{"_id": 3, "name": "ecole12"},
		bson.M{"_id": 4, "name": "École1"},
		bson.M{"_id": 5, "name": "Ecole3"},
	})
	require.NoError(t, err)
	locale := &options.Collation{Locale: "en", Strength: 1, NumericOrdering: true}
	key := bson.D{{"name", 1}}
	_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: key, Options: options.Index().SetName("localized").SetCollation(locale)})
	require.NoError(t, err)
	opts := options.Find().SetHint("localized").SetCollation(locale).SetMin(bson.M{"name": "ecole2"}).SetMax(bson.M{"name": "ecole12"}).SetBatchSize(1)
	read := func(want ...string) {
		t.Helper()
		cur, err := c.Find(ctx, bson.M{}, opts)
		require.NoError(t, err)
		var docs []bson.M
		require.NoError(t, cur.All(ctx, &docs))
		var got []string
		for _, d := range docs {
			got = append(got, d["name"].(string))
		}
		require.Equal(t, want, got)
	}
	read("ECOLE2", "Ecole3", "École10")
	opts.SetHint(key).SetSort(bson.D{{"name", -1}})
	read("École10", "Ecole3", "ECOLE2")
	cmd := bson.D{{"find", c.Name()}, {"hint", key}, {"collation", bson.M{"locale": "en", "strength": 1, "numericOrdering": true}}, {"min", opts.Min}, {"max", opts.Max}}
	var reply bson.M
	require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"explain", cmd}, {"verbosity", "executionStats"}}).Decode(&reply))
	require.EqualValues(t, 3, reply["executionStats"].(bson.M)["nReturned"])
	for _, tc := range []struct {
		locale *options.Collation
		max    string
		code   int
	}{{locale, "ÉCOLE2", 51175}, {&options.Collation{Locale: "en", Strength: 2}, "ecole12", 51174}} {
		opts.SetCollation(tc.locale).SetMax(bson.M{"name": tc.max})
		_, err := c.Find(ctx, bson.M{}, opts)
		var failure mongo.CommandError
		require.ErrorAs(t, err, &failure)
		require.EqualValues(t, tc.code, failure.Code)
	}

	// An out-of-range element must not determine a multikey document's position.
	_, err = c.InsertMany(ctx, []any{
		bson.M{"_id": 6, "district": "Süd", "labels": bson.A{"x0", "X3", "x11"}},
		bson.M{"_id": 7, "district": "SUD", "labels": bson.A{"x10", "x2"}},
		bson.M{"_id": 8, "district": "sud", "labels": bson.A{"x1", "x12"}},
	})
	require.NoError(t, err)
	compound := bson.D{{"district", 1}, {"labels", -1}}
	_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: compound, Options: options.Index().SetName("compound").SetCollation(locale)})
	require.NoError(t, err)
	opts = options.Find().SetHint("compound").SetCollation(locale).SetMin(bson.D{{"district", "sud"}, {"labels", "X10"}}).SetMax(bson.D{{"district", "sud"}, {"labels", "X1"}})
	cur, err := c.Find(ctx, bson.M{}, opts)
	require.NoError(t, err)
	var docs []bson.M
	require.NoError(t, cur.All(ctx, &docs))
	require.Len(t, docs, 2)
	require.EqualValues(t, 7, docs[0]["_id"])
	require.EqualValues(t, 6, docs[1]["_id"])
	require.Equal(t, bson.A{"x0", "X3", "x11"}, docs[1]["labels"])
}

func TestAutoLocaleCollation(t *testing.T) {
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{
		bson.M{"_id": 1, "name": "École", "label": "Item10"},
		bson.M{"_id": 2, "name": "ECOLE", "label": "Item2"},
		bson.M{"_id": 3, "name": "Ecole", "label": "Item1"},
		bson.M{"_id": 4, "name": "other", "label": "Item2"},
	})
	require.NoError(t, err)
	loc := &options.Collation{Locale: "en", Strength: 1, NumericOrdering: true}
	locale := bson.M{"locale": "en", "strength": 1, "numericOrdering": true, "caseLevel": false}
	create := func(name string, key bson.D, opts *options.IndexOptions) {
		t.Helper()
		_, err := c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: key, Options: opts.SetName(name)})
		require.NoError(t, err)
	}
	create("wrong", bson.D{{"name", 1}, {"label", -1}}, options.Index().SetCollation(&options.Collation{Locale: "en", Strength: 2}))
	create("incomplete", bson.D{{"name", 1}, {"missing", 1}}, options.Index().SetCollation(loc).SetSparse(true))
	q := bson.M{"name": "ecole"}
	explain := func(filter bson.M, selected string, candidates, returned int, extra ...bson.E) {
		t.Helper()
		cmd := append(bson.D{{"find", c.Name()}, {"filter", filter}, {"collation", locale}}, extra...)
		var reply bson.M
		require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"explain", cmd}, {"verbosity", "executionStats"}}).Decode(&reply))
		planner := reply["queryPlanner"].(bson.M)
		if selected == "" {
			require.NotContains(t, planner, "collatedIndex")
		} else {
			require.Equal(t, selected, planner["collatedIndex"])
		}
		stats := reply["executionStats"].(bson.M)
		require.EqualValues(t, candidates, stats["nCandidatesRead"])
		require.EqualValues(t, returned, stats["nReturned"])
	}
	explain(q, "incomplete", 3, 3)
	create("names", bson.D{{"name", 1}}, options.Index().SetCollation(loc))
	create("by_label", bson.D{{"name", 1}, {"label", 1}}, options.Index().SetCollation(loc))
	explain(q, "names", 3, 3)
	explain(q, "by_label", 3, 3, bson.E{Key: "sort", Value: bson.D{{"label", -1}}})
	explain(bson.M{"name": bson.M{"$eq": "ecole"}, "label": bson.M{"$gte": "item2"}}, "by_label", 2, 2)
	explain(bson.M{"name": bson.M{"$in": bson.A{"ecole", "ÉCOLE"}}}, "names", 3, 3)
	explain(q, "", 4, 3, bson.E{Key: "hint", Value: "_id_"})
	explain(bson.M{}, "names", 4, 4, bson.E{Key: "sort", Value: bson.D{{"name", 1}}})
	cur, err := c.Find(ctx, q, options.Find().SetSort(bson.D{{"label", 1}}).SetCollation(loc).SetBatchSize(1).SetProjection(bson.M{"_id": 1}))
	require.NoError(t, err)
	var docs []bson.M
	require.NoError(t, cur.All(ctx, &docs))
	require.Equal(t, []bson.M{{"_id": int32(3)}, {"_id": int32(2)}, {"_id": int32(1)}}, docs)
	_, err = c.InsertOne(ctx, bson.M{"_id": 5, "name": "école", "label": bson.A{"Item1", "Item11"}})
	require.NoError(t, err)
	explain(bson.M{"name": "ecole", "label": bson.M{"$gt": "Item10", "$lt": "Item2"}}, "by_label", 2, 1)
}

func TestMembershipLocaleCollation(t *testing.T) {
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{
		bson.M{"_id": 1, "items": bson.A{bson.M{"name": "École", "city": "Oslo"}, bson.M{"name": "Other", "city": "Paris"}}, "label": "A", "state": "OPEN2"},
		bson.M{"_id": 2, "items": bson.A{bson.M{"name": "ecole", "city": "PARIS"}}, "label": "a", "state": "Open10"},
		bson.M{"_id": 3, "items": bson.A{bson.M{"name": "Shop", "city": "Rome"}}, "label": "A", "state": "open11"},
		bson.M{"_id": 4, "label": "B", "state": "Open1"},
	})
	require.NoError(t, err)
	locale := &options.Collation{Locale: "en", Strength: 1, NumericOrdering: true}
	create := func(name string, key bson.D, opts *options.IndexOptions) {
		t.Helper()
		_, err := c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: key, Options: opts.SetName(name).SetCollation(locale)})
		require.NoError(t, err)
	}
	check := func(filter bson.M, index string, candidates int, ids ...int32) {
		t.Helper()
		cmd := bson.D{{"find", c.Name()}, {"filter", filter}, {"collation", bson.M{"locale": "en", "strength": 1, "numericOrdering": true}}}
		var reply bson.M
		require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"explain", cmd}, {"verbosity", "executionStats"}}).Decode(&reply))
		plan := reply["queryPlanner"].(bson.M)
		if index == "" {
			require.NotContains(t, plan, "collatedIndex")
		} else {
			require.Equal(t, index, plan["collatedIndex"])
		}
		stats := reply["executionStats"].(bson.M)
		require.EqualValues(t, candidates, stats["nCandidatesRead"])
		require.EqualValues(t, len(ids), stats["nReturned"])
		cur, err := c.Find(ctx, filter, options.Find().SetCollation(locale).SetProjection(bson.M{"_id": 1}))
		require.NoError(t, err)
		var docs []bson.M
		require.NoError(t, cur.All(ctx, &docs))
		var got []int32
		for _, d := range docs {
			got = append(got, d["_id"].(int32))
		}
		require.ElementsMatch(t, ids, got)
	}
	create("items", bson.D{{"items.name", 1}, {"items.city", 1}}, options.Index())
	check(bson.M{"items.name": "ecole", "items.city": "paris"}, "items", 3, 1, 2)
	check(bson.M{"items": bson.M{"$elemMatch": bson.M{"name": "ecole", "city": "paris"}}}, "items", 2, 2)
	create("cities", bson.D{{"items.city", 1}}, options.Index().SetSparse(true))
	check(bson.M{"items.city": "paris"}, "cities", 2, 1, 2)
	check(bson.M{"items.city": nil}, "", 4, 4)
	create("active", bson.D{{"label", 1}}, options.Index().SetPartialFilterExpression(bson.M{"state": bson.M{"$gte": "open10"}}))
	check(bson.M{"label": "a", "state": "OPEN10"}, "active", 2, 2)
	check(bson.M{"label": "a", "state": "OPEN2"}, "", 4, 1)
	check(bson.M{"label": "a", "state": bson.M{"$in": bson.A{"OPEN10", "open2"}}}, "", 4, 1, 2)
	check(bson.M{"label": "a"}, "", 4, 1, 2, 3)
	cur, err := c.Find(ctx, bson.M{}, options.Find().SetHint("active").SetCollation(locale).SetSort(bson.D{{"label", 1}}).SetProjection(bson.M{"_id": 1}))
	require.NoError(t, err)
	var docs []bson.M
	require.NoError(t, cur.All(ctx, &docs))
	require.Len(t, docs, 2)
}

func TestPredicateLocaleCollation(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	point := func(x int) bson.M { return bson.M{"type": "Point", "coordinates": bson.A{x, 0}} }
	_, err := c.InsertMany(ctx, []any{
		bson.M{"_id": 1, "name": "École", "n": 5, "loc": point(0), "xy": bson.A{0, 0}},
		bson.M{"_id": 2, "name": "ECOLE", "n": 2, "loc": point(5), "xy": bson.A{5, 0}},
		bson.M{"_id": 3, "name": "Other", "n": 5, "loc": point(0), "xy": bson.A{0, 0}},
	})
	require.NoError(t, err)
	locale := &options.Collation{Locale: "en", Strength: 1}
	for _, tc := range []struct {
		op, field string
		arg       any
	}{
		{"$type", "n", "int"}, {"$mod", "n", bson.A{2, 1}},
		{"$bitsAllSet", "n", 5}, {"$bitsAnySet", "n", bson.A{0, 2}},
		{"$bitsAllClear", "n", 2}, {"$bitsAnyClear", "n", 2},
		{"$geoWithin", "loc", bson.M{"$centerSphere": bson.A{bson.A{0, 0}, 0.01}}},
		{"$geoWithin", "xy", bson.M{"$box": bson.A{bson.A{-1, -1}, bson.A{1, 1}}}},
		{"$within", "xy", bson.M{"$center": bson.A{bson.A{0, 0}, 1}}},
		{"$geoIntersects", "loc", bson.M{"$geometry": point(0)}},
	} {
		t.Run(tc.op+"/"+tc.field, func(t *testing.T) {
			filter := bson.M{"name": bson.M{"$eq": "ecole", "$type": "string"}, tc.field: bson.M{tc.op: tc.arg}, "$comment": "locale"}
			cur, err := c.Find(ctx, filter, options.Find().SetCollation(locale))
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cur.All(ctx, &rows))
			want := 1
			if tc.op == "$type" {
				want = 2
			}
			require.Len(t, rows, want)
			if want == 1 {
				require.Equal(t, "École", rows[0]["name"])
			}
			cnt, err := c.CountDocuments(ctx, filter, options.Count().SetCollation(locale))
			require.NoError(t, err)
			require.EqualValues(t, want, cnt)
			values, err := c.Distinct(ctx, "name", filter, options.Distinct().SetCollation(locale))
			require.NoError(t, err)
			require.Len(t, values, 1)
		})
	}
	n, err := c.CountDocuments(ctx, bson.M{"name": "ecole", "$sampleRate": 1.0}, options.Count().SetCollation(locale))
	require.NoError(t, err)
	require.EqualValues(t, 2, n)
	_, err = c.Find(ctx, bson.M{"name": bson.M{"$type": "STRING"}}, options.Find().SetCollation(locale))
	require.Error(t, err)
}

func TestKeyLocaleCollation(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	locale := &options.Collation{Locale: "en", Strength: 1}
	_, err := c.InsertMany(ctx, []any{
		bson.M{"_id": 1, "name": "École"},
		bson.M{"_id": 2, "name": "ecole"},
		bson.M{"_id": 3, "name": bson.A{"A", "ECOLE", "Z"}},
		bson.M{"_id": 4, "name": "other"},
	})
	require.NoError(t, err)
	_, err = c.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{"name", 1}}, Options: options.Index().SetName("local").SetCollation(locale)},
		{Keys: bson.D{{"name", 1}}, Options: options.Index().SetName("binary")},
	})
	require.NoError(t, err)
	run := func(o *options.FindOptions) []bson.M {
		t.Helper()
		cur, err := c.Find(ctx, bson.M{"name": "ecole"}, o.SetCollation(locale).SetBatchSize(1))
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cur.All(ctx, &rows))
		require.Len(t, rows, 3)
		return rows
	}
	keys := run(options.Find().SetHint("local").SetReturnKey(true))
	key := keys[0]["name"]
	require.IsType(t, "", key)
	require.NotEqual(t, "École", key)
	for _, row := range keys {
		require.Equal(t, bson.M{"name": key}, row)
	}
	if !setup.IsMongoDB(t) {
		require.Equal(t, keys, run(options.Find().SetReturnKey(true)))
	}
	bounded := run(options.Find().SetHint("local").SetMin(bson.D{{"name", "ÉCOLE"}}).SetMax(bson.D{{"name", "f"}}).SetReturnKey(true))
	require.Equal(t, keys, bounded)
	simple := run(options.Find().SetHint("binary").SetReturnKey(true))
	require.ElementsMatch(t, []bson.M{{"name": "A"}, {"name": "École"}, {"name": "ecole"}}, simple)
	project := bson.M{"name": 1, "rid": bson.M{"$meta": "recordId"}, "idx": bson.M{"$meta": "indexKey"}, "order": bson.M{"$meta": "sortKey"}}
	rows := run(options.Find().SetHint("local").SetSort(bson.D{{"name", 1}}).SetProjection(project))
	for _, row := range rows {
		require.Equal(t, bson.M{"name": key}, row["idx"])
		require.IsType(t, int64(0), row["rid"])
		if row["_id"] == int32(1) {
			require.Equal(t, "École", row["name"])
			require.Equal(t, bson.A{key}, row["order"])
		}
	}
	rows = run(options.Find().SetHint(bson.D{{"$natural", 1}}).SetProjection(bson.M{"name": 1, "idx": bson.M{"$meta": "indexKey"}}))
	for _, row := range rows {
		require.NotContains(t, row, "idx")
	}
}
