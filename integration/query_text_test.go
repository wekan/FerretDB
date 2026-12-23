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
	"sort"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/FerretDB/FerretDB/integration/setup"
)

// findTextIDs runs the given filter and returns the sorted set of matched string _id values.
func findTextIDs(t *testing.T, ctx context.Context, collection *mongo.Collection, filter bson.D) []string {
	t.Helper()

	cursor, err := collection.Find(ctx, filter)
	require.NoError(t, err)

	var docs []bson.D
	require.NoError(t, cursor.All(ctx, &docs))

	ids := make([]string, 0, len(docs))
	for _, doc := range docs {
		for _, e := range doc {
			if e.Key == "_id" {
				ids = append(ids, e.Value.(string))
			}
		}
	}

	sort.Strings(ids)

	return ids
}

// TestQueryText covers creating a text index, listing it back, and running $text queries
// against FerretDB's partial (self-contained, no relevance scoring) $text implementation.
func TestQueryText(t *testing.T) {
	t.Parallel()

	ctx, collection := setup.Setup(t)

	// Create a compound text index on subject and body.
	indexName, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{"subject", "text"}, {"body", "text"}, {"tags", "text"}},
	})
	require.NoError(t, err)
	require.NotEmpty(t, indexName)

	// listIndexes must report the text index with its text key(s).
	cursor, err := collection.Indexes().List(ctx)
	require.NoError(t, err)

	var indexes []bson.D
	require.NoError(t, cursor.All(ctx, &indexes))

	var foundCompound bool

	for _, idx := range indexes {
		m := idx.Map()

		if m["name"] == indexName {
			foundCompound = true

			key, ok := m["key"].(bson.D)
			require.True(t, ok, "text index key should be a document")

			km := key.Map()
			assert.Equal(t, "text", km["subject"], "subject must be a text key")
			assert.Equal(t, "text", km["body"], "body must be a text key")

			// weights should be echoed back, defaulting to 1 per field.
			weights, ok := m["weights"].(bson.D)
			require.True(t, ok, "text index must report weights")
			wm := weights.Map()
			assert.EqualValues(t, 1, wm["subject"])
			assert.EqualValues(t, 1, wm["body"])

			// text index option defaults are reported.
			assert.Equal(t, "english", m["default_language"])
			assert.EqualValues(t, 3, m["textIndexVersion"])
		}
	}

	assert.True(t, foundCompound, "compound text index must be listed")

	// A separate collection verifies text index options (weights, default_language)
	// are accepted and round-tripped through listIndexes.
	weightedColl := collection.Database().Collection(collection.Name() + "_weighted")
	t.Cleanup(func() { _ = weightedColl.Drop(ctx) })

	weightedName, err := weightedColl.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{"title", "text"}},
		Options: options.Index().
			SetName("title_weighted").
			SetWeights(bson.D{{"title", 5}}).
			SetDefaultLanguage("spanish").
			SetLanguageOverride("locale").
			SetTextVersion(2),
	})
	require.NoError(t, err)
	require.Equal(t, "title_weighted", weightedName)

	wCursor, err := weightedColl.Indexes().List(ctx)
	require.NoError(t, err)

	var wIndexes []bson.D
	require.NoError(t, wCursor.All(ctx, &wIndexes))

	var foundWeighted bool

	for _, idx := range wIndexes {
		m := idx.Map()

		if m["name"] == "title_weighted" {
			foundWeighted = true

			weights, ok := m["weights"].(bson.D)
			require.True(t, ok, "weighted text index must report weights")
			assert.EqualValues(t, 5, weights.Map()["title"])
			assert.Equal(t, "spanish", m["default_language"])
			assert.Equal(t, "locale", m["language_override"])
			assert.EqualValues(t, 2, m["textIndexVersion"])
		}
	}

	assert.True(t, foundWeighted, "weighted text index must be listed")

	_, err = weightedColl.Indexes().DropOne(ctx, weightedName)
	require.NoError(t, err)

	// Insert test documents.
	docs := []any{
		bson.D{{"_id", "a"}, {"subject", "Coffee brewing"}, {"body", "How to make espresso"}},
		bson.D{{"_id", "b"}, {"subject", "Tea time"}, {"body", "Green tea and coffee alternatives"}},
		bson.D{{"_id", "c"}, {"subject", "Morning routine"}, {"body", "Wake up and stretch"}},
		bson.D{{"_id", "d"}, {"subject", "COFFEE facts"}, {"body", "Beans and roasting"}},
		bson.D{{"_id", "e"}, {"subject", "Nested"}, {"body", "plain"}, {"tags", bson.A{"barista", "milk"}}},
	}
	_, err = collection.InsertMany(ctx, docs)
	require.NoError(t, err)

	// Single term (case-insensitive word match across string fields).
	assert.Equal(t, []string{"a", "b", "d"},
		findTextIDs(t, ctx, collection, bson.D{{"$text", bson.D{{"$search", "coffee"}}}}))

	// Multi-term OR: matches documents containing any of the terms.
	assert.Equal(t, []string{"a", "b", "d", "e"},
		findTextIDs(t, ctx, collection, bson.D{{"$text", bson.D{{"$search", "coffee barista"}}}}))

	// Term matching recurses into arrays of strings.
	assert.Equal(t, []string{"e"},
		findTextIDs(t, ctx, collection, bson.D{{"$text", bson.D{{"$search", "milk"}}}}))

	// Case-sensitive matching: only the document with uppercase COFFEE.
	assert.Equal(t, []string{"d"},
		findTextIDs(t, ctx, collection, bson.D{
			{"$text", bson.D{{"$search", "COFFEE"}, {"$caseSensitive", true}}},
		}))

	// Quoted phrase: contiguous substring match.
	assert.Equal(t, []string{"a"},
		findTextIDs(t, ctx, collection, bson.D{
			{"$text", bson.D{{"$search", `"coffee brewing"`}}},
		}))

	// Phrase that does not occur contiguously matches nothing.
	assert.Empty(t,
		findTextIDs(t, ctx, collection, bson.D{
			{"$text", bson.D{{"$search", `"coffee routine"`}}},
		}))

	// Negation: exclude documents containing the negated term while requiring the positive.
	assert.Equal(t, []string{"a", "d"},
		findTextIDs(t, ctx, collection, bson.D{
			{"$text", bson.D{{"$search", "coffee -tea"}}},
		}))

	// An explicit English query language matches the default English index.
	assert.Equal(t, []string{"a", "b", "d"},
		findTextIDs(t, ctx, collection, bson.D{
			{"$text", bson.D{{"$search", "coffee"}, {"$language", "english"}, {"$diacriticSensitive", false}}},
		}))
}

// TestQueryTextErrors covers invalid $text queries.
func TestQueryTextErrors(t *testing.T) {
	t.Parallel()

	ctx, collection := setup.Setup(t)

	_, err := collection.InsertOne(ctx, bson.D{{"_id", "a"}, {"subject", "coffee"}})
	require.NoError(t, err)

	for name, tc := range map[string]struct { //nolint:vet // used for test only
		filter bson.D
	}{
		"NonStringSearch": {
			filter: bson.D{{"$text", bson.D{{"$search", int32(123)}}}},
		},
		"MissingSearch": {
			filter: bson.D{{"$text", bson.D{}}},
		},
		"NonBoolCaseSensitive": {
			filter: bson.D{{"$text", bson.D{{"$search", "coffee"}, {"$caseSensitive", "yes"}}}},
		},
		"NotADocument": {
			filter: bson.D{{"$text", "coffee"}},
		},
	} {
		name, tc := name, tc
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			cursor, err := collection.Find(ctx, tc.filter)
			if err == nil {
				// Some drivers defer the error until the cursor is iterated.
				err = cursor.All(ctx, &[]bson.D{})
			}

			require.Error(t, err)

			var cmdErr mongo.CommandError
			require.ErrorAs(t, err, &cmdErr)
		})
	}
}

