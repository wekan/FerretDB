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
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

type synonymSource struct {
	collection string
	analyzer   *textAnalyzer
}

func (s *textSearch) parseSynonyms(def *types.Document, registry analyzerRegistry) error {
	s.synonyms = map[string]synonymSource{}
	return analyzerObjects(def, "synonyms", func(spec *types.Document) error {
		raw, _ := spec.Get("name")
		name, _ := raw.(string)
		raw, _ = spec.Get("analyzer")
		key, _ := raw.(string)
		a := registry[key]
		if spec.Len() != 3 || name == "" || s.synonyms[name].analyzer != nil || a == nil || a.hasGrams {
			return searchError("Invalid synonym name or analyzer")
		}
		raw, _ = spec.Get("source")
		src, ok := raw.(*types.Document)
		if !ok || src.Len() != 1 {
			return searchError("Expected synonym source collection")
		}
		raw, _ = src.Get("collection")
		coll, _ := raw.(string)
		if coll == "" || strings.HasPrefix(coll, "system.") || strings.HasPrefix(coll, backends.ReservedPrefix) {
			return searchError("Invalid synonym source collection")
		}
		s.synonyms[name] = synonymSource{coll, a}
		return nil
	})
}

type synonymNode struct {
	next map[string]*synonymNode
	// Share each group of alternatives across all its input phrases.
	alternatives [][][]string
	terminal     bool
}

func (n *synonymNode) descend(words []string) *synonymNode {
	for _, word := range words {
		if n.next == nil {
			n.next = map[string]*synonymNode{}
		}
		if n.next[word] == nil {
			n.next[word] = new(synonymNode)
		}
		n = n.next[word]
	}
	return n
}

func (src synonymSource) phrases(doc *types.Document, key string) ([][]string, error) {
	raw, _ := doc.Get(key)
	list, ok := raw.(*types.Array)
	if !ok || list.Len() == 0 {
		return nil, searchError("Expected a nonempty synonym " + key + " array")
	}
	var phrases [][]string
	for i := range list.Len() {
		value, _ := must.NotFail(list.Get(i)).(string)
		if strings.TrimSpace(value) == "" {
			return nil, searchError("Invalid synonym phrase")
		}
		var words []string
		src.analyzer.analyze(value, func(word string) { words = append(words, word) })
		if len(words) == 0 {
			return nil, searchError("Synonym phrase has no searchable terms")
		}
		phrases = append(phrases, words)
	}
	return phrases, nil
}

func (s *textSearch) loadSynonyms(ctx context.Context, src synonymSource) (*synonymNode, error) {
	if src.analyzer == nil || s.open == nil {
		return nil, searchError("Unknown synonym mapping")
	}
	it, err := s.open(ctx, src.collection)
	if err != nil {
		return nil, err
	}
	defer it.Close()
	root := new(synonymNode)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		_, doc, err := it.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			return root, nil
		}
		if err != nil {
			return nil, err
		}
		output, err := src.phrases(doc, "synonyms")
		if err != nil {
			return nil, err
		}
		input := output
		kind, _ := doc.Get("mappingType")
		switch kind {
		case "equivalent":
			if doc.Has("input") {
				return nil, searchError("Equivalent synonyms cannot specify input")
			}
		case "explicit":
			input, err = src.phrases(doc, "input")
			if err != nil {
				return nil, err
			}
		default:
			return nil, searchError("Expected explicit or equivalent synonym mappingType")
		}
		for _, phrase := range input {
			node := root.descend(phrase)
			node.alternatives = append(node.alternatives, output)
		}
	}
}

type synonymQuery struct {
	sequences [][]string
	groups    int
	starts    map[string][]synonymMatch
}
type synonymMatch struct {
	group string
	words []string
}

// Resolve the longest input phrase once. Alternative spellings count
// toward the same matchCriteria group and the same BM25 term frequency.
func (root *synonymNode) expand(clause *textClause) *synonymQuery {
	q := &synonymQuery{starts: map[string][]synonymMatch{}}
	ids := map[*synonymNode]string{}
	for _, raw := range clause.queries {
		var words, sequence []string
		clause.analyzer.analyze(raw, func(word string) { words = append(words, word) })
		for len(words) > 0 {
			node := root
			var match *synonymNode
			size := 1
			for i, word := range words {
				node = node.next[word]
				if node == nil {
					break
				}
				if len(node.alternatives) > 0 {
					match = node
					size = i + 1
				}
			}
			if match == nil {
				match = root.descend(words[:1])
			}
			if _, seen := ids[match]; !seen {
				id := strconv.Itoa(q.groups)
				ids[match] = id
				q.groups++
				choices := match.alternatives
				if len(choices) == 0 {
					choices = [][][]string{{words[:1]}}
				}
				seen := new(synonymNode)
				for _, group := range choices {
					for _, phrase := range group {
						leaf := seen.descend(phrase)
						if leaf.terminal {
							continue
						}
						leaf.terminal = true
						first := phrase[0]
						q.starts[first] = append(q.starts[first], synonymMatch{id, phrase})
					}
				}
			}
			sequence = append(sequence, ids[match])
			words = words[size:]
		}
		if clause.phrase && len(sequence) > 0 {
			q.sequences = append(q.sequences, sequence)
		}
	}
	return q
}

func (q *synonymQuery) count(value string, a *textAnalyzer, freq map[string]float64) int {
	var words []string
	a.analyze(value, func(word string) { words = append(words, word) })
	if len(q.sequences) > 0 {
		// Track reachable end positions instead of enumerating the Cartesian
		// product of alternatives for a multi-term phrase.
		ends, next := map[int]bool{}, map[int]bool{}
		for index, sequence := range q.sequences {
			clear(ends)
			for i := range words {
				ends[i] = true
			}
			for _, group := range sequence {
				clear(next)
				for pos := range ends {
					if pos >= len(words) {
						continue
					}
					for _, match := range q.starts[words[pos]] {
						if match.group == group && len(match.words) <= len(words)-pos && slices.Equal(words[pos:pos+len(match.words)], match.words) {
							next[pos+len(match.words)] = true
						}
					}
				}
				ends, next = next, ends
				if len(ends) == 0 {
					break
				}
			}
			if len(ends) > 0 {
				freq[strconv.Itoa(index)] += float64(len(ends))
			}
		}
		return len(words)
	}
	for i, word := range words {
		for _, match := range q.starts[word] {
			if len(match.words) > len(words)-i {
				continue
			}
			ok := true
			for j, term := range match.words {
				if words[i+j] != term {
					ok = false
					break
				}
			}
			if ok {
				freq[match.group]++
			}
		}
	}
	return len(words)
}

func (s *textSearch) prepareSynonyms(ctx context.Context, state *searchState) error {
	loaded := map[string]*synonymNode{}
	for _, clause := range s.clauses {
		name := clause.synonym
		if name == "" {
			continue
		}
		if state.synonyms == nil {
			state.synonyms = map[*textClause]*synonymQuery{}
		}
		if loaded[name] == nil {
			root, err := s.loadSynonyms(ctx, s.synonyms[name])
			if err != nil {
				return err
			}
			loaded[name] = root
		}
		state.synonyms[clause] = loaded[name].expand(clause)
	}
	return nil
}
