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
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// Each registry belongs to one index. Compile filters once before scanning.
type analyzerRegistry map[string]*textAnalyzer
type tokenFilter func(string) string
type textAnalyzer struct {
	hasGrams   bool
	builtin    string
	characters []func(string) string
	grams      tokenExpansion
	tokenizer  string
	split      *regexp.Regexp
	limit      int
	filters    []tokenExpansion
}

func singleToken(f tokenFilter) tokenExpansion {
	return func(token string, emit func(string)) {
		if out := f(token); out != "" {
			emit(out)
		}
	}
}

var languageAnalyzers = func() analyzerRegistry {
	registry := analyzerRegistry{"lucene.ukrainian": {tokenizer: "ukrainian"}, "lucene.cjk": {tokenizer: "cjk"}, "lucene.thai": {tokenizer: "thai"}}
	for name, filter := range common.SearchLanguageFilters() {
		tokenizer := "standard"
		if name == "hindi" || name == "bengali" {
			tokenizer = "indic"
		} else if name == "sorani" || name == "irish" || name == "catalan" {
			tokenizer = name
		}
		registry["lucene."+name] = &textAnalyzer{tokenizer: tokenizer, limit: 255, filters: []tokenExpansion{singleToken(filter)}}
	}
	return registry
}()

func newAnalyzerRegistry(def *types.Document) (analyzerRegistry, error) {
	registry := analyzerRegistry{}
	for name, a := range languageAnalyzers {
		registry[name] = a
	}
	for _, name := range []string{"lucene.standard", "lucene.keyword", "lucene.simple", "lucene.whitespace"} {
		registry[name] = &textAnalyzer{builtin: name}
	}
	return registry, analyzerObjects(def, "analyzers", func(spec *types.Document) error {
		if err := checkAnalyzerKeys(spec, "name", "charFilters", "tokenizer", "tokenFilters"); err != nil {
			return err
		}
		raw, _ := spec.Get("name")
		name, _ := raw.(string)
		if name == "" || registry[name] != nil || strings.HasPrefix(name, "lucene.") || strings.HasPrefix(name, "mongodb.") || strings.HasPrefix(name, "builtin.") {
			return searchError("Invalid or duplicate analyzer name: " + name)
		}
		analyzer, err := compileAnalyzer(spec)
		if err != nil {
			return err
		}
		registry[name] = analyzer
		return nil
	})
}

func analyzerObjects(spec *types.Document, key string, visit func(*types.Document) error) error {
	if !spec.Has(key) {
		return nil
	}
	raw, _ := spec.Get(key)
	list, ok := raw.(*types.Array)
	if !ok {
		return searchError(key + " requires an array")
	}
	for i := range list.Len() {
		obj, ok := must.NotFail(list.Get(i)).(*types.Document)
		if !ok {
			return searchError(key + " requires objects")
		}
		if err := visit(obj); err != nil {
			return err
		}
	}
	return nil
}

func checkAnalyzerKeys(spec *types.Document, keys ...string) error {
	for _, key := range spec.Keys() {
		if !slices.Contains(keys, key) {
			return searchError("Unsupported analyzer option: " + key)
		}
	}
	return nil
}

func analyzerLimit(spec *types.Document, key string, fallback int) (int, error) {
	if !spec.Has(key) {
		return fallback, nil
	}
	raw, _ := spec.Get(key)
	n, err := handlerparams.GetWholeNumberParam(raw)
	if err != nil || n < 0 || n > 2147483647 {
		return 0, searchError("Invalid analyzer limit: " + key)
	}
	return int(n), nil
}