func TestQueryTextIndexFields(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires text index metadata")
	}
	ctx, collection := setup.Setup(t)
	_, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{"title", "text"}, {"sections.body", "text"}},
		Options: options.Index().SetDefaultLanguage("none").SetWeights(
			bson.D{{"title", 5}, {"sections.body", 1}},
		),
	})
	require.NoError(t, err)
	_, err = collection.InsertMany(ctx, []any{
		bson.D{{"_id", "title"}, {"title", "coffee"}, {"excluded", "tea"}},
		bson.D{{"_id", "body"}, {"sections", bson.A{bson.D{{"body", bson.A{"coffee"}}}}}},
		bson.D{{"_id", "excluded"}, {"excluded", "coffee"}},
		bson.D{{"_id", "object"}, {"title", bson.D{{"nested", "coffee"}}}},
		bson.D{{"_id", "array"}, {"title", bson.A{bson.A{"coffee"}}}},
	})
	require.NoError(t, err)
	filter := bson.D{{"$text", bson.D{{"$search", "coffee -tea"}}}}
	require.Equal(t, []string{"body", "title"}, findTextIDs(t, ctx, collection, filter))

	n, err := collection.CountDocuments(ctx, filter)
	require.NoError(t, err)
	require.EqualValues(t, 2, n)
	results, err := collection.Distinct(ctx, "_id", filter)
	require.NoError(t, err)
	require.ElementsMatch(t, []any{"body", "title"}, results)

	// A continuation after the first batch keeps the same fields and weights.
	cursor, err := collection.Find(ctx, filter, options.Find().SetBatchSize(1).SetProjection(bson.D{
		{"_id", 1}, {"score", bson.D{{"$meta", "textScore"}}},
	}))
	require.NoError(t, err)
	var scores []struct {
		ID    string  `bson:"_id"`
		Score float64 `bson:"score"`
	}
	require.NoError(t, cursor.All(ctx, &scores))
	require.Len(t, scores, 2)
	byID := make(map[string]float64, len(scores))
	for _, score := range scores {
		byID[score.ID] = score.Score
	}
	require.Positive(t, byID["body"])
	require.Greater(t, byID["title"], byID["body"])
}

func TestQueryTextWildcardIndex(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires text index metadata")
	}
	ctx, collection := setup.Setup(t)
	_, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{"$**", "text"}},
		Options: options.Index().SetLanguageOverride("locale"),
	})
	require.NoError(t, err)
	_, err = collection.InsertMany(ctx, []any{
		bson.D{{"_id", "wildcard"}, {"nested", bson.D{{"body", "spanish"}}}},
		bson.D{{"_id", "override"}, {"locale", "spanish"}},
	})
	require.NoError(t, err)
	require.Equal(t, []string{"wildcard"}, findTextIDs(t, ctx, collection, bson.D{{"$text", bson.D{{"$search", "spanish"}}}}))
}

func TestQueryTextLanguages(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires text index metadata")
	}
	ctx, collection := setup.Setup(t)
	_, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{"body", "text"}},
		Options: options.Index().SetLanguageOverride("locale"),
	})
	require.NoError(t, err)
	_, err = collection.InsertMany(ctx, []any{
		bson.D{{"_id", "english"}, {"body", "the dogs are running"}},
		bson.D{{"_id", "unprocessed"}, {"body", "the dogs are running"}, {"locale", "none"}},
		bson.D{{"_id", "spanish"}, {"body", "estamos hablando"}, {"locale", "es"}},
	})
	require.NoError(t, err)

	for _, test := range []struct {
		name, search, language string
		want                   []string
	}{
		{name: "defaultEnglish", search: "run", want: []string{"english"}},
		{name: "englishAlias", search: "dog", language: "en", want: []string{"english"}},
		{name: "englishStopWords", search: "the and"},
		{name: "noneDoesNotStem", search: "running", language: "none", want: []string{"unprocessed"}},
		{name: "noneKeepsStopWords", search: "the", language: "none", want: []string{"unprocessed"}},
		{name: "spanishOverride", search: "hablar", language: "es", want: []string{"spanish"}},
		{name: "spanishStopWords", search: "estamos", language: "es"},
	} {
		t.Run(test.name, func(t *testing.T) {
			text := bson.D{{"$search", test.search}}
			if test.language != "" {
				text = append(text, bson.E{Key: "$language", Value: test.language})
			}
			filter := bson.D{{"$text", text}}
			require.ElementsMatch(t, test.want, findTextIDs(t, ctx, collection, filter))
			n, err := collection.CountDocuments(ctx, filter)
			require.NoError(t, err)
			require.EqualValues(t, len(test.want), n)
		})
	}

	// Scoring sees the same English stem and the same resolved fields as matching.
	var scored struct {
		Score float64 `bson:"score"`
	}
	err = collection.FindOne(ctx, bson.D{{"$text", bson.D{{"$search", "run"}}}},
		options.FindOne().SetProjection(bson.D{{"score", bson.D{{"$meta", "textScore"}}}})).Decode(&scored)
	require.NoError(t, err)
	require.Positive(t, scored.Score)
}

func TestQueryTextIndexDefaultLanguage(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires text index metadata")
	}
	ctx, collection := setup.Setup(t)
	_, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{"body", "text"}},
		Options: options.Index().SetDefaultLanguage("spanish"),
	})
	require.NoError(t, err)
	_, err = collection.InsertOne(ctx, bson.D{{"_id", "spanish"}, {"body", "estamos hablando"}})
	require.NoError(t, err)
	require.Equal(t, []string{"spanish"}, findTextIDs(t, ctx, collection, bson.D{{"$text", bson.D{{"$search", "hablar"}}}}))
}

func TestQueryTextDiacritics(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires text index metadata")
	}
	ctx, collection := setup.Setup(t)
	_, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{"body", "text"}},
		Options: options.Index().SetDefaultLanguage("none"),
	})
	require.NoError(t, err)
	_, err = collection.InsertMany(ctx, []any{
		bson.D{{"_id", "accent"}, {"body", "café au lait"}},
		bson.D{{"_id", "decomposed"}, {"body", "cafe\u0301 au lait"}},
		bson.D{{"_id", "plain"}, {"body", "cafe au lait"}},
		bson.D{{"_id", "upper"}, {"body", "CAFÉ au lait"}},
		bson.D{{"_id", "upperPlain"}, {"body", "CAFE au lait"}},
		bson.D{{"_id", "other"}, {"body", "du lait chaud"}},
	})
	require.NoError(t, err)

	for _, test := range []struct {
		name, search                      string
		caseSensitive, diacriticSensitive bool
		want                              []string
	}{
		{name: "defaultTerm", search: "cafe", want: []string{"accent", "decomposed", "plain", "upper", "upperPlain"}},
		{name: "sensitiveTerm", search: "café", diacriticSensitive: true, want: []string{"accent", "upper"}},
		{name: "sensitivePlainTerm", search: "cafe", diacriticSensitive: true, want: []string{"plain", "upperPlain"}},
		{name: "caseOnly", search: "CAFÉ", caseSensitive: true, want: []string{"upper", "upperPlain"}},
		{name: "caseAndAccent", search: "CAFÉ", caseSensitive: true, diacriticSensitive: true, want: []string{"upper"}},
		{name: "defaultPhrase", search: `"cafe au lait"`, want: []string{"accent", "decomposed", "plain", "upper", "upperPlain"}},
		{name: "sensitivePhrase", search: `"café au lait"`, diacriticSensitive: true, want: []string{"accent", "upper"}},
		{name: "phraseAndWord", search: `chaud "café au lait"`, want: []string{"accent", "decomposed", "plain", "upper", "upperPlain"}},
		{name: "requiredPhrases", search: `"café au lait" "du lait chaud"`},
		{name: "defaultNegation", search: "lait -café", want: []string{"other"}},
		{name: "sensitiveNegation", search: "lait -café", diacriticSensitive: true, want: []string{"decomposed", "other", "plain", "upperPlain"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			filter := bson.D{{"$text", bson.D{
				{"$search", test.search}, {"$caseSensitive", test.caseSensitive}, {"$diacriticSensitive", test.diacriticSensitive},
			}}}
			require.ElementsMatch(t, test.want, findTextIDs(t, ctx, collection, filter))
			count, err := collection.CountDocuments(ctx, filter)
			require.NoError(t, err)
			require.EqualValues(t, len(test.want), count)
		})
	}

	var score struct {
		Score float64 `bson:"score"`
	}
	err = collection.FindOne(ctx, bson.D{{"_id", "accent"}, {"$text", bson.D{{"$search", "cafe"}}}},
		options.FindOne().SetProjection(bson.D{{"score", bson.D{{"$meta", "textScore"}}}})).Decode(&score)
	require.NoError(t, err)
	require.Positive(t, score.Score)
}

func TestQueryTextLegacyIndexDiacritics(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires text index metadata")
	}
	ctx, collection := setup.Setup(t)
	_, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{"body", "text"}},
		Options: options.Index().SetDefaultLanguage("none").SetTextVersion(2),
	})
	require.NoError(t, err)
	_, err = collection.InsertMany(ctx, []any{
		bson.D{{"_id", "accent"}, {"body", "café"}},
		bson.D{{"_id", "plain"}, {"body", "cafe"}},
	})
	require.NoError(t, err)
	for _, sensitive := range []bool{false, true} {
		filter := bson.D{{"$text", bson.D{{"$search", "cafe"}, {"$diacriticSensitive", sensitive}}}}
		require.Equal(t, []string{"plain"}, findTextIDs(t, ctx, collection, filter))
	}
}

