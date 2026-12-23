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

// HashedEqualityValues returns bounded equality operands for index lookups.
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
	if !ok || spec.Len() <= 1 || !strings.HasPrefix(spec.Command(), "$") {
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
	if !ok || !strings.HasPrefix(spec.Command(), "$") {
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

// alternateHashOperand gives a second spelling when numerically equal
// BSON types can hash differently. Unsupported values disable pruning.
func alternateHashOperand(value any) (any, bool) {
	var alternate any
	switch v := value.(type) {
	case float64:
		switch {
		case v == 0x1p63:
			alternate = int64(math.MaxInt64)
		case v > -0x1p63 && v < 0x1p63 && math.RoundToEven(v) != math.Trunc(v) && hasExactDecimalFraction(v):
			alternate = int64(math.RoundToEven(v))
		}
	case types.Decimal128:
		if v.IsNaN() {
			return nil, true
		}
		// A double equal to this decimal can hash differently. A rounded
		// double that isn't equal only adds an extra candidate.
		alternate, _ = strconv.ParseFloat(v.String(), 64)
	case int32, int64, string, bool, time.Time, types.NullType, types.ObjectID, types.Binary, types.Timestamp,
		types.Symbol, types.MinKeyType, types.MaxKeyType, types.JavaScript, types.DBPointer:
	default:
		return nil, false
	}
	return alternate, true
}

// documentEqualityHashes keeps field order and array positions intact.
// Collect substitutions on a private copy and bound the whole product,
// falling back instead of returning an incomplete set of candidates.
func documentEqualityHashes(doc *types.Document) []any {
	if bson.DocumentSize(doc) > 64*1024 {
		return nil
	}
	copyDoc := doc.DeepCopy()
	var changes []func(bool)
	budget := 256
	var visit func(any, func(any)) bool
	visit = func(value any, set func(any)) bool {
		budget--
		if budget < 0 {
			return false
		}
		switch v := value.(type) {
		case *types.Document:
			if _, dup := v.DuplicateKey(); dup {
				return false
			}
			for _, key := range v.Keys() {
				if !visit(must.NotFail(v.Get(key)), func(x any) { v.Set(key, x) }) {
					return false
				}
			}
		case *types.Array:
			for i := range v.Len() {
				if !visit(must.NotFail(v.Get(i)), func(x any) {
					must.NoError(v.Set(i, x))
				}) {
					return false
				}
			}
		default:
			alt, ok := alternateHashOperand(value)
			if !ok {
				return false
			}
			if alt != nil {
				first, err := bson.HashedIndexKey(value)
				if err != nil {
					return false
				}
				second, err := bson.HashedIndexKey(alt)
				if err != nil {
					return false
				}
				if first != second {
					if len(changes) >= 4 {
						return false
					}
					changes = append(changes, func(use bool) {
						if use {
							set(alt)
						} else {
							set(value)
						}
					})
				}
			}
		}
		return true
	}
	if !visit(copyDoc, nil) {
		return nil
	}
	hashes := make([]any, 1<<len(changes))
	for mask := range hashes {
		for i, apply := range changes {
			apply(mask&(1<<i) != 0)
		}
		hash, err := bson.HashedIndexKey(copyDoc)
		if err != nil {
			return nil
		}
		hashes[mask] = hash
	}
	return hashes
}

// ScalarEqualityHashes returns candidate hashes for a complete match operand
// list, including literal documents. A nil result disables hash pruning.
func ScalarEqualityHashes(values []any) []any {
	hashes := make([]any, 0, len(values))
	for _, value := range values {
		if doc, ok := value.(*types.Document); ok {
			variants := documentEqualityHashes(doc)
			if len(variants) == 0 || len(hashes)+len(variants) > 256 {
				return nil
			}
			hashes = append(hashes, variants...)
			continue
		}
		alternate, ok := alternateHashOperand(value)
		if !ok {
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

// AppendNumericEqualityJSON appends the matching integer and double SJSON spellings for a BSON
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
		if math.IsNaN(v) || v < -0x1p63 || v >= 0x1p63 || math.Trunc(v) != v {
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
			switch value.(type) {
			case types.Symbol, types.JavaScript, types.MinKeyType, types.MaxKeyType, types.DBPointer, types.CodeWithScope:
			case string, types.ObjectID, bool, time.Time, types.Timestamp, int32, int64, types.Decimal128, types.NullType, types.Binary:
			case float64:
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

// HashPrefixJSON maps scalar prefixes to their SJSON representation. For
// objects use fixed schema tags to avoid comparing serialized field order
// or numeric encodings inside scopes. The handler rechecks the BSON value.
func HashPrefixJSON(value any) (any, string) {
	switch v := value.(type) {
	case types.Decimal128:
		// Probe the matching double spelling and retain the decimal
		// type fallback for all Decimal128 payloads of the same value.
		if v.IsNaN() {
			return math.NaN(), ""
		}
		if sign := v.IsInf(); sign != 0 {
			return math.Inf(sign), ""
		}
	case types.JavaScript:
		return string(v), ""
	case types.Symbol:
		return string(v), ""
	case types.MinKeyType, types.MaxKeyType:
		return true, ""
	case types.DBPointer:
		return nil, "'dbPointer'"
	case types.CodeWithScope:
		return nil, "'javascriptWithScope'"
	}
	return value, ""
}

// HashBranches expands positive logical predicates within a fixed work budget.
func HashBranches(filter *types.Document, limit int) []*types.Document {
	if limit <= 0 || filter.Len() == 0 {
		return nil
	}
	budget := 128
	return compoundHashBranches(filter, limit, &budget)
}

// Distribute only positive conjunctions and disjunctions. Stop before a
// product would exceed the available SQL bindings, even for nested ORs.
func compoundHashBranches(filter *types.Document, limit int, budget *int) []*types.Document {
	// Also bound the number of intermediate conjunctions. Long chains
	// of single-branch predicates do not consume additional SQL bindings.
	*budget -= filter.Len()
	if *budget < 0 {
		return nil
	}
	if !filter.Has("$and") && !filter.Has("$or") {
		return []*types.Document{filter}
	}
	direct := types.MakeDocument(filter.Len())
	for _, field := range filter.Keys() {
		if !strings.HasPrefix(field, "$") {
			direct.Set(field, must.NotFail(filter.Get(field)))
		}
	}
	result := []*types.Document{direct}
	join := func(right []*types.Document) bool {
		if len(right) == 0 || len(right) > limit/len(result) {
			return false
		}
		combined := make([]*types.Document, 0, len(result)*len(right))
		for _, a := range result {
			for _, b := range right {
				if a.Len() == 0 {
					combined = append(combined, b)
					continue
				}
				combined = append(combined, must.NotFail(types.NewDocument("$and", must.NotFail(types.NewArray(a, b)))))
			}
		}
		result = combined
		return true
	}
	for _, op := range []string{"$and", "$or"} {
		raw, err := filter.Get(op)
		if err != nil {
			continue
		}
		clauses, ok := raw.(*types.Array)
		if !ok || clauses.Len() == 0 {
			return nil
		}
		var alternatives []*types.Document
		for i := range clauses.Len() {
			child, ok := must.NotFail(clauses.Get(i)).(*types.Document)
			if !ok {
				return nil
			}
			remaining := limit/len(result) - len(alternatives)
			if remaining <= 0 {
				return nil
			}
			branches := compoundHashBranches(child, remaining, budget)
			if len(branches) == 0 {
				return nil
			}
			if op == "$or" {
				alternatives = append(alternatives, branches...)
			} else if !join(branches) {
				return nil
			}
		}
		if op == "$or" && !join(alternatives) {
			return nil
		}
	}
	return result
}

// HashUnion builds a candidate predicate only if every alternative can
// use a hash lookup. SQL OR emits overlapping rows once. The caller must
// discard any tentative planner state if the union fails.
func HashUnion(filter *types.Document, plan func(*types.Document) (string, []any, []string)) (string, []any, []string) {
	if !filter.Has("$or") && !filter.Has("$and") {
		return "", nil, nil
	}
	branches := HashBranches(filter, 32)
	if len(branches) < 2 {
		return "", nil, nil
	}
	var predicates, fields []string
	var args []any
	for _, branch := range branches {
		cond, values, keys := plan(branch)
		if cond == "" || len(args)+len(values) > 512 {
			return "", nil, nil
		}
		predicates = append(predicates, "("+cond+")")
		fields = append(fields, keys...)
		args = append(args, values...)
	}
	return "(" + strings.Join(predicates, " OR ") + ")", args, fields
}

func ordinaryUnionField(index IndexInfo) string {
	if len(index.Key) == 0 || index.Hidden || index.Sparse || index.Collation != nil || index.PartialFilterExpression != nil || index.TextOptions != nil {
		return ""
	}
	for _, key := range index.Key {
		if key.Hashed || key.Plane2D || key.Sphere2D || key.Text {
			return ""
		}
	}
	field := index.Key[0].Field
	for i, part := range strings.Split(field, ".") {
		if part == "" || strings.HasPrefix(part, "$") || strings.ContainsRune(part, 0) {
			return ""
		}
		// Array offsets may resolve to a different element from the one
		// matched by BSON traversal, even when SQL returns a non-null value.
		if _, err := strconv.Atoi(part); i > 0 && err == nil {
			return ""
		}
	}
	return field
}

// OrdinaryUnionValues selects equality operands with stable
// representations on ordinary indexes. Non-ID fields can also be arrays.
func OrdinaryUnionValues(index IndexInfo, branch *types.Document) (string, []any) {
	field := ordinaryUnionField(index)
	if field == "" {
		return "", nil
	}
	values := HashedEqualityValues(branch, field)
	if len(values) == 0 {
		return "", nil
	}
	for _, value := range values {
		switch v := value.(type) {
		case string:
			if strings.ContainsRune(v, 0) {
				return "", nil
			}
		case types.ObjectID:
		case int32, int64, float64, types.Decimal128:
			// Document identity keys do not canonicalize numeric types.
			if field == "_id" {
				return "", nil
			}
		default:
			return "", nil
		}
	}
	return field, values
}

// NumericUnion reports whether any member needs cross-type numeric matching.
func NumericUnion(values []any) bool {
	for _, value := range values {
		switch value.(type) {
		case int32, int64, float64, types.Decimal128:
			return true
		}
	}
	return false
}

// UnionPathCondition retains unresolved dotted paths. A SQL JSON member
// lookup stops at an intermediate array where BSON can match any element.
func UnionPathCondition(field, expr, condition string) string {
	if condition != "" && strings.ContainsRune(field, '.') {
		return "(" + condition + " OR " + expr + " IS NULL)"
	}
	return condition
}

// UnionRangeBound describes one necessary comparison. Keep the original
// value for ordered BSON keys and a wider endpoint for native SQL numbers.
type UnionRangeBound struct {
	Operator   string
	Value      any
	SQL        string
	Endpoint   float64
	Text       []byte
	Date       bool
	QuotedOnly bool
	AllFinite  bool
}

// OrdinaryUnionRange extracts positive comparisons from an expanded arm.
// Comparisons under negation and element matches stay in the BSON filter.
func OrdinaryUnionRange(index IndexInfo, branch *types.Document) (string, []UnionRangeBound) {
	field := ordinaryUnionField(index)
	if field == "" || field == "_id" {
		return "", nil
	}
	var bounds []UnionRangeBound
	var visit func(*types.Document)
	visit = func(doc *types.Document) {
		raw, _ := doc.Get(field)
		if ops, ok := raw.(*types.Document); ok && strings.HasPrefix(ops.Command(), "$") {
			for _, op := range ops.Keys() {
				var sql string
				switch op {
				case "$gt", "$gte":
					sql = ">="
				case "$lt", "$lte":
					sql = "<="
				default:
					continue
				}
				value := must.NotFail(ops.Get(op))
				var n float64
				var date bool
				switch v := value.(type) {
				case string, types.Symbol, types.ObjectID:
					var text string
					switch x := value.(type) {
					case string:
						text = x
					case types.Symbol:
						text = string(x)
					case types.ObjectID:
						text = primitive.ObjectID(x).Hex()
					}
					bounds = append(bounds, UnionRangeBound{Operator: op, Value: value, SQL: sql, Text: []byte(text)})
					continue
				case int32:
					n = float64(v)
				case int64:
					n = float64(v)
				case float64:
					n = v
				case types.Decimal128:
					n, _ = strconv.ParseFloat(v.String(), 64)
				case time.Time:
					n = float64(v.UnixMilli())
					date = true
				default:
					continue
				}
				if math.IsNaN(n) || math.IsInf(n, 0) {
					// NaN matches only NaN on inclusive comparisons. A bound
					// beyond binary64 either admits every finite JSON number
					// or none. Decimal128 and nonfinite doubles are quoted.
					quotedOnly := math.IsNaN(n) || math.IsInf(n, 1) && sql == ">=" || math.IsInf(n, -1) && sql == "<="
					bounds = append(bounds, UnionRangeBound{Operator: op, Value: value, QuotedOnly: quotedOnly, AllFinite: !quotedOnly})
					continue
				}
				// JSON renderers and SQL casts can round differently. Widen
				// the candidate interval and leave strict comparisons to BSON.
				direction := math.Inf(1)
				if sql == ">=" {
					direction = math.Inf(-1)
				}
				n = math.Nextafter(n, direction)
				if math.IsInf(n, 0) {
					bounds = append(bounds, UnionRangeBound{Operator: op, Value: value, AllFinite: true})
					continue
				}
				bounds = append(bounds, UnionRangeBound{Operator: op, Value: value, SQL: sql, Endpoint: n, Date: date})
			}
		}
		children, _ := doc.Get("$and")
		if arr, ok := children.(*types.Array); ok {
			for i := range arr.Len() {
				if child, ok := must.NotFail(arr.Get(i)).(*types.Document); ok {
					visit(child)
				}
			}
		}
	}
	visit(branch)
	if len(bounds) == 0 {
		return "", nil
	}
	return field, bounds
}

// UnionTextRange compares decoded strings and hexadecimal ObjectIDs in
// byte order. Arrays remain candidates even if different elements satisfy
// the endpoints. A scalar matching a text bound must be text-like, so
// other comparisons can be left to the BSON matcher.
func UnionTextRange(bounds []UnionRangeBound, decoded string, marker func() string) (string, []any) {
	var checks []string
	var args []any
	for _, bound := range bounds {
		if bound.Text == nil {
			continue
		}
		checks = append(checks, decoded+" "+bound.SQL+" "+marker())
		args = append(args, bound.Text)
	}
	return strings.Join(checks, " AND "), args
}

// UnionNumericArms decides which SJSON representations can match before
// allocating placeholders. A quoted-only bound rules out finite scalar
// numbers even if a different bound would normally need a SQL parameter.
func UnionNumericArms(bounds []UnionRangeBound) (finite, quoted bool) {
	finite = true
	for _, bound := range bounds {
		finite = finite && !bound.QuotedOnly
		quoted = quoted || !bound.Date
	}
	return finite, quoted
}
