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
	"testing"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"

	"github.com/FerretDB/FerretDB/integration/setup"
)

func TestAggregateRegexFind(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.M{"_id": 1, "input": "é ab 😀 A", "wrong": 1})
	require.NoError(t, err)

	first := bson.M{"match": "ab", "idx": int32(2), "captures": bson.A{"b"}}
	second := bson.M{"match": "A", "idx": int32(7), "captures": bson.A{nil}}
	match := bson.M{"input": "$input", "regex": primitive.Regex{Pattern: "a(b)?", Options: "i"}}
	noMatch := bson.M{"input": "$input", "regex": "z"}
	missing := bson.M{"input": "$missing", "regex": "z"}
	zeroWidth := bson.M{"input": "é x", "regex": "^|$"}
	cursor, err := collection.Aggregate(ctx, bson.A{
		bson.M{"$project": bson.M{
			"_id": 0, "first": bson.M{"$regexFind": match}, "all": bson.M{"$regexFindAll": match},
			"noFirst": bson.M{"$regexFind": noMatch}, "noAll": bson.M{"$regexFindAll": noMatch},
			"missing": bson.M{"$regexFindAll": missing}, "zeroWidth": bson.M{"$regexFindAll": zeroWidth},
		}},
	})
	require.NoError(t, err)
	var docs []bson.M
	require.NoError(t, cursor.All(ctx, &docs))
	require.Equal(t, []bson.M{{
		"first": first, "all": bson.A{first, second}, "noFirst": nil, "noAll": bson.A{}, "missing": bson.A{},
		"zeroWidth": bson.A{
			bson.M{"match": "", "idx": int32(0), "captures": bson.A{}},
			bson.M{"match": "", "idx": int32(3), "captures": bson.A{}},
		},
	}}, docs)

	for _, tc := range []struct {
		name string
		spec bson.M
		code int32
	}{
		{"WrongInput", bson.M{"input": "$wrong", "regex": "."}, 51104},
		{"UnknownOption", bson.M{"input": "$input", "regex": ".", "extra": true}, 31024},
		{"DuplicateOptions", bson.M{"input": "$input", "regex": primitive.Regex{Pattern: ".", Options: "i"}, "options": ""}, 51107},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.M{"$project": bson.M{"all": bson.M{"$regexFindAll": tc.spec}}},
			})
			if err == nil {
				err = cursor.All(ctx, &[]bson.M{})
			}
			var commandErr mongo.CommandError
			require.ErrorAs(t, err, &commandErr)
			require.Equal(t, tc.code, commandErr.Code)
		})
	}
}