func TestQueryTextScoreNormalization(t *testing.T) {
	t.Parallel()

	for _, version := range []int32{1, 2, 3} {
		t.Run(map[int32]string{1: "v1", 2: "v2", 3: "v3"}[version], func(t *testing.T) {
			ctx, collection := setup.Setup(t)
			_, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{
				Keys: bson.D{{"title", "text"}, {"body", "text"}},
				Options: options.Index().SetTextVersion(version).SetDefaultLanguage("none").
					SetWeights(bson.D{{"title", 5}}),
			})
			require.NoError(t, err)
			_, err = collection.InsertMany(ctx, []any{
				bson.D{{"_id", "single"}, {"body", "COFFEE"}},
				bson.D{{"_id", "repeat"}, {"body", "Coffee coffee tea"}},
				bson.D{{"_id", "weighted"}, {"title", "coffee"}, {"body", bson.A{"coffee tea", "coffee"}}},
				bson.D{{"_id", "accent"}, {"body", "café"}},
			})
			require.NoError(t, err)

			for _, test := range []struct {
				id, search string
				sensitive  bool
				want       float64
			}{
				{"single", "coffee", false, 1.1},
				{"repeat", "coffee coffee -milk", false, 1.25},
				{"repeat", "Coffee", true, 1.25},
				{"repeat", `"coffee tea"`, false, 1.25 + 2.0/3},
				{"weighted", "coffee", false, 5.5 + 0.75 + 1.1},
				{"accent", "café", false, map[int32]float64{1: 1.1, 2: 1.1, 3: 1}[version]},
			} {
				var result struct{ Score float64 }
				err := collection.FindOne(ctx, bson.D{{"_id", test.id}, {"$text", bson.D{
					{"$search", test.search}, {"$caseSensitive", test.sensitive},
				}}}, options.FindOne().SetProjection(bson.D{{"score", bson.D{{"$meta", "textScore"}}}})).Decode(&result)
				require.NoError(t, err, "%s %s", test.id, test.search)
				require.InDelta(t, test.want, result.Score, 1e-12, "%s %s", test.id, test.search)
			}
		})
	}
}

func TestQueryTextNestedLanguageOverride(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires text index metadata")
	}

	for _, version := range []int32{1, 3} {
		t.Run(map[int32]string{1: "v1", 3: "v3"}[version], func(t *testing.T) {
			ctx, collection := setup.Setup(t)
			_, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{
				Keys:    bson.D{{"content.body", "text"}},
				Options: options.Index().SetTextVersion(version).SetLanguageOverride("locale"),
			})
			require.NoError(t, err)
			_, err = collection.InsertMany(ctx, []any{
				bson.D{{"_id", "nested"}, {"content", bson.D{{"locale", "none"}, {"body", "running"}}}},
				bson.D{{"_id", "root"}, {"locale", "none"}, {"content", bson.D{{"locale", "english"}, {"body", "running"}}}},
			})
			require.NoError(t, err)

			wantUnrecognized := []string(nil)
			if version == 1 {
				_, err = collection.InsertOne(ctx, bson.D{{"_id", "unrecognized"}, {"locale", "unrecognized"},
					{"content", bson.D{{"body", "walking"}}}})
				require.NoError(t, err)
				wantUnrecognized = []string{"unrecognized"}
			}
			require.ElementsMatch(t, wantUnrecognized, findTextIDs(t, ctx, collection, bson.D{
				{"$text", bson.D{{"$search", "walking"}, {"$language", "none"}}},
			}))

			wantStemmed, wantLiteral := "nested", "root"
			if version == 3 {
				wantStemmed, wantLiteral = wantLiteral, wantStemmed
			}
			for _, test := range []struct{ search, language, id string }{
				{"run", "english", wantStemmed},
				{"running", "none", wantLiteral},
			} {
				filter := bson.D{{"$text", bson.D{{"$search", test.search}, {"$language", test.language}}}}
				require.Equal(t, []string{test.id}, findTextIDs(t, ctx, collection, filter))
				var score struct{ Score float64 }
				err := collection.FindOne(ctx, filter,
					options.FindOne().SetProjection(bson.D{{"score", bson.D{{"$meta", "textScore"}}}})).Decode(&score)
				require.NoError(t, err)
				require.Positive(t, score.Score)
			}
		})
	}
}

func TestQueryTextLegacyLanguageNames(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires text index metadata")
	}
	ctx, collection := setup.Setup(t)
	_, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{"body", "text"}}, Options: options.Index().SetTextVersion(1),
	})
	require.NoError(t, err)
	_, err = collection.InsertMany(ctx, []any{
		bson.D{{"_id", "english"}, {"body", "the running"}},
		bson.D{{"_id", "short"}, {"body", "the running"}, {"language", "en"}},
		bson.D{{"_id", "iso"}, {"body", "the running"}, {"language", "eng"}},
		bson.D{{"_id", "uppercase"}, {"body", "the running"}, {"language", "ENGLISH"}},
	})
	require.NoError(t, err)
	for _, test := range []struct {
		search, language string
		want             []string
	}{
		{"the", "english", nil},
		{"the", "en", []string{"iso", "short", "uppercase"}},
		{"run", "eng", []string{"english", "iso", "short"}},
		{"running", "ENGLISH", []string{"uppercase"}},
		{"running", "unrecognized", []string{"uppercase"}},
	} {
		filter := bson.D{{"$text", bson.D{{"$search", test.search}, {"$language", test.language}}}}
		require.ElementsMatch(t, test.want, findTextIDs(t, ctx, collection, filter), "%s %s", test.search, test.language)
	}
}

func TestQueryTextWildcardWeights(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires text index metadata")
	}
	for _, test := range []struct {
		name         string
		version      int32
		nestedWeight float64
	}{
		{"v1", 1, 5},
		{"v2", 2, 7},
		{"v3", 3, 7},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, collection := setup.Setup(t)
			_, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{
				Keys: bson.D{{"$**", "text"}},
				Options: options.Index().SetTextVersion(test.version).SetDefaultLanguage("none").
					SetWeights(bson.D{{"body", 5}, {"nested.body", 7}}),
			})
			require.NoError(t, err)
			_, err = collection.InsertOne(ctx, bson.D{
				{"body", "coffee"},
				{"nested", bson.A{bson.D{{"body", "tea"}, {"extra", "cocoa"}}}},
			})
			require.NoError(t, err)
			for _, term := range []struct {
				word   string
				weight float64
			}{{"coffee", 5}, {"tea", test.nestedWeight}, {"cocoa", 1}} {
				var result struct{ Score float64 }
				err := collection.FindOne(ctx, bson.D{{"$text", bson.D{{"$search", term.word}}}},
					options.FindOne().SetProjection(bson.D{{"score", bson.D{{"$meta", "textScore"}}}})).Decode(&result)
				require.NoError(t, err, term.word)
				require.InDelta(t, 1.1*term.weight, result.Score, 1e-12, term.word)
			}
		})
	}
}

func TestQueryTextMultipleArrayLevels(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires text index metadata")
	}
	for _, test := range []struct {
		name    string
		version int32
		want    []string
	}{
		{"v1", 1, []string{"plain"}},
		{"v2", 2, []string{"array", "nested", "plain"}},
		{"v3", 3, []string{"array", "nested", "plain"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, collection := setup.Setup(t)
			_, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{
				Keys:    bson.D{{"sections.body", "text"}},
				Options: options.Index().SetTextVersion(test.version).SetDefaultLanguage("none"),
			})
			require.NoError(t, err)
			_, err = collection.InsertMany(ctx, []any{
				bson.D{{"_id", "plain"}, {"sections", bson.D{{"body", bson.A{"coffee"}}}}},
				bson.D{{"_id", "array"}, {"sections", bson.A{bson.D{{"body", "coffee"}}}}},
				bson.D{{"_id", "nested"}, {"sections", bson.A{bson.D{{"body", bson.A{"coffee"}}}}}},
				bson.D{{"_id", "adjacent"}, {"sections", bson.A{bson.A{bson.D{{"body", "coffee"}}}}}},
			})
			require.NoError(t, err)
			filter := bson.D{{"$text", bson.D{{"$search", "coffee"}}}}
			require.Equal(t, test.want, findTextIDs(t, ctx, collection, filter))
			count, err := collection.CountDocuments(ctx, filter)
			require.NoError(t, err)
			require.EqualValues(t, len(test.want), count)
		})
	}
}

