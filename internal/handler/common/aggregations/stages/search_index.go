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

package stages

import (
	"strings"
	"unicode"

	"github.com/FerretDB/FerretDB/internal/types"
)

// ValidateTextIndex checks the same options used when binding a saved definition.
func ValidateTextIndex(def *types.Document) error { return new(textSearch).bindTextIndex(def) }

func (s *textSearch) bindTextIndex(def *types.Document) error {
	analyzer, query := "lucene.standard", ""
	for _, key := range def.Keys() {
		if key == "mappings" {
			continue
		}
		raw, _ := def.Get(key)
		name, _ := raw.(string)
		switch name {
		case "lucene.standard", "lucene.keyword", "lucene.simple", "lucene.whitespace":
		default:
			return searchError("Unsupported text analyzer for " + key)
		}
		switch key {
		case "analyzer":
			analyzer = name
		case "searchAnalyzer":
			query = name
		default:
			return searchError("Unknown text index option: " + key)
		}
	}
	raw, _ := def.Get("mappings")
	mapping, ok := raw.(*types.Document)
	if !ok || mapping.Len() != 1 {
		return searchError("Expected dynamic text mappings")
	}
	dynamic, _ := mapping.Get("dynamic")
	if dynamic != true {
		return searchError("Local text indexes require mappings.dynamic true")
	}
	if query == "" {
		query = analyzer
	}
	for _, clause := range s.clauses {
		clause.analyzer = analyzer
		clause.analyzeQuery(query)
	}
	return nil
}

func (s *textClause) analyzeQuery(analyzer string) {
	clear(s.terms)
	for _, q := range s.queries {
		analyzeText(analyzer, q, func(term string) { s.terms[term] = term })
	}
}

func analyzeText(analyzer, value string, visit func(string)) int {
	if analyzer == "lucene.keyword" {
		if value == "" {
			return 0
		}
		visit(value)
		return 1
	}
	separator := func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsMark(r) }
	switch analyzer {
	case "lucene.simple":
		separator = func(r rune) bool { return !unicode.IsLetter(r) }
	case "lucene.whitespace":
		separator = unicode.IsSpace
	}
	n := 0
	for token := range strings.FieldsFuncSeq(value, separator) {
		if analyzer != "lucene.whitespace" {
			token = strings.ToLower(token)
		}
		visit(token)
		n++
	}
	return n
}
