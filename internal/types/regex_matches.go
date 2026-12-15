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

package types

import (
	"fmt"
	"regexp"
	"regexp/syntax"
	"unicode/utf8"

	"github.com/go-regexp/pcre2"
)

// CompiledRegex matches with Go's linear-time engine when possible and falls
// back to PCRE2 for patterns that require backtracking.
type CompiledRegex struct {
	linear *regexp.Regexp
	pcre   *pcre2.Code
}

// MatchString reports whether input contains a match.
func (r *CompiledRegex) MatchString(input string) (bool, error) {
	if r.linear != nil {
		return r.linear.MatchString(input), nil
	}
	md := pcre2.NewMatchDataSize(1)
	rc := pcre2.Match(r.pcre, []byte(input), 0, 0, md, nil)
	return rc >= 0, pcreMatchError(rc)
}

// FindStringSubmatchIndex returns UTF-8 byte ranges for the match and captures.
// An unmatched capture is represented by a pair of -1 offsets.
func (r *CompiledRegex) FindStringSubmatchIndex(input string) ([]int, error) {
	if r.linear != nil {
		return r.linear.FindStringSubmatchIndex(input), nil
	}
	md := pcre2.NewMatchData(r.pcre)
	return r.pcreSubmatchIndexes([]byte(input), md, 0, 0)
}

// FindAllStringSubmatchIndex returns nonoverlapping matches and their captures.
func (r *CompiledRegex) FindAllStringSubmatchIndex(input string) ([][]int, error) {
	if r.linear != nil {
		return linearRegexMatches(input, r.linear)
	}
	subject := []byte(input)
	md := pcre2.NewMatchData(r.pcre)
	var matches [][]int
	var options uint32
	for start := 0; start <= len(input); {
		match, err := r.pcreSubmatchIndexes(subject, md, start, options)
		if err != nil {
			return nil, err
		}
		if match == nil {
			break
		}
		matches = append(matches, match)
		start = match[1]
		if start == len(input) {
			break
		}
		if match[0] == start {
			_, size := utf8.DecodeRuneInString(input[start:])
			start += size
			if start == len(input) {
				break
			}
		}
		// The first match validated the subject. Subsequent offsets are UTF-8
		// boundaries, since the compiled pattern cannot use a byte escape.
		options = pcre2.PCRE2_NO_UTF_CHECK
	}
	return matches, nil
}

func (r *CompiledRegex) pcreSubmatchIndexes(subject []byte, md *pcre2.MatchData, start int, options uint32) ([]int, error) {
	rc := pcre2.Match(r.pcre, subject, uint64(start), options, md, nil)
	if rc < 0 {
		return nil, pcreMatchError(rc)
	}

	ranges := md.Ovector()
	indexes := make([]int, len(ranges))
	for i, offset := range ranges {
		if i >= 2*rc || offset == pcre2.PCRE2_UNSET {
			indexes[i] = -1
		} else {
			indexes[i] = int(offset)
		}
	}
	return indexes, nil
}

func pcreMatchError(code int) error {
	if code >= 0 || code == pcre2.PCRE2_ERROR_NOMATCH {
		return nil
	}
	return fmt.Errorf("regular expression matching failed: %s", pcre2.GetErrorMessage(code))
}

// linearRegexMatches restores empty matches that Go skips immediately after a
// nonempty match. MongoDB resumes after one rune for each empty match and
// stops when that next search would start at the end of nonempty input.
func linearRegexMatches(input string, compiled *regexp.Regexp) ([][]int, error) {
	var matches [][]int
	indexes := compiled.FindAllStringSubmatchIndex(input, -1)

	var nextSearch int
	appendMatch := func(bounds []int) {
		matches = append(matches, bounds)
		nextSearch = bounds[1]
		if bounds[0] == bounds[1] && nextSearch < len(input) {
			_, size := utf8.DecodeRuneInString(input[nextSearch:])
			nextSearch += size
		}
	}

	var adjacent *regexp.Regexp
	for i, bounds := range indexes {
		if nextSearch == len(input) && len(matches) != 0 {
			break
		}
		appendMatch(bounds)

		end := bounds[1]
		if bounds[0] == end || end == len(input) || (i+1 < len(indexes) && indexes[i+1][0] == end) {
			continue
		}

		if adjacent == nil {
			// Supply the preceding rune so anchors and word boundaries retain their
			// original context. The noncapturing prefix preserves capture numbering.
			pattern, err := syntax.Parse(compiled.String(), syntax.Perl)
			if err != nil {
				return nil, err
			}
			adjacent, err = regexp.Compile(`\A(?s:.)(?:` + pattern.String() + ")")
			if err != nil {
				return nil, err
			}
		}
		_, size := utf8.DecodeLastRuneInString(input[:end])
		start := end - size
		candidate := adjacent.FindStringSubmatchIndex(input[start:])
		if candidate == nil || candidate[1] != size {
			continue
		}

		candidate[0] = size
		for j, v := range candidate {
			if v >= 0 {
				candidate[j] += start
			}
		}
		appendMatch(candidate)
	}

	return matches, nil
}
