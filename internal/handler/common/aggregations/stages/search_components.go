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
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/text/unicode/norm"

	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// A filter may emit zero or more tokens into the next filter.
type tokenExpansion func(string, func(string))

func includeOriginal(spec *types.Document, key string) (bool, error) {
	if !spec.Has(key) {
		return false, nil
	}
	raw, _ := spec.Get(key)
	if raw != "include" && raw != "omit" {
		return false, searchError("Expected include or omit for " + key)
	}
	return raw == "include", nil
}

func compileGrams(spec *types.Document, filter bool) (tokenExpansion, error) {
	keys := []string{"type", "minGram", "maxGram"}
	if filter {
		keys = append(keys, "termNotInBounds")
	}
	if err := checkAnalyzerKeys(spec, keys...); err != nil {
		return nil, err
	}
	low, err := analyzerLimit(spec, "minGram", 0)
	if err != nil || low == 0 {
		return nil, searchError("Expected positive minGram")
	}
	high, err := analyzerLimit(spec, "maxGram", 0)
	if err != nil || high < low || high > 255 {
		return nil, searchError("Expected minGram <= maxGram <= 255")
	}
	include, err := includeOriginal(spec, "termNotInBounds")
	if err != nil {
		return nil, err
	}
	kind, _ := spec.Get("type")
	return func(value string, emit func(string)) {
		// Slice on rune boundaries without materializing every substring.
		if include {
			n := utf8.RuneCountInString(value)
			if n < low || n > high {
				emit(value)
			}
		}
		for start := range value {
			end := start
			for size := 1; size <= high && end < len(value); size++ {
				_, width := utf8.DecodeRuneInString(value[end:])
				end += width
				if size >= low {
					emit(value[start:end])
				}
			}
			if kind == "edgeGram" {
				break
			}
		}
	}, nil
}

func compileHTMLStrip(spec *types.Document) (func(string) string, error) {
	raw, _ := spec.Get("ignoredTags")
	tags, ok := raw.(*types.Array)
	if !ok || spec.Len() != 2 {
		return nil, searchError("htmlStrip requires ignoredTags")
	}
	keep := map[string]bool{}
	for i := range tags.Len() {
		name, ok := must.NotFail(tags.Get(i)).(string)
		if !ok || name == "" {
			return nil, searchError("Invalid ignored HTML tag")
		}
		keep[strings.ToLower(name)] = true
	}
	return func(value string) string {
		z := html.NewTokenizer(strings.NewReader(value))
		var out strings.Builder
		skip := ""
		for {
			kind := z.Next()
			switch kind {
			case html.ErrorToken:
				return out.String()
			case html.TextToken:
				if skip == "" {
					out.Write(z.Text())
				}
			case html.StartTagToken, html.EndTagToken, html.SelfClosingTagToken:
				raw := z.Raw()
				tag, _ := z.TagName()
				name := string(tag)
				if skip != "" {
					if kind == html.EndTagToken && name == skip {
						skip = ""
					}
					continue
				}
				if keep[name] {
					out.Write(raw)
					continue
				}
				switch name {
				case "script", "style":
					if kind == html.StartTagToken {
						skip = name
					}
					out.WriteByte(' ')
				case "p", "div", "br", "li", "tr", "td", "section", "article", "header", "footer", "h1", "h2", "h3", "h4", "h5", "h6":
					out.WriteByte(' ')
				}
			}
		}
	}, nil
}

var latinFold = strings.NewReplacer("ß", "ss", "ẞ", "SS", "Æ", "AE", "æ", "ae", "Œ", "OE", "œ", "oe", "Ø", "O", "ø", "o", "Ł", "L", "ł", "l", "Đ", "D", "đ", "d", "Ð", "D", "ð", "d", "Þ", "TH", "þ", "th", "ı", "i")

func compileASCIIFolding(spec *types.Document) (tokenExpansion, error) {
	if err := checkAnalyzerKeys(spec, "type", "originalTokens"); err != nil {
		return nil, err
	}
	include, err := includeOriginal(spec, "originalTokens")
	if err != nil {
		return nil, err
	}
	return func(token string, emit func(string)) {
		latin := false
		folded := strings.Map(func(r rune) rune {
			if unicode.Is(unicode.Mn, r) {
				if latin {
					return -1
				}
				return r
			}
			latin = unicode.Is(unicode.Latin, r)
			return r
		}, norm.NFD.String(token))
		folded = latinFold.Replace(norm.NFC.String(folded))
		emit(folded)
		if include && folded != token {
			emit(token)
		}
	}, nil
}
