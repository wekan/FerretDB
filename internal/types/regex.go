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
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/go-regexp/pcre2"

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

type regexModes struct {
	extended      extendedRegexMode
	noAutoCapture bool
}

// Compile prepares the pattern for matching.
func (r Regex) Compile() (*CompiledRegex, error) {
	var opts string
	pcreOptions := uint32(pcre2.PCRE2_UTF | pcre2.PCRE2_NEVER_BACKSLASH_C)
	extended := regexLiteralWhitespace
	for _, o := range r.Options {
		switch o {
		case 'i':
			opts += "i"
			pcreOptions |= pcre2.PCRE2_CASELESS
		case 'm':
			opts += "m"
			pcreOptions |= pcre2.PCRE2_MULTILINE
		case 's':
			opts += "s"
			pcreOptions |= pcre2.PCRE2_DOTALL
		case 'x':
			extended = regexExtended
			pcreOptions |= pcre2.PCRE2_EXTENDED
		default:
			continue
		}
	}

	expr, pcrePattern := r.Pattern, r.Pattern
	var pcreEscapes bool
	if extended != regexLiteralWhitespace || strings.ContainsRune(expr, '\\') ||
		strings.Contains(expr, "(?") || strings.Contains(expr, "[:") {
		expr, pcrePattern, pcreEscapes = rewriteRegexPattern(expr, regexModes{extended: extended}, strings.Contains(opts, "i"))
	}
	if opts != "" {
		expr = "(?" + opts + ")" + expr
	}

	re, err := regexp.Compile(expr)
	// Go and PCRE disagree on anchors around a trailing newline. An
	// inline mode switch can enable multiline even without an external flag.
	pcreAnchors := strings.ContainsRune(expr, '$') ||
		(strings.ContainsRune(expr, '^') && (strings.ContainsRune(opts, 'm') || strings.Contains(expr, "(?")))
	if err == nil && !pcreAnchors && !pcreEscapes {
		return &CompiledRegex{linear: re}, nil
	}

	// Use PCRE syntax for lookaround,
	// backreferences, and PCRE newline semantics.
	context := pcre2.NewCompileContext()
	context.SetMaxVarlookbehind(0)
	// Automatic callouts allow cancellation during backtracking. If the
	// extra instructions exceed PCRE2's pattern size limit, retain support
	// for the original pattern with checks around each match.
	if code, _, _ := pcre2.Compile([]byte(pcrePattern), pcreOptions|pcre2.PCRE2_AUTO_CALLOUT, context); code != nil {
		return &CompiledRegex{pcre: code}, nil
	}
	if code, _, _ := pcre2.Compile([]byte(pcrePattern), pcreOptions, context); code != nil {
		return &CompiledRegex{pcre: code}, nil
	}

	if err == nil {
		return &CompiledRegex{linear: re}, nil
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

// MongoDB 8.0 uses the pre-PCRE2 10.43 word definition. For a negative
// escape inside a class, spell out the non-word categories including all
// connector punctuation except U+005F.
const (
	mongoWord    = `\p{L}\p{N}_`
	mongoNonWord = `\p{C}\p{M}\p{S}\p{Z}\p{Pd}\p{Ps}\p{Pe}\p{Pi}\p{Pf}\p{Po}\x{203f}\x{2040}\x{2054}\x{fe33}\x{fe34}\x{fe4d}-\x{fe4f}\x{ff3f}`
)

func wordPattern(negative, inClass bool) string {
	if !inClass {
		if negative {
			return "[^" + mongoWord + "]"
		}
		return "[" + mongoWord + "]"
	}
	if negative {
		return mongoNonWord
	}
	return mongoWord
}

// rewriteRegexPattern generates the Go pattern, the PCRE pattern and a
// flag indicating escapes or classes that require PCRE semantics.
func rewriteRegexPattern(pattern string, modes regexModes, caseless bool) (string, string, bool) {
	var pcreEscapes bool
	var pcre strings.Builder
	copied := 0
	ucp := false
	// Inline options can enable case folding inside any nested group.
	caseless = caseless || strings.Contains(pattern, "(?")
	replace := func(start, end int, replacement string) {
		pcre.WriteString(pattern[copied:start])
		pcre.WriteString(replacement)
		copied = end
		pcreEscapes = true
	}
	finish := func(linear string) (string, string, bool) {
		if copied == 0 {
			return linear, pattern, pcreEscapes
		}
		pcre.WriteString(pattern[copied:])
		return linear, pcre.String(), true
	}
	var result strings.Builder
	var groupModes []regexModes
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
			escape := pattern[i+1]
			switch {
			case escape == 'w' || escape == 'W':
				// Go case folding broadens ASCII word classes to include K and ſ.
				pcreEscapes = pcreEscapes || caseless
				if ucp {
					replace(i, i+2, wordPattern(escape == 'W', inClass))
				}
			case ucp && !inClass && (escape == 'b' || escape == 'B'):
				const word = "[" + mongoWord + "]"
				boundary := "(?:(?<!" + word + ")(?=" + word + ")|(?<=" + word + ")(?!" + word + "))"
				if escape == 'B' {
					boundary = "(?!" + boundary + ")"
				}
				replace(i, i+2, boundary)
			case (escape == 'p' || escape == 'P') && len(pattern) >= i+7 && strings.EqualFold(pattern[i+2:i+7], "{Xwd}"):
				replace(i, i+7, wordPattern(escape == 'P', inClass))
			}
			// PCRE uses script extensions for Unicode properties and resolves
			// decimal references against the number of preceding captures.
			if escape == 'p' || escape == 'P' || (!inClass && escape >= '1' && escape <= '9') {
				pcreEscapes = true
			}
			if char, size := pcreRuneEscape(pattern[i:]); size != 0 {
				result.WriteString(`\x{` + strconv.FormatUint(uint64(char), 16) + "}")
				i += size - 1
			} else if escape == 'N' && !inClass && pcreNonNewline(pattern[i+2:]) {
				result.WriteString(`[^\n]`)
				i++
			} else if class := pcreWhitespaceClass(escape); class != "" {
				if inClass {
					result.WriteString(class)
				} else {
					result.WriteString("[" + class + "]")
				}
				i++
			} else {
				result.WriteString(pattern[i : i+2])
				i++
				quoted = escape == 'Q'
			}
			classStart = false

		case inClass:
			if modes.extended == regexExtendedMore && (c == ' ' || c == '\t') {
				continue
			}
			if c == '[' && i+1 < len(pattern) && pattern[i+1] == ':' {
				if end := strings.Index(pattern[i+2:], ":]"); end >= 0 {
					end += i + 4
					// POSIX classes also have ASCII semantics without UCP.
					pcreEscapes = pcreEscapes || caseless
					if ucp && (pattern[i:end] == "[:word:]" || pattern[i:end] == "[:^word:]") {
						replace(i, end, wordPattern(pattern[i+2] == '^', true))
					}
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
				return finish(result.String())
			}
			i += 3 + end

		case c == '(':
			if strings.HasPrefix(pattern[i:], "(*UCP)") {
				ucp = true
			}
			if remaining, mode, scoped, size := inlineRegexOptions(pattern[i:], modes); size != 0 {
				if scoped {
					groupModes = append(groupModes, modes)
					result.WriteString("(?" + remaining + ":")
				} else if remaining != "" {
					result.WriteString("(?" + remaining + ")")
				}
				modes = mode
				i += size - 1
			} else {
				groupModes = append(groupModes, modes)
				if modes.noAutoCapture && (i+1 == len(pattern) || (pattern[i+1] != '?' && pattern[i+1] != '*')) {
					result.WriteString("(?:")
				} else {
					result.WriteByte(c)
				}
			}

		case c == ')':
			if n := len(groupModes); n > 0 {
				modes = groupModes[n-1]
				groupModes = groupModes[:n-1]
			}
			result.WriteByte(c)

		case modes.extended != regexLiteralWhitespace && c == '#':
			if end := strings.IndexByte(pattern[i:], '\n'); end >= 0 {
				i += end
			} else {
				return finish(result.String())
			}

		case modes.extended != regexLiteralWhitespace && strings.ContainsRune(" \t\r\n\f\v", rune(c)):
			// Extended mode ignores these ASCII whitespace characters.

		default:
			result.WriteByte(c)
		}
	}
	return finish(result.String())
}

// pcreRuneEscape reads a PCRE escape that specifies a single code point.
// Unknown or invalid escapes are left for the regex compiler to reject.
func pcreRuneEscape(pattern string) (rune, int) {
	if strings.HasPrefix(pattern, `\c`) {
		if len(pattern) < 3 || pattern[2] < ' ' || pattern[2] > '~' {
			return 0, 0
		}
		c := pattern[2]
		if c >= 'a' && c <= 'z' {
			c -= 'a' - 'A'
		}
		return rune(c ^ 0x40), 3
	}

	prefix, base := `\o{`, 8
	if strings.HasPrefix(pattern, `\N{U+`) {
		prefix, base = `\N{U+`, 16
	}
	digits, ok := strings.CutPrefix(pattern, prefix)
	if !ok {
		return 0, 0
	}
	digits, _, ok = strings.Cut(digits, "}")
	if !ok {
		return 0, 0
	}
	value, err := strconv.ParseUint(digits, base, 32)
	if err != nil || value > utf8.MaxRune || !utf8.ValidRune(rune(value)) {
		return 0, 0
	}
	return rune(value), len(prefix) + len(digits) + 1
}

// A braced repetition is separate from the non-newline escape. Other braced
// forms are code point escapes or compile errors.
func pcreNonNewline(suffix string) bool {
	body, braced := strings.CutPrefix(suffix, "{")
	if !braced {
		return true
	}
	body, _, closed := strings.Cut(body, "}")
	if !closed || body == "" || body[0] < '0' || body[0] > '9' {
		return false
	}
	comma := false
	for _, c := range body {
		if c == ',' && !comma {
			comma = true
		} else if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// pcreWhitespaceClass returns the character ranges for a PCRE whitespace
// escape. Uppercase escapes use the complementary ranges so they also work
// when embedded inside another character class.
func pcreWhitespaceClass(escape byte) string {
	switch escape {
	case 's':
		return `\x09-\x0d\x20`
	case 'S':
		return `\x00-\x08\x0e-\x1f\x21-\x{10ffff}`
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

// inlineRegexOptions consumes inline options that need PCRE translation. It
// returns the other flags for Go and the new mode for the pattern scanner.
func inlineRegexOptions(pattern string, current regexModes) (flags string, mode regexModes, scoped bool, size int) {
	if !strings.HasPrefix(pattern, "(?") {
		return "", current, false, 0
	}

	var enable, disable strings.Builder
	translated, negated := false, false
	mode = current
	firstFlag := 2
	reset := strings.HasPrefix(pattern, "(?^")
	if reset {
		mode = regexModes{}
		firstFlag++
	}
	for i := firstFlag; i < len(pattern); i++ {
		c := pattern[i]
		switch c {
		case 'x':
			translated = true
			if i+1 < len(pattern) && pattern[i+1] == 'x' {
				i++
				mode.extended = regexExtendedMore
			} else {
				mode.extended = regexExtended
			}
			if negated {
				mode.extended = regexLiteralWhitespace
			}
		case 'n':
			translated = true
			mode.noAutoCapture = !negated
		case 'i', 'm', 's', 'U':
			if negated {
				disable.WriteByte(c)
			} else {
				enable.WriteByte(c)
			}
		case '-':
			if reset || negated || i+1 == len(pattern) || !strings.ContainsRune("imnsUx", rune(pattern[i+1])) {
				return "", current, false, 0
			}
			negated = true
		case ':', ')':
			if !translated && !reset {
				return "", current, false, 0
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
			return "", current, false, 0
		}
	}
	return "", current, false, 0
}

// LogValue implements [slog.LogValuer].
func (r Regex) LogValue() slog.Value {
	return slogValue(r, 1)
}

// check interfaces
var (
	_ slog.LogValuer = Regex{}
)
