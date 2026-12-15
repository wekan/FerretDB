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
	"log/slog"
	"regexp"
	"regexp/syntax"
	"strings"

	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
)

var (
	// ErrMissingParen indicates missing parentheses in regex expression.
	ErrMissingParen = fmt.Errorf("Regular expression is invalid: missing )")

	// ErrMissingBracket indicates missing terminating ] for character class.
	ErrMissingBracket = fmt.Errorf("Regular expression is invalid: missing terminating ] for character class")

	// ErrInvalidEscape indicates invalid escape errors.
	ErrInvalidEscape = fmt.Errorf("Regular expression is invalid: PCRE does not support \\L, \\l, \\N{name}, \\U, or \\u")

	// ErrMissingTerminator indicates syntax error in subpattern name (missing terminator).
	ErrMissingTerminator = fmt.Errorf("Regular expression is invalid: syntax error in subpattern name (missing terminator)")

	// ErrUnmatchedParentheses indicates unmatched parentheses.
	ErrUnmatchedParentheses = fmt.Errorf("Regular expression is invalid: unmatched parentheses")

	// ErrTrailingBackslash indicates \\ at end of the pattern.
	ErrTrailingBackslash = fmt.Errorf("Regular expression is invalid: \\ at end of pattern")

	// ErrNothingToRepeat indicates invalid regex: nothing to repeat.
	ErrNothingToRepeat = fmt.Errorf("Regular expression is invalid: nothing to repeat")

	// ErrInvalidClassRange indicates that range out of order in character class.
	ErrInvalidClassRange = fmt.Errorf("Regular expression is invalid: range out of order in character class")

	// ErrUnsupportedPerlOp indicates unrecognized character after the grouping sequence start.
	ErrUnsupportedPerlOp = fmt.Errorf("Regular expression is invalid: unrecognized character after (? or (?-")

	// ErrInvalidRepeatSize indicates that the regular expression is too large.
	ErrInvalidRepeatSize = fmt.Errorf("Regular expression is invalid: regular expression is too large")
)

// Regex represents BSON type Regex.
type Regex struct {
	Pattern string
	Options string
}

type extendedRegexMode uint8

const (
	regexLiteralWhitespace extendedRegexMode = iota
	regexExtended
	regexExtendedMore
)

// Compile returns Go Regexp object.
func (r Regex) Compile() (*regexp.Regexp, error) {
	var opts string
	extended := regexLiteralWhitespace
	for _, o := range r.Options {
		switch o {
		case 'i', 'm', 's':
			opts += string(o)
		case 'x':
			extended = regexExtended
		default:
			continue
		}
	}

	expr := r.Pattern
	if extended != regexLiteralWhitespace || (strings.Contains(expr, "(?") && strings.ContainsRune(expr, 'x')) {
		expr = rewriteExtendedRegex(expr, extended)
	}
	if opts != "" {
		expr = "(?" + opts + ")" + expr
	}

	re, err := regexp.Compile(expr)
	if err == nil {
		return re, nil
	}

	if err, ok := err.(*syntax.Error); ok {
		//nolint:exhaustive // we don't need to handle all possible errors there
		switch err.Code {
		case syntax.ErrInvalidCharRange:
			return nil, ErrInvalidClassRange
		case syntax.ErrInvalidEscape:
			return nil, ErrInvalidEscape
		case syntax.ErrInvalidNamedCapture:
			return nil, ErrMissingTerminator
		case syntax.ErrInvalidPerlOp:
			return nil, ErrUnsupportedPerlOp
		case syntax.ErrInvalidRepeatOp:
			return nil, ErrNothingToRepeat
		case syntax.ErrInvalidRepeatSize:
			return nil, ErrInvalidRepeatSize
		case syntax.ErrMissingBracket:
			return nil, ErrMissingBracket
		case syntax.ErrMissingParen:
			return nil, ErrMissingParen
		case syntax.ErrMissingRepeatArgument:
			return nil, ErrNothingToRepeat
		case syntax.ErrTrailingBackslash:
			return nil, ErrTrailingBackslash
		case syntax.ErrUnexpectedParen:
			return nil, ErrUnmatchedParentheses
		default:
			return nil, lazyerrors.Error(err)
		}
	}

	return nil, lazyerrors.Error(err)
}

