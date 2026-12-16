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
	"github.com/blevesearch/snowballstem/danish"
	"github.com/blevesearch/snowballstem/dutch"
	"github.com/blevesearch/snowballstem/english"
	"github.com/blevesearch/snowballstem/finnish"
	"github.com/blevesearch/snowballstem/french"
	"github.com/blevesearch/snowballstem/german"
	"github.com/blevesearch/snowballstem/hungarian"
	"github.com/blevesearch/snowballstem/italian"
	"github.com/blevesearch/snowballstem/norwegian"
	"github.com/blevesearch/snowballstem/portuguese"
	"github.com/blevesearch/snowballstem/romanian"
	"github.com/blevesearch/snowballstem/russian"
	"github.com/blevesearch/snowballstem/spanish"
	"github.com/blevesearch/snowballstem/swedish"
	"github.com/blevesearch/snowballstem/turkish"
)

//go:embed text_stopwords/*.stop text_stopwords/LICENSE-PostgreSQL
var stopWordFiles embed.FS

type textLanguage struct {
	stem  func(*snowballstem.Env) bool
	stops map[string]bool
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
		language := &textLanguage{stem: spec.stem}
		if spec.name != "romanian" {
			raw, err := stopWordFiles.ReadFile("text_stopwords/" + spec.name + ".stop")
			if err != nil {
				panic(err)
			}
			language.stops = make(map[string]bool)
			for _, word := range strings.Fields(string(raw)) {
				language.stops[word] = true
			}
		}
		languages[spec.name] = language
		languages[spec.code] = language
	}
	return languages
}()

func lookupTextLanguage(name string) *textLanguage {
	return textLanguages[strings.ToLower(name)]
}

// terms normalizes words using the declared language. It preserves the
// original spelling for case-sensitive matching.
func (language *textLanguage) terms(value string, caseSensitive bool) []string {
	var env *snowballstem.Env
	var terms []string
	for _, word := range strings.FieldsFunc(value, func(r rune) bool {
		return isTextWordSeparator(r) && !unicode.IsMark(r) && r != '\''
	}) {
		word = strings.Trim(word, "'")
		if word == "" {
			continue
		}
		folded := strings.ToLower(word)
		if language.stops[folded] {
			continue
		}
		if !caseSensitive {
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
		if word != "" {
			terms = append(terms, word)
		}
	}
	return terms
}
