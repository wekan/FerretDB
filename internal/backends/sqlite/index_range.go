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

package sqlite

import (
	"fmt"
	"strings"
	"time"

	"github.com/FerretDB/FerretDB/internal/backends/indexbounds"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// narrowByIndexBounds uses the existing SQLite expression index to seek when
// the leading BSON values have a compatible serialized order. Keep all array
// rows because an element can contribute a key even if the whole array sorts
// outside the interval. Keep unresolved dotted paths for the same reason.
func narrowByIndexBounds(where string, args []any, bounds *indexbounds.Bounds) (string, []any) {
	field, lower, upper, ok := bounds.LeadingRange()
	if !ok {
		return where, args
	}
	start, end, ok := serializedIndexRange(lower, upper)
	if !ok {
		return where, args
	}

	expr := jsonPathExpr(field)
	condition := fmt.Sprintf("(%[1]s BETWEEN ? AND ? OR (%[1]s >= '[' AND %[1]s < ']')", expr)
	if strings.ContainsRune(field, '.') {
		condition += " OR " + expr + " IS NULL"
	}
	condition += ")"
	if where == "" {
		where = " WHERE " + condition
	} else {
		where += " AND " + condition
	}
	return where, append(args, start, end)
}

func serializedIndexRange(lower, upper any) (string, string, bool) {
	var integerEncoding bool
	switch lower.(type) {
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