func TestQueryTextNumberedArrayPath(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires text index metadata")
	}
	for _, test := range []struct {
		name    string
		version int32
		want    []string
	}{
		{"v1", 1, []string{"first", "object"}},
		{"v2", 2, []string{"object"}},
		{"v3", 3, []string{"object"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, collection := setup.Setup(t)
			_, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{
				Keys:    bson.D{{"sections.0.body", "text"}},
				Options: options.Index().SetTextVersion(test.version).SetDefaultLanguage("none"),
			})
			require.NoError(t, err)
			value := bson.D{{"body", "coffee"}}
			_, err = collection.InsertMany(ctx, []any{
				bson.D{{"_id", "first"}, {"sections", bson.A{value, bson.D{}}}},
				bson.D{{"_id", "second"}, {"sections", bson.A{bson.D{}, value}}},
				bson.D{{"_id", "object"}, {"sections", bson.D{{"0", value}}}},
			})
			require.NoError(t, err)
			require.Equal(t, test.want, findTextIDs(t, ctx, collection, bson.D{{"$text", bson.D{{"$search", "coffee"}}}}))
		})
	}
}

func TestQueryTextBasicTokenizer(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires text index metadata")
	}
	for _, test := range []struct {
		name    string
		version int32
	}{
		{"v1", 1}, {"v2", 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, collection := setup.Setup(t)
			_, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{
				Keys:    bson.D{{"body", "text"}},
				Options: options.Index().SetTextVersion(test.version).SetDefaultLanguage("none"),
			})
			require.NoError(t, err)
			_, err = collection.InsertMany(ctx, []any{
				bson.D{{"_id", "underscore"}, {"body", "coffee_tea"}},
				bson.D{{"_id", "apostrophe"}, {"body", "coffee'tea"}},
				bson.D{{"_id", "unicode"}, {"body", "coffee—tea"}},
				bson.D{{"_id", "accent"}, {"body", "ÉCOLE"}},
			})
			require.NoError(t, err)
			for _, term := range []struct {
				word string
				want []string
			}{
				{"coffee", []string{"apostrophe"}},
				{"COFFEE_TEA", []string{"underscore"}},
				{"coffee—tea", []string{"unicode"}},
				{"École", []string{"accent"}},
				{"école", nil},
			} {
				filter := bson.D{{"$text", bson.D{{"$search", term.word}}}}
				require.ElementsMatch(t, term.want, findTextIDs(t, ctx, collection, filter), term.word)
			}
		})
	}
}

func TestQueryTextQueryDelimiters(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires text index metadata")
	}
	ctx, collection := setup.Setup(t)
	_, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{"body", "text"}}, Options: options.Index().SetDefaultLanguage("none"),
	})
	require.NoError(t, err)
	_, err = collection.InsertMany(ctx, []any{
		bson.D{{"_id", "coffee"}, {"body", "coffee"}},
		bson.D{{"_id", "tea"}, {"body", "tea"}},
		bson.D{{"_id", "ordered"}, {"body", "coffee tea"}},
		bson.D{{"_id", "reverse"}, {"body", "tea coffee"}},
		bson.D{{"_id", "milk"}, {"body", "milk"}},
	})
	require.NoError(t, err)
	for _, test := range []struct {
		search string
		want   []string
	}{
		{"coffee-tea", []string{"coffee", "ordered", "reverse", "tea"}},
		{"coffee - tea", []string{"coffee", "ordered", "reverse", "tea"}},
		{"coffee\v-tea", []string{"coffee"}},
		{"milk -coffee-tea", []string{"milk"}},
		{`milk"coffee tea"`, []string{"ordered"}},
		{`milk -"coffee tea"-"tea coffee" coffee`, []string{"coffee", "milk"}},
		{`"coffee tea`, []string{"coffee", "ordered", "reverse", "tea"}},
	} {
		filter := bson.D{{"$text", bson.D{{"$search", test.search}}}}
		require.ElementsMatch(t, test.want, findTextIDs(t, ctx, collection, filter), "%q", test.search)
	}
}

func TestQueryTextBasicPhraseCase(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires text index metadata")
	}
	for _, test := range []struct {
		name    string
		version int32
	}{
		{"v1", 1}, {"v2", 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, collection := setup.Setup(t)
			_, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{
				Keys:    bson.D{{"body", "text"}},
				Options: options.Index().SetTextVersion(test.version).SetDefaultLanguage("none"),
			})
			require.NoError(t, err)
			_, err = collection.InsertMany(ctx, []any{
				bson.D{{"_id", "lower"}, {"body", "école tea"}},
				bson.D{{"_id", "upper"}, {"body", "ÉCOLE TEA"}},
			})
			require.NoError(t, err)
			for _, phrase := range []struct {
				search string
				want   string
			}{
				{`"école tea"`, "lower"},
				{`"École tea"`, "upper"},
				{`tea -"école tea"`, "upper"},
				{`tea -"École tea"`, "lower"},
			} {
				filter := bson.D{{"$text", bson.D{{"$search", phrase.search}}}}
				require.Equal(t, []string{phrase.want}, findTextIDs(t, ctx, collection, filter), phrase.search)
			}
		})
	}
}

func TestQueryTextEmbeddedNUL(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires text index metadata and storage of embedded NULs")
	}
	for _, test := range []struct {
		name    string
		version int32
	}{
		{"v1", 1}, {"v2", 2}, {"v3", 3},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, collection := setup.Setup(t)
			_, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{
				Keys:    bson.D{{"body", "text"}},
				Options: options.Index().SetTextVersion(test.version).SetDefaultLanguage("none"),
			})
			require.NoError(t, err)
			_, err = collection.InsertOne(ctx, bson.D{{"_id", "sample"}, {"body", "fresh coffee \x00 fresh tea suffix"}})
			require.NoError(t, err)
			for _, phrase := range []struct {
				search    string
				sensitive bool
				match     bool
			}{
				{`"fresh tea"`, false, false},
				{`"fresh tea"`, true, false},
				{`fresh -"fresh tea"`, false, true},
				{`fresh -"fresh tea"`, true, true},
				{"suffix", false, test.version == 1},
				{"suffix", true, false},
				{"fresh -suffix", false, true},
				{"fresh -suffix", true, true},
			} {
				filter := bson.D{{"$text", bson.D{{"$search", phrase.search}, {"$caseSensitive", phrase.sensitive}}}}
				want := []string{}
				if phrase.match {
					want = []string{"sample"}
				}
				require.Equal(t, want, findTextIDs(t, ctx, collection, filter), "%s case-sensitive=%t", phrase.search, phrase.sensitive)
			}
		})
	}
}

func TestQueryTextPhraseQueryNUL(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires text index metadata")
	}
	for _, test := range []struct {
		name    string
		version int32
	}{
		{"v1", 1}, {"v2", 2}, {"v3", 3},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, collection := setup.Setup(t)
			_, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{
				Keys:    bson.D{{"body", "text"}},
				Options: options.Index().SetTextVersion(test.version).SetDefaultLanguage("none"),
			})
			require.NoError(t, err)
			_, err = collection.InsertOne(ctx, bson.D{{"_id", "sample"}, {"body", "coffee milk tea"}})
			require.NoError(t, err)
			for _, phrase := range []struct {
				search    string
				sensitive bool
				match     bool
			}{
				{"\"coffee\x00 tea\"", false, test.version < 3},
				{"\"coffee\x00 tea\"", true, false},
				{"tea -\"coffee\x00 tea\"", false, test.version >= 3},
				{"tea -\"coffee\x00 tea\"", true, true},
			} {
				filter := bson.D{{"$text", bson.D{{"$search", phrase.search}, {"$caseSensitive", phrase.sensitive}}}}
				want := []string{}
				if phrase.match {
					want = []string{"sample"}
				}
				require.Equal(t, want, findTextIDs(t, ctx, collection, filter), "%q case-sensitive=%t", phrase.search, phrase.sensitive)
			}
		})
	}
}

func TestQueryTextCompoundPrefix(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires text index metadata")
	}
	ctx, collection := setup.Setup(t)
	_, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{"tenant", 1}, {"group", -1}, {"body", "text"}, {"suffix", 1}},
	})
	require.NoError(t, err)
	_, err = collection.InsertMany(ctx, []any{
		bson.D{{"_id", "match"}, {"tenant", "one"}, {"group", 1}, {"body", "coffee"}},
		bson.D{{"_id", "other"}, {"tenant", "two"}, {"group", 1}, {"body", "coffee"}},
	})
	require.NoError(t, err)

	for _, test := range []struct {
		name   string
		prefix bson.D
		valid  bool
	}{
		{"literal", bson.D{{"tenant", "one"}, {"group", 1}}, true},
		{"explicit", bson.D{{"tenant", bson.D{{"$eq", "one"}}}, {"group", 1}}, true},
		{"and", bson.D{{"$and", bson.A{bson.D{{"tenant", "one"}}, bson.D{{"group", 1}}}}}, true},
		{"missing", bson.D{{"tenant", "one"}}, false},
		{"range", bson.D{{"tenant", "one"}, {"group", bson.D{{"$gte", 1}}}}, false},
		{"singleIn", bson.D{{"tenant", bson.D{{"$in", bson.A{"one"}}}}, {"group", 1}}, true},
		{"multipleIn", bson.D{{"tenant", bson.D{{"$in", bson.A{"one", "two"}}}}, {"group", 1}}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			filter := append(bson.D{{"$text", bson.D{{"$search", "coffee"}}}}, test.prefix...)
			check := func(cursor *mongo.Cursor, err error) {
				t.Helper()
				if !test.valid {
					var commandErr mongo.CommandError
					require.ErrorAs(t, err, &commandErr)
					require.EqualValues(t, 291, commandErr.Code)
					return
				}
				require.NoError(t, err)
				var results []struct {
					ID string `bson:"_id"`
				}
				require.NoError(t, cursor.All(ctx, &results))
				require.Len(t, results, 1)
				require.Equal(t, "match", results[0].ID)
			}
			check(collection.Find(ctx, filter))
			check(collection.Aggregate(ctx, mongo.Pipeline{bson.D{{"$match", filter}}}))
		})
	}
}

