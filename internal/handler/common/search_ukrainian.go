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
	_ "embed"
	"encoding/binary"
	"strings"
	"unicode"
)

//go:embed ukrainian.dict
var ukrainianDictionary []byte

var ukrainianStops = loadStopWords("ukrainian")
var ukrainianNormalize = strings.NewReplacer("’", "'", "‘", "'", "ʼ", "'", "`", "'", "´", "'", "\u0301", "", "\u00ad", "", "ґ", "г", "Ґ", "Г")

// The bundled Morfologik CFSA2 has no node numbers. Its header ends
// with a table of frequent labels. All addresses are relative to arcs.
type ukFSA struct{ labels, arcs []byte }

var ukrainianFSA = func() ukFSA {
	b := ukrainianDictionary
	if string(b[:7]) != "\\fsa\xc6\x00\x07" {
		panic("unsupported Ukrainian dictionary format")
	}
	end := 8 + int(b[7])
	return ukFSA{b[8:end], b[end:]}
}()

const (
	ukNext  = 0x80
	ukLast  = 0x40
	ukFinal = 0x20
)

// A transition has a label, either inline or indexed, and an optional
// variable-length address. An omitted address points past all siblings.
func (f ukFSA) arc(i int) (label byte, target, next int) {
	flags := f.arcs[i]
	next = i + 1
	if id := flags & 31; id != 0 {
		label = f.labels[id]
	} else {
		label = f.arcs[next]
		next++
	}
	if flags&ukNext == 0 {
		address, n := binary.Uvarint(f.arcs[next:])
		target = int(address)
		next += n
	}
	return
}

func (f ukFSA) destination(i, target, next int) int {
	if f.arcs[i]&ukNext == 0 {
		return target
	}
	for f.arcs[i]&ukLast == 0 {
		i = next
		_, _, next = f.arc(i)
	}
	return next
}

func (f ukFSA) step(node int, b byte) int {
	for i := node; ; {
		label, target, next := f.arc(i)
		if label == b {
			return f.destination(i, target, next)
		}
		if f.arcs[i]&ukLast != 0 {
			return 0
		}
		i = next
	}
}

// Entries are word + suffix edit + grammatical tags. Stop at the tag
// separator so multiple grammatical analyses do not duplicate a lemma.
func (f ukFSA) edits(node int, path []byte, visit func([]byte)) {
	for i := node; ; {
		label, target, next := f.arc(i)
		if label == '+' {
			visit(path)
		} else {
			edit := append(path, label)
			if f.arcs[i]&ukFinal != 0 {
				visit(edit)
			}
			if child := f.destination(i, target, next); child != 0 {
				f.edits(child, edit, visit)
			}
		}
		if f.arcs[i]&ukLast != 0 {
			return
		}
		i = next
	}
}

func (f ukFSA) lemmas(token string, emit func(string)) {
	_, target, next := f.arc(0)
	node := f.destination(0, target, next)
	for i := 0; i < len(token) && node != 0; i++ {
		node = f.step(node, token[i])
	}
	if node != 0 {
		node = f.step(node, '+')
	}
	found := false
	if node != 0 {
		f.edits(node, nil, func(edit []byte) {
			if len(edit) == 0 {
				return
			}
			trim := int(edit[0] - 'A')
			if trim == 255 {
				trim = len(token)
			}
			if trim > len(token) {
				return
			}
			emit(token[:len(token)-trim] + string(edit[1:]))
			found = true
		})
	}
	if !found {
		emit(token)
	}
}

// SearchUkrainian normalizes Ukrainian spelling and emits dictionary
// lemmas for both indexed text and search expressions.
func SearchUkrainian(value string, emit func(string, int)) {
	pos := 0
	value = strings.ToLower(ukrainianNormalize.Replace(value))
	for word := range strings.FieldsFuncSeq(value, func(r rune) bool {
		return r != '\'' && !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsMark(r)
	}) {
		word = strings.Trim(word, "'")
		if word == "" {
			continue
		}
		pos++
		if !ukrainianStops[word] {
			ukrainianFSA.lemmas(word, func(lemma string) { emit(lemma, pos) })
		}
	}
}
