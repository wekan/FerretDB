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
	"strings"

	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// A star can span dots. All other characters are literal, including
// punctuation that would have special meaning in a regular expression.
func matchesSearchPath(pattern, field string) bool {
	prefix, rest, star := strings.Cut(pattern, "*")
	if !star {
		return field == prefix
	}
	if !strings.HasPrefix(field, prefix) {
		return false
	}
	field = field[len(prefix):]
	for {
		part, next, more := strings.Cut(rest, "*")
		if !more {
			return strings.HasSuffix(field, part)
		}
		i := strings.Index(field, part)
		if i < 0 {
			return false
		}
		field = field[i+len(part):]
		rest = next
	}
}

// Bind a private copy for this invocation. In particular a correlated
// lookup must not carry fields or frequency counters into its next run.
// Keep the original payloads for all subsequent passes, including fuzzy
// expansion, BM25 collection and ranked output.
func (s *textSearch) expandSearchPaths(ctx context.Context, input types.DocumentsIterator, payloads *fusionPayloads) (*textSearch, error) {
	names := map[string]bool{}
	var walk func(any, []string) error
	walk = func(value any, path []string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		switch v := value.(type) {
		case *types.Document:
			for _, name := range v.Keys() {
				if name == "" || strings.Contains(name, ".") || strings.HasPrefix(name, "$") {
					continue
				}
				if err := walk(must.NotFail(v.Get(name)), append(path, name)); err != nil {
					return err
				}
			}
		case *types.Array:
			for i := range v.Len() {
				if err := walk(must.NotFail(v.Get(i)), path); err != nil {
					return err
				}
			}
		case string:
			if _, ok := s.mapping.resolve(path, "string", ""); !ok {
				return nil
			}
			name := strings.Join(path, ".")
			if !names[name] {
				for _, pattern := range s.wildcards {
					if matchesSearchPath(pattern, name) {
						names[name] = true
						break
					}
				}
			}
		}
		return nil
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		_, doc, err := input.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			break
		}
		if err != nil {
			return nil, err
		}
		if err := walk(doc, nil); err != nil {
			return nil, err
		}
		if _, err := payloads.add(ctx, doc); err != nil {
			return nil, err
		}
	}
	bound := *s
	bound.discovered = make([]string, 0, len(names))
	for name := range names {
		bound.discovered = append(bound.discovered, name)
	}
	slices.Sort(bound.discovered)
	bound.wildcards = nil
	bound.clauses = nil
	bound.fuzzy = nil
	match, err := bound.parseSearchPredicate(bound.operator, bound.argument)
	if err != nil {
		return nil, err
	}
	bound.match = match
	return &bound, nil
}