func TestQueryTextScoreSort(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires text index metadata")
	}
	ctx, collection := setup.Setup(t)
	_, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{"body", "text"}}, Options: options.Index().SetDefaultLanguage("none"),
	})
	require.NoError(t, err)
	_, err = collection.InsertMany(ctx, []any{
		bson.D{{"_id", "a"}, {"body", "coffee tea"}, {"rank", 99}},
		bson.D{{"_id", "b"}, {"body", "coffee coffee"}, {"rank", -1}},
		bson.D{{"_id", "c"}, {"body", "coffee coffee"}, {"rank", 0}},
	})
	require.NoError(t, err)
	filter := bson.D{{"$text", bson.D{{"$search", "coffee"}}}}
	sort := bson.D{{"rank", bson.D{{"$meta", "textScore"}}}, {"_id", -1}}
	for _, test := range []struct {
		limit int64
		want  []string
	}{{0, []string{"c", "b", "a"}}, {2, []string{"c", "b"}}} {
		cursor, err := collection.Find(ctx, filter, options.Find().SetSort(sort).SetLimit(test.limit).
			SetProjection(bson.D{{"_id", 1}}).SetBatchSize(1))
		require.NoError(t, err)
		var docs []struct {
			ID string `bson:"_id"`
		}
		require.NoError(t, cursor.All(ctx, &docs))
		ids := make([]string, len(docs))
		for i, doc := range docs {
			ids[i] = doc.ID
		}
		require.Equal(t, test.want, ids)
	}
	var explained struct {
		ExecutionStats struct {
			Returned int32 `bson:"nReturned"`
		} `bson:"executionStats"`
	}
	err = collection.Database().RunCommand(ctx, bson.D{
		{"explain", bson.D{{"find", collection.Name()}, {"filter", filter}, {"sort", sort}, {"limit", 2}}},
		{"verbosity", "executionStats"},
	}).Decode(&explained)
	require.NoError(t, err)
	require.EqualValues(t, 2, explained.ExecutionStats.Returned)

	_, err = collection.Find(ctx, bson.D{{"_id", "a"}}, options.Find().SetSort(sort))
	var commandErr mongo.CommandError
	require.ErrorAs(t, err, &commandErr)
	require.EqualValues(t, 40218, commandErr.Code)
}

func TestQueryTextAggregateScore(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires text index metadata")
	}
	ctx, collection := setup.Setup(t)
	_, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{"body", "text"}}, Options: options.Index().SetDefaultLanguage("none"),
	})
	require.NoError(t, err)
	_, err = collection.InsertMany(ctx, []any{
		bson.D{{"_id", "low"}, {"body", "coffee tea"}},
		bson.D{{"_id", "high"}, {"body", "coffee coffee"}},
	})
	require.NoError(t, err)
	meta := bson.D{{"$meta", "textScore"}}
	match := bson.D{{"$match", bson.D{{"$text", bson.D{{"$search", "coffee"}}}}}}
	sort := bson.D{{"$sort", bson.D{{"score", meta}}}}
	project := bson.D{{"$project", bson.D{{"_id", 1}, {"score", meta}}}}
	set := bson.D{{"$set", bson.D{{"score", meta}}}}
	for _, pipeline := range []mongo.Pipeline{
		{match, sort, set},
		{match, project, sort},
	} {
		cursor, err := collection.Aggregate(ctx, pipeline, options.Aggregate().SetBatchSize(1))
		require.NoError(t, err)
		var docs []struct {
			ID    string `bson:"_id"`
			Score float64
		}
		require.NoError(t, cursor.All(ctx, &docs))
		require.Len(t, docs, 2)
		require.Equal(t, "high", docs[0].ID)
		require.InDelta(t, 1.5, docs[0].Score, 1e-12)
		require.Equal(t, "low", docs[1].ID)
		require.InDelta(t, 0.75, docs[1].Score, 1e-12)
	}
	_, err = collection.Aggregate(ctx, mongo.Pipeline{set})
	var commandErr mongo.CommandError
	require.ErrorAs(t, err, &commandErr)
	require.EqualValues(t, 40218, commandErr.Code)
}

func TestQueryTextUnionScore(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires text index metadata")
	}
	ctx, main := setup.Setup(t)
	branch := main.Database().Collection(main.Name() + "_union")
	t.Cleanup(func() { _ = branch.Drop(ctx) })
	_, err := main.InsertOne(ctx, bson.D{{"_id", "upstream"}})
	require.NoError(t, err)
	_, err = branch.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{"tenant", 1}, {"body", "text"}},
		Options: options.Index().SetDefaultLanguage("none").SetWeights(bson.D{{"body", 4}}),
	})
	require.NoError(t, err)
	_, err = branch.InsertMany(ctx, []any{
		bson.D{{"_id", "match"}, {"tenant", "one"}, {"body", "coffee"}},
		bson.D{{"_id", "wrongTenant"}, {"tenant", "two"}, {"body", "coffee"}},
		bson.D{{"_id", "unindexed"}, {"tenant", "one"}, {"other", "coffee"}},
	})
	require.NoError(t, err)
	pipeline := func(filter bson.D) mongo.Pipeline {
		return mongo.Pipeline{
			bson.D{{"$unionWith", bson.D{{"coll", branch.Name()}, {"pipeline", mongo.Pipeline{
				bson.D{{"$match", filter}},
				bson.D{{"$project", bson.D{{"_id", 1}, {"score", bson.D{{"$meta", "textScore"}}}}}},
			}}}}},
		}
	}
	text := bson.E{Key: "$text", Value: bson.D{{"$search", "coffee"}}}
	cursor, err := main.Aggregate(ctx, pipeline(bson.D{text, {"tenant", "one"}}), options.Aggregate().SetBatchSize(1))
	require.NoError(t, err)
	var docs []struct {
		ID    string `bson:"_id"`
		Score *float64
	}
	require.NoError(t, cursor.All(ctx, &docs))
	require.Len(t, docs, 2)
	require.Equal(t, "upstream", docs[0].ID)
	require.Nil(t, docs[0].Score)
	require.Equal(t, "match", docs[1].ID)
	require.NotNil(t, docs[1].Score)
	require.InDelta(t, 4.4, *docs[1].Score, 1e-12)

	cursor, err = main.Aggregate(ctx, pipeline(bson.D{text}))
	if err == nil {
		err = cursor.All(ctx, &docs)
	}
	var commandErr mongo.CommandError
	require.ErrorAs(t, err, &commandErr)
	require.EqualValues(t, 291, commandErr.Code)
}

func TestQueryTextLookupScore(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires text index metadata")
	}
	ctx, main := setup.Setup(t)
	foreign := main.Database().Collection(main.Name() + "_lookup")
	t.Cleanup(func() { _ = foreign.Drop(ctx) })
	_, err := main.InsertOne(ctx, bson.D{{"_id", "upstream"}})
	require.NoError(t, err)
	_, err = foreign.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{"tenant", 1}, {"body", "text"}},
		Options: options.Index().SetDefaultLanguage("none").SetWeights(bson.D{{"body", 4}}),
	})
	require.NoError(t, err)
	_, err = foreign.InsertMany(ctx, []any{
		bson.D{{"_id", "match"}, {"tenant", "one"}, {"body", "coffee"}},
		bson.D{{"_id", "otherTenant"}, {"tenant", "two"}, {"body", "coffee"}},
		bson.D{{"_id", "unindexed"}, {"tenant", "one"}, {"other", "coffee"}},
	})
	require.NoError(t, err)
	pipeline := func(filter bson.D) mongo.Pipeline {
		return mongo.Pipeline{bson.D{{"$lookup", bson.D{
			{"from", foreign.Name()}, {"as", "hits"}, {"pipeline", mongo.Pipeline{
				bson.D{{"$match", filter}},
				bson.D{{"$project", bson.D{{"_id", 1}, {"score", bson.D{{"$meta", "textScore"}}}}}},
			}},
		}}}}
	}
	text := bson.E{Key: "$text", Value: bson.D{{"$search", "coffee"}}}
	cursor, err := main.Aggregate(ctx, pipeline(bson.D{text, {"tenant", "one"}}))
	require.NoError(t, err)
	var docs []struct {
		Hits []struct {
			ID    string `bson:"_id"`
			Score float64
		}
	}
	require.NoError(t, cursor.All(ctx, &docs))
	require.Len(t, docs, 1)
	require.Len(t, docs[0].Hits, 1)
	require.Equal(t, "match", docs[0].Hits[0].ID)
	require.InDelta(t, 4.4, docs[0].Hits[0].Score, 1e-12)

	cursor, err = main.Aggregate(ctx, pipeline(bson.D{text}))
	if err == nil {
		err = cursor.All(ctx, &docs)
	}
	var commandErr mongo.CommandError
	require.ErrorAs(t, err, &commandErr)
	require.EqualValues(t, 291, commandErr.Code)
}

