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
	"embed"
	"strings"
	"unicode"

	"github.com/blevesearch/snowballstem"
	"github.com/blevesearch/snowballstem/arabic"
	"github.com/blevesearch/snowballstem/danish"
	"github.com/blevesearch/snowballstem/dutch"
	"github.com/blevesearch/snowballstem/english"
	"github.com/blevesearch/snowballstem/finnish"
	"github.com/blevesearch/snowballstem/french"
	"github.com/blevesearch/snowballstem/german"
	"github.com/blevesearch/snowballstem/hungarian"
	"github.com/blevesearch/snowballstem/irish"
	"github.com/blevesearch/snowballstem/italian"
	"github.com/blevesearch/snowballstem/norwegian"
	"github.com/blevesearch/snowballstem/porter"
	"github.com/blevesearch/snowballstem/portuguese"
	"github.com/blevesearch/snowballstem/romanian"
	"github.com/blevesearch/snowballstem/russian"
	"github.com/blevesearch/snowballstem/spanish"
	"github.com/blevesearch/snowballstem/swedish"
	"github.com/blevesearch/snowballstem/turkish"
	"golang.org/x/text/unicode/norm"
)

//go:embed text_stopwords/*.stop text_stopwords/LICENSE-PostgreSQL
var stopWordFiles embed.FS

type textLanguage struct {
	stem                func(*snowballstem.Env) bool
	stops               map[string]bool
	keepBasicApostrophe bool
}

var textLanguages = func() map[string]*textLanguage {
	languages := map[string]*textLanguage{"none": {}}
	for _, spec := range []struct {
		name, code string
		stem       func(*snowballstem.Env) bool
	}{
		{"danish", "da", danish.Stem},
		{"dutch", "nl", dutch.Stem},
		{"english", "en", english.Stem},
		{"finnish", "fi", finnish.Stem},
		{"french", "fr", french.Stem},
		{"german", "de", german.Stem},
		{"hungarian", "hu", hungarian.Stem},
		{"italian", "it", italian.Stem},
		{"norwegian", "nb", norwegian.Stem},
		{"portuguese", "pt", portuguese.Stem},
		{"romanian", "ro", romanian.Stem},
		{"russian", "ru", russian.Stem},
		{"spanish", "es", spanish.Stem},
		{"swedish", "sv", swedish.Stem},
		{"turkish", "tr", turkish.Stem},
	} {
		language := &textLanguage{stem: spec.stem, keepBasicApostrophe: spec.name == "english"}
		if spec.name != "romanian" {
			language.stops = loadStopWords(spec.name)
		}
		languages[spec.name] = language
		languages[spec.code] = language
	}
	return languages
}()

func loadStopWords(name string) map[string]bool {
	raw, err := stopWordFiles.ReadFile("text_stopwords/" + name + ".stop")
	if err != nil {
		panic(err)
	}
	words := make(map[string]bool)
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "#") || strings.HasPrefix(line, "|") {
			continue
		}
		for _, word := range strings.Fields(line) {
			words[word] = true
		}
	}
	return words
}

// legacyTextLanguages keeps aliases separate so that they can stem without
// using the full language name's stop-word list.
var legacyTextLanguages = func() map[string]*textLanguage {
	languages := map[string]*textLanguage{
		"none":   textLanguages["none"],
		"porter": {stem: porter.Stem},
	}
	for name, aliases := range map[string]string{
		"danish": "da dan", "dutch": "nl nld dut", "english": "en eng",
		"finnish": "fi fin", "french": "fr fra fre", "german": "de deu ger",
		"hungarian": "hu hun", "italian": "it ita", "norwegian": "no nor",
		"portuguese": "pt por", "romanian": "ro ron rum", "russian": "ru rus",
		"spanish": "es esl spa", "swedish": "sv swe", "turkish": "tr tur",
	} {
		languages[name] = textLanguages[name]
		aliasLanguage := &textLanguage{stem: languages[name].stem}
		for _, alias := range strings.Fields(aliases) {
			languages[alias] = aliasLanguage
		}
	}
	return languages
}()

func (index *TextIndex) lookupLanguage(name string) *textLanguage {
	if index.version == 1 {
		if language := legacyTextLanguages[name]; language != nil {
			return language
		}
		return legacyTextLanguages["none"]
	}
	return lookupTextLanguage(name)
}

// SupportsTextIndexLanguage reports whether this text index version accepts a default language.
func SupportsTextIndexLanguage(name string, version int32) bool {
	return version == 1 || lookupTextLanguage(name) != nil
}

func lookupTextLanguage(name string) *textLanguage {
	return textLanguages[strings.ToLower(name)]
}

type textMatchOptions struct {
	caseSensitive      bool
	diacriticSensitive bool
	basicTokenizer     bool
}

// forIndex preserves accents when the index predates version 3 or when
// legacy document-wide matching is used without index metadata.
func (options textMatchOptions) forIndex(index *TextIndex) textMatchOptions {
	options.basicTokenizer = index != nil && index.version < 3
	if index == nil || options.basicTokenizer {
		options.diacriticSensitive = true
	}
	return options
}

