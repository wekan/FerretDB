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
	"strings"
)

// Match whole tags so an unfinished tag stays searchable and a later
// valid tag can still match. Prefer paired attribute quotes over a bare
// angle bracket. RE2 can fall back to bare text for an unmatched quote.
const searchTagName = `[:_\pL\p{Nl}][-.:_\pL\p{Nl}\pM\p{Nd}\p{Pc}]*`
const searchQuoted = `"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'`
const searchAttribute = `\s+` + searchTagName + `\s*=\s*(?:` + searchQuoted + `)`

var searchMarkup = regexp.MustCompile(`<(?:!--|!\[CDATA\[|![^>]*>|\?[^>]*[/?]>|/?\s*(` + searchTagName + `)(?:` + searchAttribute + `|[^<>])*>)`)

// Within script and style bodies, closing tags in quoted HTML comments
// are literal. Use separate expressions to avoid matching the wrong end.
var searchBodyEnd = map[string]*regexp.Regexp{
	"script": regexp.MustCompile(`(?i)<!--|</\s*script\s*>`),
	"style":  regexp.MustCompile(`(?i)<!--|</\s*style\s*>`),
}
var searchCommentPart = regexp.MustCompile(`-->|` + searchQuoted)

func skipSearchBody(text string, end *regexp.Regexp) (string, string) {
	for {
		loc := end.FindStringIndex(text)
		if loc == nil {
			return "", ""
		}
		match := text[loc[0]:loc[1]]
		text = text[loc[1]:]
		if match != "<!--" {
			return match, text
		}
		for {
			part := searchCommentPart.FindStringIndex(text)
			if part == nil {
				return "", ""
			}
			done := text[part[0]:part[1]] == "-->"
			text = text[part[1]:]
			if done {
				break
			}
		}
	}
}

func stripSearchHTML(value string, keep map[string]bool) string {
	var out strings.Builder
	for {
		loc := searchMarkup.FindStringSubmatchIndex(value)
		if loc == nil {
			writeSearchText(&out, value, true)
			return out.String()
		}
		writeSearchText(&out, value[:loc[0]], false)
		token := value[loc[0]:loc[1]]
		name := ""
		if loc[2] >= 0 {
			name = strings.ToLower(value[loc[2]:loc[3]])
		}
		value = value[loc[1]:]
		switch token {
		case "<!--":
			_, value, _ = strings.Cut(value, "-->")
			continue
		case "<![CDATA[":
			var literal string
			literal, value, _ = strings.Cut(value, "]]>")
			out.WriteString(literal)
			continue
		}
		if name == "" {
			continue
		}
		if end := searchBodyEnd[name]; end != nil && !strings.HasPrefix(token, "</") {
			var closeTag string
			closeTag, value = skipSearchBody(value, end)
			if keep[name] {
				out.WriteString(token)
				out.WriteString(closeTag)
			} else if closeTag != "" {
				out.WriteByte('\n')
			}
			continue
		}
		if keep[name] {
			out.WriteString(token)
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