func TestQueryTextAggregationPosition(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"_id", "sample"}, {"body", "coffee"}})
	require.NoError(t, err)
	match := bson.D{{"$match", bson.D{{"$and", bson.A{bson.D{{"$text", bson.D{{"$search", "coffee"}}}}}}}}}
	for _, test := range []struct {
		name     string
		pipeline mongo.Pipeline
		code     int32
	}{
		{"second", mongo.Pipeline{bson.D{{"$limit", 1}}, match}, 17313},
		{"facet", mongo.Pipeline{bson.D{{"$facet", bson.D{{"hits", mongo.Pipeline{match}}}}}}, 40218},
		{"lookup", mongo.Pipeline{bson.D{{"$lookup", bson.D{
			{"from", collection.Name()}, {"as", "hits"}, {"pipeline", mongo.Pipeline{bson.D{{"$limit", 1}}, match}},
		}}}}, 17313},
		{"union", mongo.Pipeline{bson.D{{"$unionWith", bson.D{
			{"pipeline", mongo.Pipeline{bson.D{{"$documents", bson.A{bson.D{{"body", "coffee"}}}}}, match}},
		}}}}, 17313},
	} {
		t.Run(test.name, func(t *testing.T) {
			cursor, err := collection.Aggregate(ctx, test.pipeline)
			if err == nil {
				var docs []bson.D
				err = cursor.All(ctx, &docs)
			}
			var commandErr mongo.CommandError
			require.ErrorAs(t, err, &commandErr)
			require.Equal(t, test.code, commandErr.Code, "%v", err)

			err = collection.Database().RunCommand(ctx, bson.D{
				{"explain", bson.D{{"aggregate", collection.Name()}, {"pipeline", test.pipeline}, {"cursor", bson.D{}}}},
				{"verbosity", "queryPlanner"},
			}).Err()
			require.ErrorAs(t, err, &commandErr)
			require.Equal(t, test.code, commandErr.Code, "%v", err)
		})
	}
}

func TestQueryTextHiddenIndex(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMySQL(t) && !setup.IsMongoDB(t) && !setup.IsSQLStore(t) && !setup.IsHANA(t) {
		t.Skip("requires text index metadata")
	}
	ctx, collection := setup.Setup(t)
	filter := bson.D{{"$text", bson.D{{"$search", "coffee"}}}}
	_, err := collection.InsertOne(ctx, bson.D{{"_id", "sample"}, {"body", "coffee"}})
	require.NoError(t, err)
	check := func() {
		t.Helper()
		_, err := collection.Find(ctx, filter)
		var commandErr mongo.CommandError
		require.ErrorAs(t, err, &commandErr)
		require.EqualValues(t, 291, commandErr.Code, "%v", err)
		_, err = collection.Aggregate(ctx, mongo.Pipeline{bson.D{{"$match", filter}}})
		require.ErrorAs(t, err, &commandErr)
		require.EqualValues(t, 291, commandErr.Code, "%v", err)
	}
	name, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{"body", "text"}}, Options: options.Index().SetHidden(true),
	})
	require.NoError(t, err)
	check()
	modify := func(hidden bool) bson.M {
		t.Helper()
		var result bson.M
		require.NoError(t, collection.Database().RunCommand(ctx, bson.D{{"collMod", collection.Name()}, {"index", bson.M{"name": name, "hidden": hidden}}}).Decode(&result))
		return result
	}
	reply := modify(false)
	require.Equal(t, true, reply["hidden_old"])
	require.Equal(t, false, reply["hidden_new"])
	require.Equal(t, []string{"sample"}, findTextIDs(t, ctx, collection, filter))
	require.NotContains(t, modify(false), "hidden_old")
	reply = modify(true)
	require.Equal(t, false, reply["hidden_old"])
	require.Equal(t, true, reply["hidden_new"])
	check()
	_, err = collection.Indexes().DropOne(ctx, name)
	require.NoError(t, err)
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"body", "text"}}})
	require.NoError(t, err)
	require.Equal(t, []string{"sample"}, findTextIDs(t, ctx, collection, filter))
}

func TestQueryTextMySQLMetadata(t *testing.T) {
	t.Parallel()
	if !setup.IsMySQL(t) {
		t.Skip("requires MySQL index metadata")
	}
	ctx, collection := setup.Setup(t)
	_, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{"tenant", 1}, {"body", "text"}},
		Options: options.Index().SetDefaultLanguage("none").SetTextVersion(2).
			SetLanguageOverride("locale").SetWeights(bson.D{{"body", 4}}),
	})
	require.NoError(t, err)
	cursor, err := collection.Indexes().List(ctx)
	require.NoError(t, err)
	type indexMetadata struct {
		Weights  map[string]int32
		Language string `bson:"default_language"`
		Override string `bson:"language_override"`
		Version  int32  `bson:"textIndexVersion"`
	}
	var indexes []indexMetadata
	require.NoError(t, cursor.All(ctx, &indexes))
	require.Contains(t, indexes, indexMetadata{map[string]int32{"body": 4}, "none", "locale", 2})

	_, err = collection.InsertMany(ctx, []any{
		bson.D{{"_id", "match"}, {"tenant", "one"}, {"body", "coffee"}},
		bson.D{{"_id", "unindexed"}, {"tenant", "one"}, {"other", "coffee"}},
	})
	require.NoError(t, err)
	filter := bson.D{{"tenant", "one"}, {"$text", bson.D{{"$search", "coffee"}}}}
	require.Equal(t, []string{"match"}, findTextIDs(t, ctx, collection, filter))
	var result struct{ Score float64 }
	err = collection.FindOne(ctx, filter, options.FindOne().
		SetProjection(bson.D{{"score", bson.D{{"$meta", "textScore"}}}})).Decode(&result)
	require.NoError(t, err)
	require.InDelta(t, 4.4, result.Score, 1e-12)
}

func TestQueryTextMissingIndex(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMySQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires text index metadata")
	}
	ctx, collection := setup.Setup(t)
	filter := bson.D{{"$text", bson.D{{"$search", "coffee"}}}}
	missing := collection.Database().Collection(collection.Name() + "_missing")
	check := func(target *mongo.Collection) {
		t.Helper()
		_, err := target.Find(ctx, filter)
		var commandErr mongo.CommandError
		require.ErrorAs(t, err, &commandErr)
		require.EqualValues(t, 27, commandErr.Code)
		_, err = target.Aggregate(ctx, mongo.Pipeline{bson.D{{"$match", filter}}})
		require.ErrorAs(t, err, &commandErr)
		require.EqualValues(t, 27, commandErr.Code)
		for _, command := range []bson.D{
			{{"find", target.Name()}, {"filter", filter}},
			{{"aggregate", target.Name()}, {"pipeline", mongo.Pipeline{bson.D{{"$match", filter}}}}, {"cursor", bson.D{}}},
		} {
			err = target.Database().RunCommand(ctx, bson.D{{"explain", command}, {"verbosity", "queryPlanner"}}).Err()
			require.ErrorAs(t, err, &commandErr)
			require.EqualValues(t, 27, commandErr.Code)
		}
	}
	check(missing)
	_, err := collection.InsertOne(ctx, bson.D{{"_id", "sample"}, {"body", "coffee"}})
	require.NoError(t, err)
	check(collection)
}