func compileAnalyzer(spec *types.Document) (*textAnalyzer, error) {
	a := new(textAnalyzer)
	raw, _ := spec.Get("tokenizer")
	tok, ok := raw.(*types.Document)
	if !ok {
		return nil, searchError("Expected tokenizer object")
	}
	kind, _ := tok.Get("type")
	a.tokenizer, _ = kind.(string)
	switch a.tokenizer {
	case "nGram", "edgeGram":
		grams, err := compileGrams(tok, false)
		if err != nil {
			return nil, err
		}
		a.grams = grams
	case "keyword":
		if tok.Len() != 1 {
			return nil, searchError("Unexpected keyword tokenizer option")
		}
	case "standard", "whitespace":
		if err := checkAnalyzerKeys(tok, "type", "maxTokenLength"); err != nil {
			return nil, err
		}
		n, err := analyzerLimit(tok, "maxTokenLength", 255)
		if err != nil || n == 0 {
			return nil, searchError("Expected positive maxTokenLength")
		}
		a.limit = n
	case "regexSplit":
		raw, _ := tok.Get("pattern")
		pattern, _ := raw.(string)
		if tok.Len() != 2 || pattern == "" {
			return nil, searchError("Expected regexSplit pattern")
		}
		re, err := regexp.Compile(pattern)
		if err != nil {
			return nil, searchError("Invalid regexSplit pattern")
		}
		a.split = re
	default:
		return nil, searchError("Unknown tokenizer")
	}
	// Bound the worst-case growth of chained character substitutions.
	growth := 1.0
	err := analyzerObjects(spec, "charFilters", func(filter *types.Document) error {
		kind, _ := filter.Get("type")
		if kind == "htmlStrip" {
			strip, err := compileHTMLStrip(filter)
			if err != nil {
				return err
			}
			a.characters = append(a.characters, strip)
			return nil
		}
		raw, _ := filter.Get("mappings")
		table, ok := raw.(*types.Document)
		if kind != "mapping" || filter.Len() != 2 || !ok || table.Len() == 0 {
			return searchError("Expected mapping character filter")
		}
		keys := append([]string(nil), table.Keys()...)
		slices.SortFunc(keys, func(a, b string) int { return len(b) - len(a) })
		var pairs []string
		ratio := 1.0
		for _, from := range keys {
			raw, _ := table.Get(from)
			to, ok := raw.(string)
			if !ok || from == "" {
				return searchError("Invalid character mapping")
			}
			ratio = max(ratio, float64(len(to))/float64(len(from)))
			pairs = append(pairs, from, to)
		}
		growth *= ratio
		if growth > 16 {
			return searchError("Character mapping expansion exceeds 16x")
		}
		a.characters = append(a.characters, strings.NewReplacer(pairs...).Replace)
		return nil
	})
	if err != nil {
		return nil, err
	}
	hasGrams := a.grams != nil
	err = analyzerObjects(spec, "tokenFilters", func(filter *types.Document) error {
		kind, _ := filter.Get("type")
		var expand tokenExpansion
		switch kind {
		case "nGram", "edgeGram":
			if hasGrams {
				return searchError("Only one gram component per analyzer is supported")
			}
			hasGrams = true
			expand, err = compileGrams(filter, true)
		case "asciiFolding":
			expand, err = compileASCIIFolding(filter)
		default:
			var f tokenFilter
			f, err = compileTokenFilter(filter)
			expand = singleToken(f)
		}
		if err != nil {
			return err
		}
		a.filters = append(a.filters, expand)
		return nil
	})
	a.hasGrams = hasGrams
	return a, err
}

