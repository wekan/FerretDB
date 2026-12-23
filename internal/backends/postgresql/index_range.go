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

package postgresql

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/FerretDB/FerretDB/internal/backends/indexbounds"
	"github.com/FerretDB/FerretDB/internal/backends/postgresql/metadata"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// indexRangePredicate adds a superset of the leading BSON interval using
// PostgreSQL's indexed JSONB ordering. The bounds iterator checks BSON keys.
func indexRangePredicate(p *metadata.Placeholder, bounds *indexbounds.Bounds, bytewise bool) (string, []any) {
	field, lower, upper, ok := bounds.LeadingRange()
	if !ok {
		return "", nil
	}
	start, end, keepStrings, ok := jsonbRangeEndpoints(lower, upper, bytewise)
	if !ok {
		return "", nil
	}

	expr := "(" + metadata.IndexFieldExpr(field) + ")"
	var conditions []string
	var args []any
	if start != nil {
		conditions = append(conditions, fmt.Sprintf("%s BETWEEN %s::jsonb AND %s::jsonb", expr, p.Next(), p.Next()))
		args = append(args,
			string(must.NotFail(sjson.MarshalJSONBValue(start))),
			string(must.NotFail(sjson.MarshalJSONBValue(end))),
		)
	}
	// JSONB orders nonempty arrays between true and the empty object.
	// Keep them because a multikey document can contain an in-range value.
	conditions = append(conditions, fmt.Sprintf("(%[1]s > 'true'::jsonb AND %[1]s < '{}'::jsonb)", expr))
	if _, text := lower.(string); text {
		// Wrapped NUL strings sort outside the ordinary JSONB string band.
		conditions = append(conditions, expr+" ? '$nul'")
	}
	if keepStrings {
		// Preserve the full string band for locale-sensitive collations,
		// non-finite doubles and Decimal128.
		conditions = append(conditions, fmt.Sprintf("(%[1]s > 'null'::jsonb AND %[1]s < '0'::jsonb)", expr))
	}
	if strings.ContainsRune(field, '.') {
		// An intermediate array makes the SQL JSON path unresolved, but
		// BSON traversal can still extract index keys from it.
		conditions = append(conditions, expr+" IS NULL")
	}
	return "(" + strings.Join(conditions, " OR ") + ")", args
}

// Nil endpoints select only the storage bands required for a safe scan.
func jsonbRangeEndpoints(lower, upper any, bytewise bool) (start, end any, keepStrings, ok bool) {
	switch low := lower.(type) {
	case string:
		high, same := upper.(string)
		if !same {
			return nil, nil, false, false
		}
		// PostgreSQL JSONB rejects NUL even in an escaped bound.
		if !bytewise || strings.ContainsRune(low, 0) || strings.ContainsRune(high, 0) {
			return nil, nil, true, true
		}
		ok = true
	case types.ObjectID:
		if _, same := upper.(types.ObjectID); !same {
			return nil, nil, false, false
		}
		if !bytewise {
			return nil, nil, true, true
		}
		ok = true
	case time.Time:
		_, ok = upper.(time.Time)
	case types.Timestamp:
		_, ok = upper.(types.Timestamp)
	case bool:
		_, ok = upper.(bool)
	// SJSON uses true for both extremes. The residual BSON check reads
	// the type from the document schema and rejects the other true values.
	case types.MinKeyType:
		_, ok = upper.(types.MinKeyType)
	case types.MaxKeyType:
		_, ok = upper.(types.MaxKeyType)
	case int32, int64, float64:
		start, startOK := widenedNumericEndpoint(lower, math.Inf(-1))
		end, endOK := widenedNumericEndpoint(upper, math.Inf(1))
		return start, end, true, startOK && endOK
	}
	return lower, upper, false, ok
}

// Widen by one floating-point step to retain JSON numbers encoded using the
// shortest round-trip spelling, even at mixed integer/double boundaries.
func widenedNumericEndpoint(value any, direction float64) (float64, bool) {
	var n float64
	switch value := value.(type) {
	case int32:
		n = float64(value)
	case int64:
		n = float64(value)
	case float64:
		n = value
	default:
		return 0, false
	}
	n = math.Nextafter(n, direction)
	return n, !math.IsNaN(n) && !math.IsInf(n, 0)
}