func TestQueryTextLogicalRestrictions(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"body", "text"}}})
	require.NoError(t, err)
	search := func(term string) bson.D {
		return bson.D{{"$text", bson.D{{"$search", term}}}}
	}
	for _, test := range []struct {
		name   string
		filter bson.D
	}{
		{"duplicate", bson.D{{"$and", bson.A{search("coffee"), search("tea")}}}},
		{"nor", bson.D{{"$nor", bson.A{search("coffee")}}}},
		{"nestedNor", bson.D{{"$nor", bson.A{bson.D{{"$and", bson.A{search("coffee")}}}}}}},
		{"elemMatch", bson.D{{"pieces", bson.D{{"$elemMatch", search("coffee")}}}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var commandErr mongo.CommandError
			_, err := collection.Find(ctx, test.filter)
			require.ErrorAs(t, err, &commandErr)
			require.EqualValues(t, 2, commandErr.Code, "%v", err)

			_, err = collection.Aggregate(ctx, mongo.Pipeline{bson.D{{"$match", test.filter}}})
			require.ErrorAs(t, err, &commandErr)
			require.EqualValues(t, 2, commandErr.Code, "%v", err)
		})
	}
}

func TestQueryTextIndexHints(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	indexName, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"body", "text"}}})
	require.NoError(t, err)
	filter := bson.D{{"$text", bson.D{{"$search", "coffee"}}}}
	emptyHint := bson.D{{"find", collection.Name()}, {"filter", filter}, {"hint", bson.D{}}}
	require.NoError(t, collection.Database().RunCommand(ctx, emptyHint).Err())

	naturalSort := bson.D{{"find", collection.Name()}, {"filter", filter}, {"sort", bson.D{{"$natural", 1}}}}
	var cmdErr mongo.CommandError
	err = collection.Database().RunCommand(ctx, naturalSort).Err()
	require.ErrorAs(t, err, &cmdErr)
	require.EqualValues(t, 2, cmdErr.Code)

	for _, hint := range []struct {
		name  string
		value any
	}{
		{"textIndex", indexName},
		{"ordinaryIndex", "_id_"},
		{"keyPattern", bson.D{{"_id", 1}}},
		{"natural", bson.D{{"$natural", 1}}},
	} {
		t.Run(hint.name, func(t *testing.T) {
			for _, command := range []bson.D{
				{{"find", collection.Name()}, {"filter", filter}, {"hint", hint.value}},
				{{"aggregate", collection.Name()}, {"pipeline", mongo.Pipeline{bson.D{{"$match", filter}}}}, {"cursor", bson.D{}}, {"hint", hint.value}},
				{{"count", collection.Name()}, {"query", filter}, {"hint", hint.value}},
			} {
				var cmdErr mongo.CommandError
				err := collection.Database().RunCommand(ctx, command).Err()
				require.ErrorAs(t, err, &cmdErr)
				require.EqualValues(t, 2, cmdErr.Code, "%s: %v", command[0].Key, err)
				err = collection.Database().RunCommand(ctx, bson.D{{"explain", command}, {"verbosity", "queryPlanner"}}).Err()
				require.ErrorAs(t, err, &cmdErr)
				require.EqualValues(t, 2, cmdErr.Code, "explain %s: %v", command[0].Key, err)
			}
		})
	}
}

func TestQueryTextIndexConflicts(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMySQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires text index metadata")
	}
	ctx, collection := setup.Setup(t)
	body := mongo.IndexModel{Keys: bson.D{{"body", "text"}}, Options: options.Index().SetName("body_text")}
	title := mongo.IndexModel{Keys: bson.D{{"title", "text"}}, Options: options.Index().SetName("title_text")}
	var commandErr mongo.CommandError
	_, err := collection.Indexes().CreateMany(ctx, []mongo.IndexModel{body, title})
	require.ErrorAs(t, err, &commandErr)
	require.EqualValues(t, 85, commandErr.Code, "%v", err)

	_, err = collection.Indexes().CreateOne(ctx, body)
	require.NoError(t, err)
	equivalent := body
	equivalent.Options = options.Index().SetName("body_text").SetDefaultLanguage("english").
		SetLanguageOverride("language").SetTextVersion(3).SetWeights(bson.D{{"body", 1}})
	_, err = collection.Indexes().CreateOne(ctx, equivalent)
	require.NoError(t, err)
	_, err = collection.Indexes().CreateOne(ctx, title)
	require.ErrorAs(t, err, &commandErr)
	require.EqualValues(t, 85, commandErr.Code, "%v", err)

	compound := mongo.IndexModel{Keys: bson.D{{"tenant", 1}, {"body", "text"}}}
	_, err = collection.Indexes().CreateOne(ctx, compound)
	require.ErrorAs(t, err, &commandErr)
	require.EqualValues(t, 67, commandErr.Code, "%v", err)

	weighted := body
	weighted.Options = options.Index().SetName("body_text").SetWeights(bson.D{{"body", 5}})
	_, err = collection.Indexes().CreateOne(ctx, weighted)
	require.ErrorAs(t, err, &commandErr)
	require.EqualValues(t, 85, commandErr.Code, "%v", err)
}

func TestQueryTextIndexOptionsValidation(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	for _, test := range []struct {
		name string
		keys bson.D
		opts *options.IndexOptions
	}{
		{"zeroWeight", nil, options.Index().SetWeights(bson.D{{"body", 0}})},
		{"negativeWeight", nil, options.Index().SetWeights(bson.D{{"body", -1}})},
		{"largeWeight", nil, options.Index().SetWeights(bson.D{{"body", 100000}})},
		{"overflowWeight", nil, options.Index().SetWeights(bson.D{{"body", int64(4294967297)}})},
		{"invalidVersion", nil, options.Index().SetTextVersion(4)},
		{"zeroVersion", nil, options.Index().SetTextVersion(0)},
		{"invalidLanguage", nil, options.Index().SetDefaultLanguage("unrecognized")},
		{"emptyOverride", nil, options.Index().SetLanguageOverride("")},
		{"dottedOverride", nil, options.Index().SetLanguageOverride("locale.tag")},
		{"dollarOverride", nil, options.Index().SetLanguageOverride("$locale")},
		{"emptyWeightPath", nil, options.Index().SetWeights(bson.D{{"", 1}})},
		{"emptyWeightComponent", nil, options.Index().SetWeights(bson.D{{"details..title", 1}})},
		{"dollarWeightComponent", nil, options.Index().SetWeights(bson.D{{"details.$title", 1}})},
		{"splitTextFields", bson.D{{"body", "text"}, {"tenant", 1}, {"title", "text"}}, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			keys := test.keys
			if keys == nil {
				keys = bson.D{{"body", "text"}}
			}
			_, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: keys, Options: test.opts})
			var commandErr mongo.CommandError
			require.ErrorAs(t, err, &commandErr)
			require.EqualValues(t, 67, commandErr.Code, "%v", err)
		})
	}
	t.Run("legacyOptions", func(t *testing.T) {
		_, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{
			Keys: bson.D{{"body", "text"}, {"tenant", 1}, {"title", "text"}},
			Options: options.Index().SetTextVersion(1).SetDefaultLanguage("unrecognized").SetLanguageOverride("locale.tag").
				SetWeights(bson.D{{"body", 99999}}),
		})
		require.NoError(t, err)
	})
}

func TestQueryTextWeightOnlyFields(t *testing.T) {
	t.Parallel()
	ctx, base := setup.Setup(t)
	for _, test := range []struct {
		name    string
		version int32
	}{{"v1", 1}, {"v2", 2}, {"v3", 3}} {
		t.Run(test.name, func(t *testing.T) {
			collection := base.Database().Collection(base.Name() + "_" + test.name)
			_, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{
				Keys: bson.D{{"body", "text"}},
				Options: options.Index().SetTextVersion(test.version).SetDefaultLanguage("none").
					SetWeights(bson.D{{"details.title", 4}}),
			})
			require.NoError(t, err)
			indexes, err := collection.Indexes().List(ctx)
			require.NoError(t, err)
			var specs []struct {
				Weights map[string]int32
			}
			require.NoError(t, indexes.All(ctx, &specs))
			require.Contains(t, specs, struct{ Weights map[string]int32 }{map[string]int32{"body": 1, "details.title": 4}})

			_, err = collection.InsertMany(ctx, []any{
				bson.D{{"_id", "weighted"}, {"details", bson.D{{"title", "coffee"}}}},
				bson.D{{"_id", "ordinary"}, {"body", "coffee"}},
				bson.D{{"_id", "excluded"}, {"details", bson.D{{"other", "coffee"}}}},
			})
			require.NoError(t, err)
			filter := bson.D{{"$text", bson.D{{"$search", "coffee"}}}}
			require.Equal(t, []string{"ordinary", "weighted"}, findTextIDs(t, ctx, collection, filter))
			var result struct{ Score float64 }
			err = collection.FindOne(ctx, append(filter, bson.E{Key: "_id", Value: "weighted"}),
				options.FindOne().SetProjection(bson.D{{"score", bson.D{{"$meta", "textScore"}}}})).Decode(&result)
			require.NoError(t, err)
			require.InDelta(t, 4.4, result.Score, 1e-12)
		})
	}
}