func compileTokenFilter(spec *types.Document) (tokenFilter, error) {
	kind, _ := spec.Get("type")
	switch kind {
	case "snowballStemming":
		raw, _ := spec.Get("stemmerName")
		name, _ := raw.(string)
		stem := common.SearchStemmer(name)
		if spec.Len() != 2 || stem == nil {
			return nil, searchError("Unsupported Snowball stemmer: " + name)
		}
		return stem, nil
	case "porterStemming":
		if spec.Len() == 1 {
			return common.SearchStemmer("porter"), nil
		}
	case "lowercase":
		if spec.Len() == 1 {
			return strings.ToLower, nil
		}
	case "length":
		if err := checkAnalyzerKeys(spec, "type", "min", "max"); err != nil {
			return nil, err
		}
		low, err := analyzerLimit(spec, "min", 0)
		if err != nil {
			return nil, err
		}
		high, err := analyzerLimit(spec, "max", 255)
		if err != nil || high < low {
			return nil, searchError("Invalid token length bounds")
		}
		return func(token string) string {
			n := utf8.RuneCountInString(token)
			if n < low || n > high {
				return ""
			}
			return token
		}, nil
	case "stopword":
		if err := checkAnalyzerKeys(spec, "type", "tokens", "ignoreCase"); err != nil {
			return nil, err
		}
		fold := true
		if spec.Has("ignoreCase") {
			raw, _ := spec.Get("ignoreCase")
			flag, ok := raw.(bool)
			if !ok {
				return nil, searchError("ignoreCase must be boolean")
			}
			fold = flag
		}
		raw, _ := spec.Get("tokens")
		list, ok := raw.(*types.Array)
		if !ok || list.Len() == 0 {
			return nil, searchError("Missing stopword tokens")
		}
		normalize := func(s string) string {
			if fold {
				return strings.ToLower(s)
			}
			return s
		}
		words := map[string]bool{}
		for i := range list.Len() {
			word, ok := must.NotFail(list.Get(i)).(string)
			if !ok || word == "" {
				return nil, searchError("Invalid stopword")
			}
			words[normalize(word)] = true
		}
		return func(token string) string {
			if words[normalize(token)] {
				return ""
			}
			return token
		}, nil
	}
	return nil, searchError("Invalid token filter")
}

func (a *textAnalyzer) hasLemmas() bool {
	return a != nil && a.tokenizer == "ukrainian"
}

func (a *textAnalyzer) analyze(value string, visit func(string)) int {
	return a.positions(value, func(term string, _ int) { visit(term) })
}

// positions preserves gaps left by stopwords and assigns alternatives
// from one input word the same position.
func (a *textAnalyzer) positions(value string, visit func(string, int)) int {
	pos := 0
	sequential := func(term string) { pos++; visit(term, pos) }
	if a == nil {
		return analyzeText("lucene.standard", value, sequential)
	}
	if a.builtin != "" {
		return analyzeText(a.builtin, value, sequential)
	}
	for _, transform := range a.characters {
		value = transform(value)
	}
	count := 0
	emit := func(token string) {
		if token != "" {
			count++
			visit(token, pos)
		}
	}
	for i := len(a.filters) - 1; i >= 0; i-- {
		next, filter := emit, a.filters[i]
		emit = func(token string) {
			if token != "" {
				filter(token, next)
			}
		}
	}
	filtered := emit
	emit = func(token string) { pos++; filtered(token) }
	switch a.tokenizer {
	case "ukrainian":
		common.SearchUkrainian(value, func(term string, index int) { pos = index; filtered(term) })
	case "thai":
		common.SearchThai(value, emit)
	case "cjk":
		common.SearchCJK(value, emit)
	case "nGram", "edgeGram":
		a.grams(value, emit)
	case "keyword":
		emit(value)
	case "regexSplit":
		for _, part := range a.split.Split(value, -1) {
			emit(part)
		}
	default:
		separator := unicode.IsSpace
		if a.tokenizer == "irish" || a.tokenizer == "catalan" {
			separator = func(r rune) bool {
				if a.tokenizer == "catalan" && r == '·' {
					return false
				}
				return r != '\'' && r != '’' && !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsMark(r)
			}
		} else if a.tokenizer == "standard" || a.tokenizer == "indic" || a.tokenizer == "sorani" {
			separator = func(r rune) bool {
				if a.tokenizer == "sorani" && unicode.Is(unicode.Cf, r) {
					return false
				}
				if a.tokenizer == "indic" && (r == '\u200d' || r == '\u200c') {
					return false
				}
				return !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsMark(r)
			}
		}
		for part := range strings.FieldsFuncSeq(value, separator) {
			start, n := 0, 0
			for i := range part {
				if n == a.limit {
					emit(part[start:i])
					start = i
					n = 0
				}
				n++
			}
			emit(part[start:])
		}
	}
	return count
}
