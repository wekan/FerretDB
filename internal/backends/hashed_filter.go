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

package backends

import (
	"math"
	"math/big"
	"strconv"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/bson/primitive"

	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// HashedEqualityValues returns bounded scalar equality operands for index lookups.
func HashedEqualityValues(filter *types.Document, field string) []any {
	if strings.HasPrefix(field, "$") {
		return nil
	}
	if value, err := filter.Get(field); err == nil {
		if values := hashedCandidateOperands(value); len(values) != 0 {
			return values
		}
	}
	conjunction, _ := filter.Get("$and")
	if branches, ok := conjunction.(*types.Array); ok {
		for i := 0; i < branches.Len(); i++ {
			branch, ok := must.NotFail(branches.Get(i)).(*types.Document)
			if !ok {
				continue
			}
			if values := HashedEqualityValues(branch, field); len(values) != 0 {
				return values
			}
		}
	}
	// Every disjunct must constrain the field. For a compound index, the
	// per-field unions can admit extra key combinations, which BSON filtering
	// removes together with ordinary hash collisions.
	disjunction, _ := filter.Get("$or")
	branches, ok := disjunction.(*types.Array)
	if !ok {
		return nil
	}
	var union []any
	for i := 0; i < branches.Len(); i++ {
		branch, ok := must.NotFail(branches.Get(i)).(*types.Document)
		if !ok {
			return nil
		}
		values := HashedEqualityValues(branch, field)
		if len(values) == 0 || len(union)+len(values) > 128 {
			return nil
		}
		union = append(union, values...)
	}
	return union
}

// A field can combine membership or equality with other requirements.
// Extract only necessary conditions here. Exact key accounting still
// requires a standalone equality, and the handler checks every operator.
func hashedCandidateOperands(value any) []any {
	spec, ok := value.(*types.Document)
	if !ok || spec.Len() <= 1 {
		return hashedEqualityOperands(value)
	}
	if _, dup := spec.DuplicateKey(); dup {
		return nil
	}
	for _, key := range spec.Keys() {
		if !strings.HasPrefix(key, "$") {
			return nil
		}
	}
	if v, err := spec.Get("$eq"); err == nil {
		return []any{v}
	}
	if v, err := spec.Get("$in"); err == nil {
		return hashedMembership(v)
	}
	return nil
}

func hashedMembership(value any) []any {
	arr, ok := value.(*types.Array)
	if !ok || arr.Len() > 128 {
		return nil
	}
	values := make([]any, arr.Len())
	for i := range values {
		values[i] = must.NotFail(arr.Get(i))
	}
	return values
}

func hashedEqualityOperands(value any) []any {
	spec, ok := value.(*types.Document)
	if !ok {
		return []any{value}
	}
	if spec.Len() != 1 {
		return nil
	}
	switch spec.Command() {
	case "$eq":
		return []any{must.NotFail(spec.Get("$eq"))}
	case "$in":
		return hashedMembership(must.NotFail(spec.Get("$in")))
	default:
		return nil
	}
}

// WithoutHashedIndexFields removes the indexed fields from separate SQL
// pushdown. The complete filter remains authoritative in the command handler.
func WithoutHashedIndexFields(filter *types.Document, fields []string) *types.Document {
	if len(fields) == 0 {
		return filter
	}
	residual := filter.DeepCopy()
	removeHashedIndexFields(residual, fields)
	return residual
}

func removeHashedIndexFields(filter *types.Document, fields []string) {
	for _, field := range fields {
		filter.Remove(field)
	}

	for _, operator := range []string{"$and", "$or"} {
		value, _ := filter.Get(operator)
		branches, ok := value.(*types.Array)
		if !ok || branches.Len() == 0 {
			continue
		}
		residual := types.MakeArray(branches.Len())
		for i := 0; i < branches.Len(); i++ {
			value := must.NotFail(branches.Get(i))
			if branch, ok := value.(*types.Document); ok {
				removeHashedIndexFields(branch, fields)
				if branch.Len() == 0 {
					if operator == "$or" {
						// An unconstrained branch makes the whole OR
						// unconstrained at the SQL candidate stage.
						residual = types.MakeArray(0)
						break
					}
					continue
				}
			}
			residual.Append(value)
		}
		if residual.Len() == 0 {
			filter.Remove(operator)
		} else {
			filter.Set(operator, residual)
		}
	}
}

// ScalarEqualityHashes returns candidate hashes for a complete match operand
// list. A nil result means the filter must be evaluated without hash pruning.
func ScalarEqualityHashes(values []any) []any {
	hashes := make([]any, 0, len(values))
	for _, value := range values {
		var alternate any
		switch v := value.(type) {
		case float64:
			switch {
			case math.IsNaN(v):
				return nil
			case v == 0x1p63:
				alternate = int64(math.MaxInt64)
			case v > -0x1p63 && v < 0x1p63 && math.RoundToEven(v) != math.Trunc(v) && hasExactDecimalFraction(v):
				alternate = int64(math.RoundToEven(v))
			}
		case types.Decimal128:
			if v.IsNaN() {
				return nil
			}
			// A double equal to this decimal can hash differently. A rounded
			// double that isn't equal only adds an extra candidate.
			alternate, _ = strconv.ParseFloat(v.String(), 64)
		case int32, int64, string, bool, time.Time, types.NullType, types.ObjectID, types.Binary, types.Timestamp,
			types.Symbol, types.MinKeyType, types.MaxKeyType, types.JavaScript, types.DBPointer:
		default:
			return nil
		}
		hash, err := bson.HashedIndexKey(value)
		if err != nil {
			return nil
		}
		hashes = append(hashes, hash)
		if alternate != nil {
			second, err := bson.HashedIndexKey(alternate)
			if err != nil {
				return nil
			}
			if second != hash {
				hashes = append(hashes, second)
			}
		}
	}
	return hashes
}

// A finite fractional double is an integer divided by a power of two.
// Its exact base-ten coefficient cannot fit in Decimal128 beyond 48 places.
func hasExactDecimalFraction(value float64) bool {
	r := new(big.Rat).SetFloat64(value)
	places := r.Denom().BitLen() - 1
	if places > 48 {
		return false
	}
	_, err := primitive.ParseDecimal128(r.FloatString(places))
	return err == nil
}

// HashedNumericTypeCondition is the SQL suffix for numeric prefix candidates
// whose SJSON payload might differ despite BSON numeric equality.
func HashedNumericTypeCondition(decimalOperand bool) string {
	if decimalOperand {
		return " IN ('int', 'long', 'double', 'decimal')"
	}
	return " = 'decimal'"
}

// AppendNumericEqualityJSON appends all SJSON spellings for a finite BSON
// number. Equal integers and doubles can have different encodings, especially
// near the int64 limits. Both signed zero spellings are included.
func AppendNumericEqualityJSON(args []any, value any) ([]any, bool) {
	var integer int64
	var floating float64
	switch v := value.(type) {
	case int32:
		integer, floating = int64(v), float64(v)
	case int64:
		integer, floating = v, float64(v)
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return args, false
		}
		if v < -0x1p63 || v >= 0x1p63 || math.Trunc(v) != v {
			return append(args, string(must.NotFail(sjson.MarshalSingleValue(v)))), true
		}
		integer, floating = int64(v), v
	default:
		return args, false
	}

	encoded := string(must.NotFail(sjson.MarshalSingleValue(integer)))
	args = append(args, encoded)
	if integer == 0 {
		return append(args, "-0"), true
	}
	if floating < 0x1p63 && int64(floating) == integer {
		if alternate := string(must.NotFail(sjson.MarshalSingleValue(floating))); alternate != encoded {
			args = append(args, alternate)
		}
	}
	return args, true
}

