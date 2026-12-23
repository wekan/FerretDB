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
	"maps"
	"slices"
	"strings"
	"unicode"

	"github.com/FerretDB/FerretDB/internal/types"
)

// ValidateTextIndex checks the same options used when binding a saved definition.
func ValidateTextIndex(def *types.Document) error { return new(textSearch).bindTextIndex(def) }

type analyzerPair struct{ field, query *textAnalyzer }
type searchMapping struct {
	kind      string
	dynamic   bool
	analyzers analyzerPair
	fields    map[string]map[string]*searchMapping
	multi     map[string]analyzerPair
}

func (registry analyzerRegistry) readAnalyzers(def *types.Document, defaults analyzerPair) (analyzerPair, error) {
	for _, key := range []string{"analyzer", "searchAnalyzer"} {
		if !def.Has(key) {
			continue
		}
		raw, _ := def.Get(key)
		name, _ := raw.(string)
		analyzer, ok := registry[name]
		if !ok {
			return analyzerPair{}, searchError("Unknown analyzer: " + name)
		}
		if key == "analyzer" {
			defaults.field = analyzer
			defaults.query = analyzer
		} else {
			defaults.query = analyzer
		}
	}
	return defaults, nil
}

func (registry analyzerRegistry) parseMapping(spec *types.Document, defaults analyzerPair, root bool) (*searchMapping, error) {
	m := &searchMapping{kind: "document", analyzers: defaults}
	if !root {
		raw, _ := spec.Get("type")
		m.kind, _ = raw.(string)
		switch m.kind {
		case "document", "string", "token", "number", "boolean", "date", "objectId":
		default:
			return nil, searchError("Unsupported search field type")
		}
	}
	for _, key := range spec.Keys() {
		raw, _ := spec.Get(key)
		switch {
		case !root && key == "type":
		case m.kind == "string" && (key == "analyzer" || key == "searchAnalyzer"):
		case m.kind == "string" && key == "indexOptions":
			if raw != "positions" && raw != "offsets" {
				return nil, searchError("Local string indexes require positions or offsets")
			}
		case m.kind == "string" && key == "multi":
			variants, ok := raw.(*types.Document)
			if !ok || variants.Len() == 0 {
				return nil, searchError("multi requires named string mappings")
			}
			m.multi = make(map[string]analyzerPair, variants.Len())
			for _, name := range variants.Keys() {
				value, _ := variants.Get(name)
				alternative, ok := value.(*types.Document)
				if !ok || name == "" || alternative.Has("multi") {
					return nil, searchError("Invalid multi analyzer: " + name)
				}
				variant, err := registry.parseMapping(alternative, defaults, false)
				if err != nil {
					return nil, err
				}
				if variant.kind != "string" {
					return nil, searchError("multi requires string mappings")
				}
				m.multi[name] = variant.analyzers
			}
		case m.kind == "document" && key == "dynamic":
			dynamic, ok := raw.(bool)
			if !ok {
				return nil, searchError("dynamic must be boolean")
			}
			m.dynamic = dynamic
		case m.kind == "document" && key == "fields":
			fields, ok := raw.(*types.Document)
			if !ok {
				return nil, searchError("fields must be an object")
			}
			m.fields = make(map[string]map[string]*searchMapping, fields.Len())
			for _, name := range fields.Keys() {
				value, _ := fields.Get(name)
				if name == "" || strings.Contains(name, ".") || strings.HasPrefix(name, "$") {
					return nil, searchError("Invalid search field: " + name)
				}
				nested, err := registry.parseFieldMappings(value, defaults)
				if err != nil {
					return nil, err
				}
				m.fields[name] = nested
			}
		default:
			return nil, searchError("Invalid search mapping option: " + key)
		}
	}
	if m.kind == "document" && !m.dynamic && len(m.fields) == 0 {
		return nil, searchError("Static mappings require fields")
	}
	if m.kind == "string" {
		pair, err := registry.readAnalyzers(spec, defaults)
		if err != nil {
			return nil, err
		}
		m.analyzers = pair
	}
	return m, nil
}

func (registry analyzerRegistry) parseFieldMappings(raw any, defaults analyzerPair) (map[string]*searchMapping, error) {
	byType := map[string]*searchMapping{}
	err := searchValues(raw, func(value any) error {
		spec, ok := value.(*types.Document)
		if !ok {
			return searchError("Expected a field mapping object")
		}
		child, err := registry.parseMapping(spec, defaults, false)
		if err != nil {
			return err
		}
		if byType[child.kind] != nil {
			return searchError("Duplicate field mapping type: " + child.kind)
		}
		byType[child.kind] = child
		return nil
	})
	return byType, err
}