// rewriteExtendedRegex applies the configured mode and tracks inline option
// changes until the enclosing group ends.
func rewriteExtendedRegex(pattern string, extended extendedRegexMode) string {
	var result strings.Builder
	var groupModes []extendedRegexMode
	inClass, classStart, classNegated, quoted := false, false, false, false
	for i := 0; i < len(pattern); i++ {
		c := pattern[i]
		switch {
		case quoted:
			result.WriteByte(c)
			if c == '\\' && i+1 < len(pattern) && pattern[i+1] == 'E' {
				result.WriteByte('E')
				i++
				quoted = false
			}

		case c == '\\' && i+1 < len(pattern):
			result.WriteString(pattern[i : i+2])
			i++
			quoted = pattern[i] == 'Q'
			classStart = false

		case inClass:
			if extended == regexExtendedMore && (c == ' ' || c == '\t') {
				continue
			}
			if c == '[' && i+1 < len(pattern) && pattern[i+1] == ':' {
				if end := strings.Index(pattern[i+2:], ":]"); end >= 0 {
					end += i + 4
					result.WriteString(pattern[i:end])
					i = end - 1
					classStart = false
					continue
				}
			}
			inClass = c != ']' || classStart
			classStart = classStart && c == '^' && !classNegated
			classNegated = classNegated || classStart
			result.WriteByte(c)

		case c == '[':
			inClass, classStart, classNegated = true, true, false
			result.WriteByte(c)

		case c == '(':
			if remaining, mode, scoped, size := extendedRegexOptions(pattern[i:], extended); size != 0 {
				if scoped {
					groupModes = append(groupModes, extended)
					result.WriteString("(?" + remaining + ":")
				} else if remaining != "" {
					result.WriteString("(?" + remaining + ")")
				}
				extended = mode
				i += size - 1
			} else {
				groupModes = append(groupModes, extended)
				result.WriteByte(c)
			}

		case c == ')':
			if n := len(groupModes); n > 0 {
				extended = groupModes[n-1]
				groupModes = groupModes[:n-1]
			}
			result.WriteByte(c)

		case extended != regexLiteralWhitespace && c == '#':
			if end := strings.IndexByte(pattern[i:], '\n'); end >= 0 {
				i += end
			} else {
				return result.String()
			}

		case extended != regexLiteralWhitespace && strings.ContainsRune(" \t\r\n\f", rune(c)):
			// Extended mode ignores these ASCII whitespace characters.

		default:
			result.WriteByte(c)
		}
	}
	return result.String()
}

// extendedRegexOptions consumes an inline option group containing x. It
// returns the other flags for Go and the new mode for the pattern scanner.
func extendedRegexOptions(pattern string, extended extendedRegexMode) (flags string, mode extendedRegexMode, scoped bool, size int) {
	if !strings.HasPrefix(pattern, "(?") {
		return "", extended, false, 0
	}

	var enable, disable strings.Builder
	seenX, negated := false, false
	mode = extended
	for i := 2; i < len(pattern); i++ {
		c := pattern[i]
		switch c {
		case 'x':
			seenX = true
			if i+1 < len(pattern) && pattern[i+1] == 'x' {
				i++
				mode = regexExtendedMore
			} else {
				mode = regexExtended
			}
			if negated {
				mode = regexLiteralWhitespace
			}
		case 'i', 'm', 's', 'U':
			if negated {
				disable.WriteByte(c)
			} else {
				enable.WriteByte(c)
			}
		case '-':
			if negated || i+1 == len(pattern) || !strings.ContainsRune("imsUx", rune(pattern[i+1])) {
				return "", extended, false, 0
			}
			negated = true
		case ':', ')':
			if !seenX {
				return "", extended, false, 0
			}
			flags = enable.String()
			if disable.Len() != 0 {
				flags += "-" + disable.String()
			}
			return flags, mode, c == ':', i + 1
		default:
			return "", extended, false, 0
		}
	}
	return "", extended, false, 0
}

// LogValue implements [slog.LogValuer].
func (r Regex) LogValue() slog.Value {
	return slogValue(r, 1)
}

// check interfaces
var (
	_ slog.LogValuer = Regex{}
)
