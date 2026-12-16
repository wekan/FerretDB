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

package common

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// TextIndex describes the searchable fields of a collection text index.
type TextIndex struct {
	weights          map[string]int32
	prefixes         map[string]bool
	wildcard         bool
	languageOverride string
	defaultLanguage  *textLanguage
	version          int32
}

type textIndexContextKey struct{}

// LoadTextIndex snapshots index fields and weights only when filter uses $text.
func LoadTextIndex(ctx context.Context, coll backends.Collection, filter *types.Document) (*TextIndex, error) {
	if coll == nil {
		return nil, nil
	}
	return LoadTextIndexWithLister(ctx, filter, func(ctx context.Context) (*backends.ListIndexesResult, error) {
		list, err := coll.ListIndexes(ctx, new(backends.ListIndexesParams))
		if backends.ErrorCodeIs(err, backends.ErrorCodeCollectionDoesNotExist, backends.ErrorCodeDatabaseDoesNotExist) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return list, nil
	})
}

// LoadTextIndexWithLister reads indexes lazily when the filter contains a text search.
func LoadTextIndexWithLister(ctx context.Context, filter *types.Document, list func(context.Context) (*backends.ListIndexesResult, error)) (*TextIndex, error) {
	text := textFilterDoc(filter)
	if text == nil {
		return nil, nil
	}
	if _, _, err := parseTextFilter(text, handlererrors.ErrBadValue); err != nil {
		return nil, err
	}
	result, err := list(ctx)
	if err != nil {
		return nil, err
	}
	if result == nil {
		return nil, missingTextIndex()
	}
	var hiddenTextIndex bool
	for _, spec := range result.Indexes {
		if spec.Hidden {
			for _, key := range spec.Key {
				hiddenTextIndex = hiddenTextIndex || key.Text
			}
			continue
		}

		var leadingFields []string
		seenText := false
		for _, key := range spec.Key {
			if !key.Text {
				if !seenText {
					leadingFields = append(leadingFields, key.Field)
				}
				continue
			}
			seenText = true
		}
		if seenText {
			for _, field := range leadingFields {
				if !hasTextPrefixEquality(filter, field) {
					return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrNoQueryExecutionPlans,
						"text search requires an equality predicate on the index prefix field "+field)
				}
			}

			if spec.PartialFilterExpression != nil {
				implies, err := FilterImplies(filter, spec.PartialFilterExpression)
				if err != nil {
					return nil, err
				}
				if !implies {
					return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrNoQueryExecutionPlans,
						"text search filter must imply the partial text index filter")
				}
			}

			return newTextIndex(spec), nil
		}
	}
	if hiddenTextIndex {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrNoQueryExecutionPlans,
			"text search requires a visible text index")
	}
	if result.TextIndexMetadata {
		return nil, missingTextIndex()
	}
	return nil, nil
}

func newTextIndex(spec backends.IndexInfo) *TextIndex {
	index := &TextIndex{
		weights: make(map[string]int32), prefixes: make(map[string]bool), languageOverride: "language",
		defaultLanguage: textLanguages["english"], version: 3,
	}
	if spec.TextOptions != nil && spec.TextOptions.LanguageOverride != "" {
		index.languageOverride = spec.TextOptions.LanguageOverride
	}
	if spec.TextOptions != nil && spec.TextOptions.TextIndexVersion != 0 {
		index.version = spec.TextOptions.TextIndexVersion
	}
	if spec.TextOptions != nil && spec.TextOptions.DefaultLanguage != "" {
		index.defaultLanguage = index.lookupLanguage(spec.TextOptions.DefaultLanguage)
		if index.defaultLanguage == nil {
			// Old catalogs could store an unrecognized language name.
			index.defaultLanguage = textLanguages["none"]
		}
	}
	for field, weight := range spec.TextIndexWeights() {
		if field == "$**" {
			index.wildcard = true
			continue
		}
		index.weights[field] = max(weight, 1)
		for i, r := range field {
			if r == '.' {
				index.prefixes[field[:i]] = true
			}
		}
	}
	return index
}

// hasTextPrefixEquality finds a point predicate guaranteed by the filter.
func hasTextPrefixEquality(filter *types.Document, field string) bool {
	if value, err := filter.Get(field); err == nil {
		switch value := value.(type) {
		case types.Regex:
			// A top-level regex is a pattern predicate.
		case *types.Document:
			keys := value.Keys()
			if len(keys) == 0 || !strings.HasPrefix(keys[0], "$") || value.Has("$eq") {
				return true
			}
			operand, _ := value.Get("$in")
			if list, ok := operand.(*types.Array); ok && list.Len() == 1 {
				if _, regex := must.NotFail(list.Get(0)).(types.Regex); !regex {
					return true
				}
			}
		default:
			return true
		}
	}

	operand, _ := filter.Get("$and")
	if clauses, ok := operand.(*types.Array); ok {
		for i := range clauses.Len() {
			if clause, ok := must.NotFail(clauses.Get(i)).(*types.Document); ok && hasTextPrefixEquality(clause, field) {
				return true
			}
		}
	}
	return false
}

