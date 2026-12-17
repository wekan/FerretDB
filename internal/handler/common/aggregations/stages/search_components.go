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
	"bytes"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"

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
		z.AllowCDATA(true)
		var out strings.Builder
		skip := ""
		for {
			kind := z.Next()
			// Keep the original text so references follow Lucene's rules
			// and only the final token can omit its last semicolon.
			token := value[:len(z.Raw())]
			value = value[len(token):]
			switch kind {
			case html.ErrorToken:
				return out.String()
			case html.TextToken:
				if skip == "" {
					// CDATA is literal, including entity references.
					if raw, ok := bytes.CutPrefix(z.Raw(), []byte("<![CDATA[")); ok {
						out.Write(bytes.TrimSuffix(raw, []byte("]]>")))
					} else {
						writeSearchText(&out, token, value == "")
					}
				}
			case html.StartTagToken, html.EndTagToken, html.SelfClosingTagToken:
				// TagName lowercases the token buffer in place.
				var raw string
				if len(keep) > 0 {
					raw = string(z.Raw())
				}
				tag, _ := z.TagName()
				name := string(tag)
				if skip != "" {
					if kind == html.EndTagToken && name == skip {
						skip = ""
						if keep[name] {
							out.WriteString(raw)
						} else {
							out.WriteByte('\n')
						}
					}
					continue
				}
				// Lucene consumes the body even when retaining the surrounding tags.
				if kind == html.StartTagToken && (name == "script" || name == "style") {
					skip = name
					if keep[name] {
						out.WriteString(raw)
					}
					continue
				}
				z.NextIsNotRawText()
				if keep[name] {
					out.WriteString(raw)
					continue
				}
				// HTMLStripCharFilter.jflex joins text across inline elements only.
				switch name {
				case "a", "b", "i", "q", "s", "u", "abbr", "acronym", "basefont", "bdo", "big",
					"cite", "code", "dfn", "em", "font", "img", "input", "kbd", "label", "samp",
					"select", "small", "span", "strike", "strong", "sub", "sup", "textarea", "tt", "var":
				default:
					out.WriteByte('\n')
				}
			}
		}
	}, nil
}

func compileASCIIFolding(spec *types.Document) (tokenExpansion, error) {
	if err := checkAnalyzerKeys(spec, "type", "originalTokens"); err != nil {
		return nil, err
	}
	include, err := includeOriginal(spec, "originalTokens")
	if err != nil {
		return nil, err
	}
	return func(token string, emit func(string)) {
		folded := foldASCII(token)
		emit(folded)
		if include && folded != token {
			emit(token)
		}
	}, nil
}