func TestQueryTextWildcardFromWeights(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{"body", "text"}},
		Options: options.Index().SetDefaultLanguage("none").SetWeights(bson.D{{"$**", 1}}),
	})
	require.NoError(t, err)
	_, err = collection.InsertOne(ctx, bson.D{{"_id", "sample"}, {"nested", bson.D{{"other", "coffee"}}}})
	require.NoError(t, err)
	filter := bson.D{{"$text", bson.D{{"$search", "coffee"}}}}
	require.Equal(t, []string{"sample"}, findTextIDs(t, ctx, collection, filter))
}

func TestQueryTextDocumentLanguageValidation(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMySQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires text index metadata")
	}
	ctx, main := setup.Setup(t)
	for _, test := range []struct {
		name  string
		value any
		code  int32
	}{
		{"type", 123, 17261},
		{"unknown", "unrecognized", 17262},
	} {
		t.Run(test.name, func(t *testing.T) {
			collection := main.Database().Collection(main.Name() + "_" + test.name)
			model := mongo.IndexModel{
				Keys: bson.D{{"body", "text"}}, Options: options.Index().SetLanguageOverride("locale"),
			}
			bad := bson.D{{"_id", "sample"}, {"locale", test.value}}
			_, err := collection.InsertOne(ctx, bad)
			require.NoError(t, err)
			_, err = collection.Indexes().CreateOne(ctx, model)
			var commandErr mongo.CommandError
			require.ErrorAs(t, err, &commandErr)
			require.Equal(t, test.code, commandErr.Code, "%v", err)

			_, err = collection.UpdateOne(ctx, bson.D{{"_id", "sample"}}, bson.D{{"$set", bson.D{{"locale", "none"}}}})
			require.NoError(t, err)
			_, err = collection.Indexes().CreateOne(ctx, model)
			require.NoError(t, err)
			_, err = collection.InsertOne(ctx, bson.D{{"_id", "bad"}, {"locale", test.value}})
			var writeErr mongo.WriteException
			require.ErrorAs(t, err, &writeErr)
			require.Len(t, writeErr.WriteErrors, 1)
			require.EqualValues(t, test.code, writeErr.WriteErrors[0].Code)

			_, err = collection.UpdateOne(ctx, bson.D{{"_id", "sample"}}, bson.D{{"$set", bson.D{{"locale", test.value}}}})
			require.ErrorAs(t, err, &writeErr)
			require.Len(t, writeErr.WriteErrors, 1)
			require.EqualValues(t, test.code, writeErr.WriteErrors[0].Code)
			var saved struct{ Locale string }
			require.NoError(t, collection.FindOne(ctx, bson.D{{"_id", "sample"}}).Decode(&saved))
			require.Equal(t, "none", saved.Locale)
		})
	}
}

func TestQueryTextNestedDocumentLanguageValidation(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires text and partial index metadata")
	}
	ctx, collection := setup.Setup(t)
	_, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{"article.body", "text"}},
		Options: options.Index().SetLanguageOverride("locale").
			SetPartialFilterExpression(bson.D{{"active", true}}),
	})
	require.NoError(t, err)
	bad := bson.D{{"body", "coffee"}, {"locale", "unsupported"}}
	_, err = collection.InsertOne(ctx, bson.D{{"active", false}, {"article", bad}})
	require.NoError(t, err)
	_, err = collection.InsertOne(ctx, bson.D{{"active", true}, {"other", bad}})
	require.NoError(t, err)
	_, err = collection.InsertOne(ctx, bson.D{{"active", true}, {"article", bson.A{bad}}})
	var writeErr mongo.WriteException
	require.ErrorAs(t, err, &writeErr)
	require.Len(t, writeErr.WriteErrors, 1)
	require.EqualValues(t, 17262, writeErr.WriteErrors[0].Code)
}

func TestQueryTextPartialIndexEligibility(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires text and partial index metadata")
	}
	ctx, collection := setup.Setup(t)
	_, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{"body", "text"}},
		Options: options.Index().SetPartialFilterExpression(bson.D{{"priority", bson.D{{"$gte", 2}}}}),
	})
	require.NoError(t, err)
	_, err = collection.InsertMany(ctx, []any{
		bson.D{{"_id", "included"}, {"body", "coffee"}, {"priority", 3}},
		bson.D{{"_id", "excluded"}, {"body", "coffee"}, {"priority", 1}},
	})
	require.NoError(t, err)
	text := bson.E{Key: "$text", Value: bson.D{{"$search", "coffee"}}}
	require.Equal(t, []string{"included"}, findTextIDs(t, ctx, collection, bson.D{text, {"priority", 3}}))
	require.Equal(t, []string{"included"}, findTextIDs(t, ctx, collection, bson.D{text, {"priority", bson.D{{"$gt", 2}}}}))

	for _, filter := range []bson.D{
		{text},
		{text, {"priority", bson.D{{"$gte", 1}}}},
	} {
		for _, command := range []bson.D{
			{{"find", collection.Name()}, {"filter", filter}},
			{{"count", collection.Name()}, {"query", filter}},
			{{"aggregate", collection.Name()}, {"pipeline", mongo.Pipeline{bson.D{{"$match", filter}}}}, {"cursor", bson.D{}}},
		} {
			var commandErr mongo.CommandError
			err := collection.Database().RunCommand(ctx, command).Err()
			require.ErrorAs(t, err, &commandErr)
			require.EqualValues(t, 291, commandErr.Code, "%v", err)
			err = collection.Database().RunCommand(ctx, bson.D{{"explain", command}, {"verbosity", "queryPlanner"}}).Err()
			require.ErrorAs(t, err, &commandErr)
			require.EqualValues(t, 291, commandErr.Code, "%v", err)
		}
	}
}

func TestBSONEmbeddedNUL(t *testing.T) {
	t.Parallel()
	if !setup.IsPostgreSQL(t) && !setup.IsSQLite(t) && !setup.IsMongoDB(t) {
		t.Skip("requires embedded NUL support")
	}
	ctx, c := setup.Setup(t)
	const value = "a\x00é\x00z"
	const literal = `a\u0000é\u0000z`
	doc := bson.D{{"_id", value}, {"s", value}, {"escaped", literal}, {"array", bson.A{value, bson.D{{"inner", value}}}}, {"nested", bson.D{{"items", bson.A{value}}}}, {"symbol", primitive.Symbol(value)}, {"code", primitive.JavaScript(value)}, {"scoped", primitive.CodeWithScope{Code: primitive.JavaScript(value), Scope: bson.D{{"v", value}}}}, {"pointer", primitive.DBPointer{DB: value}}, {"ordinary", bson.D{{"nul", "610062"}}}}
	_, err := c.InsertOne(ctx, doc)
	require.NoError(t, err)
	_, err = c.InsertOne(ctx, bson.D{{"_id", literal}, {"s", literal}})
	require.NoError(t, err)
	for _, filter := range []bson.D{
		{{"_id", value}}, {{"s", value}}, {{"array", value}}, {{"array", bson.M{"$in": bson.A{"x", value}}}},
		{{"nested.items", value}}, {{"nested.items", bson.M{"$in": bson.A{value}}}},
		{{"array", bson.M{"$elemMatch": bson.M{"inner": value}}}}, {{"symbol", value}},
	} {
		var got bson.D
		require.NoError(t, c.FindOne(ctx, filter).Decode(&got), filter)
		require.Equal(t, doc, got, filter)
	}
	_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"s", 1}}})
	require.NoError(t, err)
	cursor, err := c.Find(ctx, bson.D{}, options.Find().SetHint(bson.D{{"s", 1}}).SetMin(bson.D{{"s", "a"}}).SetMax(bson.D{{"s", "a!"}}))
	require.NoError(t, err)
	var rows []bson.D
	require.NoError(t, cursor.All(ctx, &rows))
	require.Equal(t, []bson.D{doc}, rows)
	_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"s", "hashed"}}})
	require.NoError(t, err)
	require.NoError(t, c.FindOne(ctx, bson.M{"s": value}, options.FindOne().SetHint(bson.D{{"s", "hashed"}})).Err())
	result, err := c.UpdateOne(ctx, bson.M{"_id": value}, bson.M{"$set": bson.M{"s": "\x00new"}})
	require.NoError(t, err)
	require.EqualValues(t, 1, result.ModifiedCount)
	require.NoError(t, c.FindOne(ctx, bson.M{"s": "\x00new"}).Err())
	deleted, err := c.DeleteOne(ctx, bson.M{"_id": value})
	require.NoError(t, err)
	require.EqualValues(t, 1, deleted.DeletedCount)
	require.NoError(t, c.FindOne(ctx, bson.M{"_id": literal}).Err())
}