// Resolve intermediate components as documents even when the same field
// also has scalar mappings. Explicit fields override dynamic defaults.
func (m *searchMapping) resolve(path []string, kind, multi string) (analyzerPair, bool) {
	if m == nil {
		return analyzerPair{}, multi == ""
	}
	for i, part := range path {
		variants := m.fields[part]
		if variants == nil {
			return m.analyzers, m.dynamic && multi == ""
		}
		if i < len(path)-1 {
			m = variants["document"]
			if m == nil {
				return analyzerPair{}, false
			}
			continue
		}
		if kind == "" {
			// Explicit null can match any scalar mapping.
			return analyzerPair{}, len(variants) > 1 || variants["document"] == nil
		}
		child := variants[kind]
		if child == nil {
			return analyzerPair{}, false
		}
		if multi != "" {
			pair, ok := child.multi[multi]
			return pair, ok
		}
		return child.analyzers, true
	}
	return analyzerPair{}, false
}

func (s *textSearch) bindTextIndex(def *types.Document) error {
	for _, key := range def.Keys() {
		if key != "synonyms" && key != "analyzers" && key != "mappings" && key != "analyzer" && key != "searchAnalyzer" {
			return searchError("Unknown text index option: " + key)
		}
	}
	registry, err := newAnalyzerRegistry(def)
	if err != nil {
		return err
	}
	if err := s.parseSynonyms(def, registry); err != nil {
		return err
	}
	standard := registry["lucene.standard"]
	defaults, err := registry.readAnalyzers(def, analyzerPair{standard, standard})
	if err != nil {
		return err
	}
	raw, _ := def.Get("mappings")
	spec, ok := raw.(*types.Document)
	if !ok {
		return searchError("Expected text mappings")
	}
	mapping, err := registry.parseMapping(spec, defaults, true)
	if err != nil {
		return err
	}
	if s.operator == "" {
		return nil
	}
	s.mapping = mapping
	s.wildcards = nil
	s.clauses = nil
	s.fuzzy = nil
	s.match, err = s.parseSearchPredicate(s.operator, s.argument)
	return err
}

// Combine paths with the same analyzer pair so all-term queries can
// satisfy different terms in different fields of the same group.
func (stage *textSearch) compileText(spec *textClause, paths []searchPath) (searchPredicate, error) {
	groups := map[analyzerPair]*textClause{}
	var clauses []*textClause
	for _, selected := range paths {
		path := selected.parts
		pair, ok := stage.mapping.resolve(path, "string", selected.multi)
		if !ok {
			continue
		}
		if spec.synonym != "" && stage.mapping != nil {
			a := stage.synonyms[spec.synonym].analyzer
			if a != pair.field || a != pair.query {
				return nil, searchError("Synonym analyzer must match the text field and query analyzers")
			}
		}
		clause := groups[pair]
		if clause == nil {
			clause = &textClause{phrase: spec.phrase, slop: spec.slop, synonym: spec.synonym, terms: map[string]int64{}, queries: spec.queries, analyzer: pair.field, all: spec.all, fuzzy: spec.fuzzy}
			clause.analyzeQuery(pair.query)
			groups[pair] = clause
			clauses = append(clauses, clause)
			stage.clauses = append(stage.clauses, clause)
			if clause.fuzzy != nil {
				stage.fuzzy = append(stage.fuzzy, clause)
			}
		}
		clause.paths = append(clause.paths, path)
	}
	if len(clauses) == 1 {
		return clauses[0].matchText, nil
	}
	return func(doc *types.Document, state *searchState) (float64, bool) {
		var score float64
		matched := false
		for _, clause := range clauses {
			if n, ok := clause.matchText(doc, state); ok {
				score += n
				matched = true
			}
		}
		return score, matched
	}, nil
}

func (s *textClause) analyzeQuery(analyzer *textAnalyzer) {
	clear(s.terms)
	// Both sides can produce several dictionary forms at one position.
	if s.synonym == "" && (s.phrase || analyzer.hasLemmas() || s.analyzer.hasLemmas()) {
		s.compilePositions(analyzer)
		return
	}
	for _, q := range s.queries {
		analyzer.analyze(q, func(term string) { s.terms[term] = 0 })
	}
	s.groups = len(s.terms)
	for i, term := range slices.Sorted(maps.Keys(s.terms)) {
		s.terms[term] = int64(i)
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
