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
	if extended != regexLiteralWhitespace || strings.ContainsRune(expr, '\\') ||
		strings.Contains(expr, "(?") {
		expr = rewriteRegexPattern(expr, extended)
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

// rewriteRegexPattern translates PCRE whitespace escapes and applies inline
// extended modes until the enclosing group ends.
func rewriteRegexPattern(pattern string, extended extendedRegexMode) string {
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
			class := pcreWhitespaceClass(pattern[i+1])
			if class == "" {
				result.WriteString(pattern[i : i+2])
			} else if inClass {
				result.WriteString(class)
			} else {
				result.WriteString("[" + class + "]")
			}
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

		case c == '(' && strings.HasPrefix(pattern[i:], "(?#"):
			end := strings.IndexByte(pattern[i+3:], ')')
			if end < 0 {
				// Let the compiler reject an unterminated comment.
				result.WriteString(pattern[i:])
				return result.String()
			}
			i += 3 + end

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

// pcreWhitespaceClass returns the character ranges for a PCRE whitespace
// escape. Uppercase escapes use the complementary ranges so they also work
// when embedded inside another character class.
func pcreWhitespaceClass(escape byte) string {
	switch escape {
	case 'h':
		return `\x09\x20\x{00a0}\x{1680}\x{180e}\x{2000}-\x{200a}\x{202f}\x{205f}\x{3000}`
	case 'H':
		return `\x00-\x08\x0a-\x1f\x21-\x{009f}\x{00a1}-\x{167f}\x{1681}-\x{180d}\x{180f}-\x{1fff}\x{200b}-\x{202e}\x{2030}-\x{205e}\x{2060}-\x{2fff}\x{3001}-\x{10ffff}`
	case 'v':
		return `\x0a-\x0d\x{0085}\x{2028}-\x{2029}`
	case 'V':
		return `\x00-\x09\x0e-\x{0084}\x{0086}-\x{2027}\x{202a}-\x{10ffff}`
	default:
		return ""
	}
}

// extendedRegexOptions consumes an inline option group containing x or a reset. It
// returns the other flags for Go and the new mode for the pattern scanner.
func extendedRegexOptions(pattern string, extended extendedRegexMode) (flags string, mode extendedRegexMode, scoped bool, size int) {
	if !strings.HasPrefix(pattern, "(?") {
		return "", extended, false, 0
	}

	var enable, disable strings.Builder
	seenX, negated := false, false
	mode = extended
	firstFlag := 2
	reset := strings.HasPrefix(pattern, "(?^")
	if reset {
		mode = regexLiteralWhitespace
		firstFlag++
	}
	for i := firstFlag; i < len(pattern); i++ {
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
			if reset || negated || i+1 == len(pattern) || !strings.ContainsRune("imsUx", rune(pattern[i+1])) {
				return "", extended, false, 0
			}
			negated = true
		case ':', ')':
			if !seenX && !reset {
				return "", extended, false, 0
			}
			if reset {
				for _, flag := range "ims" {
					if !strings.ContainsRune(enable.String(), flag) {
						disable.WriteRune(flag)
					}
				}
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