// normalizeDiacritics removes Unicode combining diacritics after stemming.
// Recomposing the remaining characters preserves unrelated decompositions.
func (options textMatchOptions) normalizeDiacritics(value string) string {
	if options.diacriticSensitive {
		return value
	}
	decomposed := norm.NFD.String(value)
	stripped := strings.Map(func(r rune) rune {
		if unicode.IsMark(r) && unicode.Is(unicode.Diacritic, r) {
			return -1
		}
		return r
	}, decomposed)
	return norm.NFC.String(stripped)
}

// basicTextSeparator is the ASCII word boundary used by text indexes 1 and 2.
func basicTextSeparator(r rune, keepApostrophe bool) bool {
	if r == '\'' {
		return !keepApostrophe
	}
	return strings.ContainsRune(" \t\n\v\f\r~`!@#$%^&*()-=+[]{}|\\;:\"<>,./?", r)
}

// foldCase applies the case folding used by this text index version.
func (options textMatchOptions) foldCase(value string) string {
	if !options.basicTokenizer {
		return strings.ToLower(value)
	}
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, value)
}

// terms normalizes words using the declared language. It preserves the
// original spelling for case-sensitive matching.
func (language *textLanguage) terms(value string, options textMatchOptions) []string {
	var env *snowballstem.Env
	var terms []string
	for _, word := range strings.FieldsFunc(value, func(r rune) bool {
		if options.basicTokenizer {
			return basicTextSeparator(r, language.keepBasicApostrophe)
		}
		return isTextWordSeparator(r) && !unicode.IsMark(r) && r != '\''
	}) {
		if !options.basicTokenizer {
			word = strings.Trim(word, "'")
			if word == "" {
				continue
			}
		}
		folded := options.foldCase(word)
		if language.stops[folded] {
			continue
		}
		if !options.caseSensitive {
			word = folded
		}
		if language.stem != nil {
			if env == nil {
				env = snowballstem.NewEnv(word)
			} else {
				env.SetCurrent(word)
			}
			language.stem(env)
			word = env.Current()
		}
		word = options.normalizeDiacritics(word)
		if word != "" {
			terms = append(terms, word)
		}
	}
	return terms
}

// SearchStemmer resolves a MongoDB Search token filter without applying
// case folding or stop words. Each call owns its mutable Snowball state.
func SearchStemmer(name string) func(string) string {
	var stem func(*snowballstem.Env) bool
	switch name {
	case "armenian":
		return stemArmenian
	case "basque":
		return stemBasque
	case "catalan":
		return stemCatalan
	case "lithuanian":
		return stemLithuanian
	case "arabic":
		stem = arabic.Stem
	case "irish":
		stem = irish.Stem
	case "porter":
		stem = porter.Stem
	default:
		language := textLanguages[name]
		if len(name) <= 2 || language == nil || language.stem == nil {
			return nil
		}
		stem = language.stem
	}
	return func(token string) string {
		env := snowballstem.NewEnv(token)
		stem(env)
		return env.Current()
	}
}

// SearchLanguageFilters returns named analyzers for the full language names.
// Short aliases and legacy $text behavior remain private to text indexes.
func SearchLanguageFilters() map[string]func(string) string {
	filters := map[string]func(string) string{}
	for name, language := range textLanguages {
		if len(name) <= 2 || language.stem == nil {
			continue
		}
		stem := SearchStemmer(name)
		stops := language.stops
		if name == "romanian" {
			// Lucene stopwords apply only to the named search analyzer.
			stops = loadStopWords(name)
		}
		filters[name] = func(token string) string {
			if name == "turkish" {
				token = strings.ToLowerSpecial(unicode.TurkishCase, token)
			} else {
				token = strings.ToLower(token)
			}
			if stops[token] {
				return ""
			}
			if name == "romanian" {
				// The bundled Snowball stemmer recognizes cedilla suffixes.
				// Return modern comma-below spellings for both forms.
				return romanianModern.Replace(stem(romanianLegacy.Replace(token)))
			}
			return stem(token)
		}
	}
	filters["arabic"] = arabicSearchFilter()
	filters["persian"] = persianSearchFilter()
	filters["brazilian"] = lightSearchFilter("brazilian", stemBrazilian)
	filters["irish"] = irishSearchFilter()
	filters["greek"] = greekSearchFilter()
	filters["galician"] = lightSearchFilter("galician", stemGalician)
	filters["sorani"] = soraniSearchFilter()
	filters["latvian"] = lightSearchFilter("latvian", stemLatvian)
	filters["indonesian"] = lightSearchFilter("indonesian", stemIndonesian)
	filters["bulgarian"] = lightSearchFilter("bulgarian", stemBulgarian)
	filters["czech"] = lightSearchFilter("czech", stemCzech)
	filters["bengali"] = indicSearchFilter("bengali", normalizeBengali, bengaliEndings)
	filters["hindi"] = indicSearchFilter("hindi", normalizeHindi, hindiEndings)
	for _, name := range []string{"armenian", "basque", "catalan", "lithuanian"} {
		stops := loadStopWords(name)
		stem := SearchStemmer(name)
		filters[name] = func(token string) string {
			if name == "catalan" {
				token = stripElision(strings.Trim(token, "'’·"), "dDlLmMnNsStT")
			}
			token = strings.ToLower(token)
			if stops[token] {
				return ""
			}
			return stem(token)
		}
	}
	return filters
}

var (
	romanianLegacy = strings.NewReplacer("ș", "ş", "ț", "ţ")
	romanianModern = strings.NewReplacer("ş", "ș", "ţ", "ț")
)
