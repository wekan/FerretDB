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

package indexbounds

import (
	"fmt"
	"strings"
	"time"

	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// SerializedSeek builds a conservative SQL range on a text expression
// containing serialized BSON keys. column returns the backend's trusted SQL
// expression for the leading field. The residual BSON comparison is required.
// Keep serialized arrays and unresolved dotted paths because they can
// contribute keys through array expansion.
func (b *Bounds) SerializedSeek(column func(field string) string) (string, []any) {
	field, lower, upper, ok := b.LeadingRange()
	if !ok {
		return "", nil
	}
	start, end, ok := serializedIndexRange(lower, upper)
	if !ok {
		return "", nil
	}
	expr := column(field)
	condition := fmt.Sprintf("(%[1]s BETWEEN ? AND ? OR (%[1]s >= '[' AND %[1]s < ']')", expr)
	if strings.ContainsRune(field, '.') {
		condition += " OR " + expr + " IS NULL"
	}
	return condition + ")", []any{start, end}
}

// HashedSeekPrefix returns the ordinary keys fixed by both endpoints before
// the hashed field. Hash narrowing is unsafe across different prefixes.
func (b *Bounds) HashedSeekPrefix() (*types.Document, string) {
	if b == nil || !b.hashed {
		return nil, ""
	}
	prefix := types.MakeDocument(len(b.keys))
	for i, key := range b.keys {
		if key.Hashed {
			return prefix, key.Field
		}
		if len(b.min) <= i || len(b.max) <= i || compareBoundsValues(b.min[i], b.max[i]) != types.Equal {
			return nil, ""
		}
		prefix.Set(key.Field, b.min[i])
	}
	return nil, ""
}

// HashedSeek builds signed integer comparisons against an indexed
// hash key with a fixed prefix. Finite numeric endpoints can be rounded up exactly. The residual comparator
// handles the remaining BSON endpoint types and compound suffixes.
func (b *Bounds) HashedSeek(expr string, parameter func() string) (string, []any) {
	prefix, field := b.HashedSeekPrefix()
	if field == "" {
		return "", nil
	}
	position := prefix.Len()
	var terms []string
	var args []any
	for i, endpoint := range [][]any{b.min, b.max} {
		if len(endpoint) == 0 {
			continue
		}
		key, integral, ok := types.NumericInt64Ceiling(endpoint[position])
		if !ok {
			continue
		}
		operator := ">="
		if i == 1 {
			operator = "<"
			if integral && len(b.keys) > position+1 {
				// Equal leading hashes may still fall below the compound end.
				operator = "<="
			}
		}
		terms = append(terms, expr+" "+operator+" "+parameter())
		args = append(args, key)
	}
	return strings.Join(terms, " AND "), args
}

func serializedIndexRange(lower, upper any) (string, string, bool) {
	var integerEncoding bool
	switch lower := lower.(type) {
	case string:
		if upper, ok := upper.(string); ok {
			start, end := serializedStringEnvelope(lower, upper)
			return start, end, true
		}
		return "", "", false
	case types.ObjectID:
		if _, ok := upper.(types.ObjectID); !ok {
			return "", "", false
		}
	case bool:
		if _, ok := upper.(bool); !ok {
			return "", "", false
		}
	case types.Timestamp:
		if _, ok := upper.(types.Timestamp); !ok {
			return "", "", false
		}
		integerEncoding = true
	case time.Time:
		if _, ok := upper.(time.Time); !ok {
			return "", "", false
		}
		integerEncoding = true
	default:
		return "", "", false
	}

	start := string(must.NotFail(sjson.MarshalSingleValue(lower)))
	end := string(must.NotFail(sjson.MarshalSingleValue(upper)))
	if integerEncoding {
		switch {
		case end[0] == '-':
			// Compare the encoded magnitudes. Within a negative prefix,
			// textual and numeric order run in opposite directions.
			first, last := unsignedRangeEnvelope(end[1:], start[1:])
			start, end = "-"+first, "-"+last
		case start[0] == '-':
			// Negative encodings precede positive ones. "-1" is the
			// lexicographically first canonical negative integer.
			start = "-1"
			_, end = unsignedRangeEnvelope("0", end)
		default:
			start, end = unsignedRangeEnvelope(start, end)
		}
	}
	return start, end, true
}

// serializedStringEnvelope uses the common prefix of the two BSON strings.
// Every string in the interval shares that prefix. Stop before any byte
// that the JSON encoders could escape differently. If there is no usable
// prefix, the opening double quote still selects serialized strings.
func serializedStringEnvelope(lower, upper string) (string, string) {
	// MySQL's generated index columns are VARCHAR(255). Leave a byte
	// for the leading quote even when the BSON strings are longer.
	const maxPrefix = 254
	var n int
	for n < min(len(lower), len(upper), maxPrefix) {
		c := lower[n]
		if c != upper[n] || c < ' ' || c > '~' || strings.ContainsRune("\"\\<>&", rune(c)) {
			break
		}
		n++
	}
	start := "\"" + lower[:n]
	// A successor need not be itself valid JSON. All strings with
	// this prefix fall before it in SQLite and the SQL binary collation.
	end := start[:len(start)-1] + string(start[len(start)-1]+1)
	return start, end
}

// unsignedRangeEnvelope includes every canonical decimal integer between two
// numeric endpoints. All values of one width are already in lexical order.
// At a width transition, the first number of the next width and the last
// number of the preceding width can extend the lexical endpoints.
func unsignedRangeEnvelope(lower, upper string) (string, string) {
	if len(lower) == len(upper) {
		return lower, upper
	}
	return min(lower, "1"+strings.Repeat("0", len(lower))), max(upper, strings.Repeat("9", len(upper)-1))
}