func missingTextIndex() error {
	return handlererrors.NewCommandErrorMsg(handlererrors.ErrIndexNotFound, "text index required for $text query")
}

// WithTextIndex binds search fields to a document matching or scoring operation.
func WithTextIndex(ctx context.Context, index *TextIndex) context.Context {
	if index == nil {
		return ctx
	}
	return context.WithValue(ctx, textIndexContextKey{}, index)
}

// BindTextIndex loads the collection's text index for this operation.
func BindTextIndex(ctx context.Context, coll backends.Collection, filter *types.Document) (context.Context, error) {
	index, err := LoadTextIndex(ctx, coll, filter)
	return WithTextIndex(ctx, index), err
}

type weightedText struct {
	original    string
	value       string
	weight      int32
	terms       map[string]int64
	prefixTerms map[string]bool
}

func textIndex(ctx context.Context) *TextIndex {
	index, _ := ctx.Value(textIndexContextKey{}).(*TextIndex)
	return index
}

func searchableText(ctx context.Context, doc *types.Document, options textMatchOptions) []weightedText {
	index := textIndex(ctx)
	var texts []weightedText
	if index == nil {
		collectStrings(doc, &texts)
	} else if index.version == 1 && !index.wildcard {
		language := index.documentLanguage(doc, index.defaultLanguage)
		for _, path := range slices.Sorted(maps.Keys(index.weights)) {
			switch value := legacyTextPath(doc, path); value.(type) {
			case string, *types.Array:
				index.collect(value, path, false, language, options, &texts)
			}
		}
	} else {
		index.collect(doc, "", false, index.defaultLanguage, options, &texts)
	}
	return texts
}

// legacyTextPath gives an exact BSON field name precedence over splitting
// a dotted path. Inside an array only an explicit position can be selected.
func legacyTextPath(value any, path string) any {
	head, tail, nested := strings.Cut(path, ".")
	var child any

	switch value := value.(type) {
	case *types.Document:
		if exact, err := value.Get(path); err == nil {
			return exact
		}
		if nested {
			child, _ = value.Get(head)
		}
	case *types.Array:
		position, err := strconv.Atoi(head)
		if err != nil || strconv.Itoa(position) != head {
			return nil
		}
		child, _ = value.Get(position)
	}

	if nested {
		return legacyTextPath(child, tail)
	}
	return child
}

func (index *TextIndex) documentLanguage(doc *types.Document, fallback *textLanguage) *textLanguage {
	override, _ := doc.Get(index.languageOverride)
	if name, ok := override.(string); ok && name != "" {
		if selected := index.lookupLanguage(name); selected != nil {
			return selected
		}
	}
	return fallback
}

// collect visits the indexed paths. A nil output validates language overrides
// without tokenizing or storing text.
func (index *TextIndex) collect(value any, path string, fromArray bool, language *textLanguage, options textMatchOptions, texts *[]weightedText) handlererrors.ErrorCode {
	weight := index.weights[path]
	switch v := value.(type) {
	case string:
		if texts == nil {
			return 0
		}
		if index.wildcard && index.version == 1 {
			field := path[strings.LastIndexByte(path, '.')+1:]
			weight = index.weights[field]
		}
		if weight != 0 || index.wildcard {
			phraseText, _, _ := strings.Cut(v, "\x00")
			indexText := v
			if index.version >= 2 {
				indexText = phraseText
			}
			terms := make(map[string]int64)
			for _, term := range language.terms(indexText, options) {
				terms[term]++
			}
			var prefixTerms map[string]bool
			if indexText != phraseText {
				prefixTerms = make(map[string]bool)
				for _, term := range language.terms(phraseText, options) {
					prefixTerms[term] = true
				}
			}
			*texts = append(*texts, weightedText{
				original: indexText, value: options.normalizeDiacritics(phraseText),
				weight: max(weight, 1), terms: terms, prefixTerms: prefixTerms,
			})
		}
	case *types.Document:
		if index.version == 1 && !index.wildcard && fromArray {
			return 0
		}
		if path != "" && !index.wildcard && !index.prefixes[path] {
			return 0
		}
		if texts == nil {
			if override, err := v.Get(index.languageOverride); err == nil {
				name, ok := override.(string)
				if !ok {
					return 17261
				}
				if index.lookupLanguage(name) == nil {
					return 17262
				}
			}
		} else if index.version != 1 || path == "" {
			language = index.documentLanguage(v, language)
		}
		for _, field := range v.Keys() {
			if strings.ContainsRune(field, '.') || strings.HasPrefix(field, "$") || (index.wildcard && field == index.languageOverride) {
				continue
			}
			child := field
			if path != "" {
				child = path + "." + field
			}
			if code := index.collect(must.NotFail(v.Get(field)), child, false, language, options, texts); code != 0 {
				return code
			}
		}
	case *types.Array:
		if !index.wildcard && (fromArray || (weight == 0 && !index.prefixes[path])) {
			return 0
		}
		for i := range v.Len() {
			if code := index.collect(must.NotFail(v.Get(i)), path, true, language, options, texts); code != 0 {
				return code
			}
		}
	}
	return 0
}