// HashedLookupPrefix recognizes hash membership with equality on
// every preceding key. Unconstrained trailing fields do not affect membership.
// Shared SQL checks the returned prefix before exposing logical index hits.
func (p *QueryParams) HashedLookupPrefix(index IndexInfo) (*types.Document, bool) {
	return p.hashPrefix(index, false)
}

// HashBucketPrefix is for storage that has already selected a bucket by
// the hashed component alone. Only explicitly constrained prefix fields
// participate in the BSON recheck. An omitted field differs from null.
func (p *QueryParams) HashBucketPrefix(index IndexInfo) (*types.Document, bool) {
	return p.hashPrefix(index, true)
}

func (p *QueryParams) hashPrefix(index IndexInfo, allowGaps bool) (*types.Document, bool) {
	if index.Sparse || index.PartialFilterExpression != nil || index.Collation != nil ||
		p.Min.Len() != 0 || p.Max.Len() != 0 || p.StartRecordID != 0 || p.Filter.Len() == 0 {
		return nil, false
	}
	var hash int
	for hash < len(index.Key) && !index.Key[hash].Hashed {
		hash++
	}
	if hash == len(index.Key) {
		return nil, false
	}
	equalities := types.MakeDocument(hash + 1)
	if !collectLookupEqualities(ProfileKeyFilter(p.Filter), equalities, hash+1) {
		return nil, false
	}
	constrained := 0
	for _, key := range index.Key[:hash] {
		if allowGaps && !equalities.Has(key.Field) {
			continue
		}
		constrained++
		operand, err := equalities.Get(key.Field)
		if err != nil {
			return nil, false
		}
		values := hashedEqualityOperands(operand)
		if len(values) == 0 {
			return nil, false
		}
		// Preserve multi-value membership for the BSON recheck. SQL can admit
		// extra Decimal128 values, binary subtypes and empty binary payloads.
		for _, value := range values {
			switch v := value.(type) {
			case string, types.ObjectID, bool, time.Time, types.Timestamp, int32, int64, types.Decimal128, types.NullType, types.Binary:
			case float64:
				if math.IsNaN(v) || math.IsInf(v, 0) {
					return nil, false
				}
			default:
				return nil, false
			}
		}
		if len(values) == 1 {
			equalities.Set(key.Field, values[0])
		}
	}
	field := index.Key[hash].Field
	value, err := equalities.Get(field)
	if err != nil || len(ScalarEqualityHashes(hashedEqualityOperands(value))) == 0 {
		return nil, false
	}
	// A gap must not make room for an unrelated or trailing predicate.
	if equalities.Len() != constrained+1 {
		return nil, false
	}
	if constrained == 0 {
		return nil, true
	}
	equalities.Remove(field)
	return equalities, true
}

// Reject duplicate fields even across nested conjunctions. The storage
// predicate could otherwise use one operand and leave the other as a filter.
func collectLookupEqualities(filter, out *types.Document, limit int) bool {
	if _, duplicate := filter.DuplicateKey(); duplicate {
		return false
	}
	for _, field := range filter.Keys() {
		value, _ := filter.Get(field)
		if field == "$and" {
			branches, ok := value.(*types.Array)
			if !ok || branches.Len() == 0 {
				return false
			}
			for i := range branches.Len() {
				branch, ok := must.NotFail(branches.Get(i)).(*types.Document)
				if !ok || !collectLookupEqualities(ProfileKeyFilter(branch), out, limit) {
					return false
				}
			}
			continue
		}
		if strings.HasPrefix(field, "$") || out.Has(field) || out.Len() >= limit {
			return false
		}
		out.Set(field, value)
	}
	return true
}
