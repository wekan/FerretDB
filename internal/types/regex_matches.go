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
	"context"
	"fmt"
	"regexp"
	"regexp/syntax"
	"strings"
	"unicode/utf8"

	"github.com/go-regexp/pcre2"
)

// CompiledRegex matches with Go's linear-time engine when possible and falls
// back to PCRE2 for patterns that require backtracking.
type CompiledRegex struct {
	linear *regexp.Regexp
	pcre   *pcre2.Code
}

// regexReader stops the linear engine without starting a background worker.
// A reader error looks like EOF to regexp, so callers must discard any
// provisional match if the operation was canceled.
type regexReader struct {
	ctx   context.Context
	input *strings.Reader
}

func (r regexReader) ReadRune() (rune, int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, 0, err
	}
	return r.input.ReadRune()
}

func matchContext(ctx context.Context) *pcre2.MatchContext {
	m := pcre2.NewMatchContext()
	m.SetCallout(func(*pcre2.CalloutBlock, any) int {
		if ctx.Err() != nil {
			return pcre2.PCRE2_ERROR_CALLOUT
		}
		return 0
	}, nil)
	return m
}

// MatchString reports whether input contains a match.
func (r *CompiledRegex) MatchString(input string) (bool, error) {
	return r.MatchStringContext(context.Background(), input)
}

// MatchStringContext honors cancellation while matching.
func (r *CompiledRegex) MatchStringContext(ctx context.Context, input string) (bool, error) {
	return r.matchStringContext(ctx, input, false)
}

// MatchStringLimited bounds backtracking for persistent filters that run on
// other connections. Each call owns its match context and match data.
func (r *CompiledRegex) MatchStringLimited(ctx context.Context, input string) (bool, error) {
	return r.matchStringContext(ctx, input, true)
}

func (r *CompiledRegex) matchStringContext(ctx context.Context, input string, limited bool) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if r.linear != nil {
		if ctx.Done() == nil {
			return r.linear.MatchString(input), nil
		}
		matched := r.linear.MatchReader(regexReader{ctx, strings.NewReader(input)})
		if err := ctx.Err(); err != nil {
			return false, err
		}
		return matched, nil
	}
	md := pcre2.NewMatchDataSize(1)
	mc := matchContext(ctx)
	if limited {
		mc.SetMatchLimit(100000)
		mc.SetDepthLimit(256)
		mc.SetHeapLimit(1024)
	}
	rc := pcre2.Match(r.pcre, []byte(input), 0, 0, md, mc)
	if err := ctx.Err(); err != nil {
		return false, err
	}
	return rc >= 0, pcreMatchError(rc)
}

// FindStringSubmatchIndex returns UTF-8 byte ranges for the match and captures.
// An unmatched capture is represented by a pair of -1 offsets.
func (r *CompiledRegex) FindStringSubmatchIndex(input string) ([]int, error) {
	return r.FindStringSubmatchIndexContext(context.Background(), input)
}

// FindStringSubmatchIndexContext honors cancellation while matching.
func (r *CompiledRegex) FindStringSubmatchIndexContext(ctx context.Context, input string) ([]int, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if r.linear != nil {
		if ctx.Done() == nil {
			return r.linear.FindStringSubmatchIndex(input), nil
		}
		indexes := r.linear.FindReaderSubmatchIndex(regexReader{ctx, strings.NewReader(input)})
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return indexes, nil
	}
	md := pcre2.NewMatchData(r.pcre)
	return r.pcreSubmatchIndexes(ctx, matchContext(ctx), []byte(input), md, 0, 0)
}

// FindAllStringSubmatchIndex returns nonoverlapping matches and their captures.
func (r *CompiledRegex) FindAllStringSubmatchIndex(input string) ([][]int, error) {
	return r.FindAllStringSubmatchIndexContext(context.Background(), input)
}

// FindAllStringSubmatchIndexContext honors cancellation while matching.
func (r *CompiledRegex) FindAllStringSubmatchIndexContext(ctx context.Context, input string) ([][]int, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if r.linear != nil {
		return linearRegexMatches(ctx, input, r.linear)
	}
	mc := matchContext(ctx)
	subject := []byte(input)
	md := pcre2.NewMatchData(r.pcre)
	var matches [][]int
	var options uint32
	for start := 0; start <= len(input); {
		match, err := r.pcreSubmatchIndexes(ctx, mc, subject, md, start, options)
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

func (r *CompiledRegex) pcreSubmatchIndexes(ctx context.Context, mc *pcre2.MatchContext, subject []byte, md *pcre2.MatchData, start int, options uint32) ([]int, error) {
	rc := pcre2.Match(r.pcre, subject, uint64(start), options, md, mc)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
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

// linearRegexMatches resumes after each match, advancing one rune after
// empty matches. Include one preceding rune in subsequent searches so
// anchors and word boundaries see the original context.
func linearRegexMatches(ctx context.Context, input string, compiled *regexp.Regexp) ([][]int, error) {
	var matches [][]int
	var continuation *regexp.Regexp
	for start := 0; ; {
		offset := start
		re := compiled
		if start != 0 {
			if continuation == nil {
				pattern, err := syntax.Parse(compiled.String(), syntax.Perl)
				if err != nil {
					return nil, err
				}
				continuation, err = regexp.Compile("(?s:.)(?:" + pattern.String() + ")")
				if err != nil {
					return nil, err
				}
			}
			_, size := utf8.DecodeLastRuneInString(input[:start])
			offset -= size
			re = continuation
		}
		bounds := re.FindReaderSubmatchIndex(regexReader{ctx, strings.NewReader(input[offset:])})
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if bounds == nil {
			break
		}
		for i, v := range bounds {
			if v >= 0 {
				bounds[i] += offset
			}
		}
		if start != 0 {
			_, size := utf8.DecodeRuneInString(input[bounds[0]:])
			bounds[0] += size
		}
		matches = append(matches, bounds)
		start = bounds[1]
		if start == len(input) {
			break
		}
		if start == bounds[0] {
			_, size := utf8.DecodeRuneInString(input[start:])
			start += size
			if start == len(input) {
				break
			}
		}
	}
	return matches, nil
}
