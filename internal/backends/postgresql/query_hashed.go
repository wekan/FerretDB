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
	"strings"
	"time"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/indexbounds"
	"github.com/FerretDB/FerretDB/internal/backends/postgresql/metadata"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// hashedWhere uses the expression index to find candidates. The original filter
// still runs in Go, including the comparison that eliminates hash collisions.
func hashedWhere(p *metadata.Placeholder, schema string, indexes metadata.Indexes, filter *types.Document, hinted bool) (string, []any, []string) {
	condition, args, fields := singleHashWhere(p, schema, indexes, filter, hinted)
	if condition != "" || hinted || len(indexes) < 2 || filter.Len() == 0 {
		return condition, args, fields
	}
	next := *p
	usedHash := false
	condition, args, fields = backends.HashUnion(filter, func(branch *types.Document) (string, []any, []string) {
		cond, values, keys := singleHashWhere(&next, schema, indexes, branch, false)
		if cond != "" {
			usedHash = true
			return cond, values, keys
		}
		for _, idx := range indexes {
			field, terms := backends.OrdinaryUnionValues(idx.BackendInfo(), branch)
			if field == "" {
				field, bounds := backends.OrdinaryUnionRange(idx.BackendInfo(), branch)
				if field != "" {
					sql, args := unionRangeCondition(&next, field, bounds)
					return sql, args, []string{field}
				}
				continue
			}
			if strings.ContainsRune(field, '.') || backends.NumericUnion(terms) {
				sql, args := hashedPrefixWhere(&next, field, terms)
				if sql == "" {
					return "", nil, nil
				}
				expr := metadata.IndexFieldExpr(field)
				return backends.UnionPathCondition(field, expr, "("+sql+" OR ("+expr+" >= '[null]'::jsonb AND "+expr+" < '{}'::jsonb))"), args, []string{field}
			}
			var predicates []string
			var args []any
			for _, term := range terms {
				sql, parameters, ok := filterEqualIndexed(&next, field, term)
				if !ok {
					return "", nil, nil
				}
				predicates = append(predicates, sql)
				args = append(args, parameters...)
			}
			return "(" + strings.Join(predicates, " OR ") + ")", args, []string{field}
		}
		return "", nil, nil
	})
	if !usedHash {
		return "", nil, nil
	}
	if condition != "" {
		*p = next
	}
	return condition, args, fields
}

func singleHashWhere(p *metadata.Placeholder, schema string, indexes metadata.Indexes, filter *types.Document, hinted bool) (string, []any, []string) {
	if filter.Len() == 0 {
		return "", nil, nil
	}
	for _, index := range indexes {
		if index.Hidden {
			continue
		}
		next := *p
		var clauses, fields []string
		var args []any
		for _, key := range index.Key {
			values := backends.HashedEqualityValues(filter, key.Field)
			// A hint can scan the hash buckets across unconstrained prefixes.
			// Keep any non-equality condition in the residual filter.
			if hinted && !key.Hashed && len(values) == 0 {
				continue
			}
			if len(values) == 0 || len(args)+len(values) > 512 {
				break
			}
			fields = append(fields, key.Field)
			if !key.Hashed {
				condition, prefixArgs := hashedPrefixWhere(&next, key.Field, values)
				if condition == "" {
					break
				}
				clauses = append(clauses, condition)
				args = append(args, prefixArgs...)
				continue
			}

			hashes := backends.ScalarEqualityHashes(values)
			if len(hashes) == 0 || len(args)+len(hashes) > 512 {
				break
			}
			expr := metadata.HashedIndexExpr(schema, key.Field, index.Key)
			clauses = append(clauses, hashedLookupCondition(&next, expr, len(hashes)))
			*p = next
			return strings.Join(clauses, " AND "), append(args, hashes...), fields
		}
	}
	return "", nil, nil
}

func hashedPrefixWhere(p *metadata.Placeholder, field string, values []any) (string, []any) {
	var args []any
	var null, numeric, decimal bool
	var tags []string
	for _, raw := range values {
		value, tag := backends.HashPrefixJSON(raw)
		if tag != "" {
			tags = append(tags, tag)
			continue
		}
		switch v := value.(type) {
		case string:
			if strings.ContainsRune(v, 0) {
				return "", nil
			}
		case types.ObjectID, bool, time.Time, types.Timestamp:
		case types.Binary:
			if len(v.B) == 0 {
				// SJSON can encode an empty binary payload as either null or "".
				args = append(args, "null", `""`)
				continue
			}
		case types.Decimal128:
			decimal = true
			continue
		case int32, int64, float64:
			numeric = true
			var ok bool
			args, ok = backends.AppendNumericEqualityJSON(args, value)
			if !ok {
				return "", nil
			}
			continue
		case types.NullType:
			null = true
			continue
		default:
			return "", nil
		}
		encoded, err := sjson.MarshalJSONBValue(value)
		if err != nil {
			return "", nil
		}
		args = append(args, string(encoded))
	}

	expr := metadata.IndexFieldExpr(field)
	var clauses []string
	if null {
		args = append(args, "null")
	}
	if len(args) != 0 {
		clauses = append(clauses, hashedLookupCondition(p, expr, len(args)))
	}
	if null {
		clauses = append(clauses, expr+" IS NULL")
	}
	if numeric || decimal {
		clauses = append(clauses, metadata.IndexFieldTypeExpr(field)+backends.HashedNumericTypeCondition(decimal))
	}
	if len(tags) > 0 {
		clauses = append(clauses, metadata.IndexFieldTypeExpr(field)+" IN ("+strings.Join(tags, ",")+")")
	}
	if len(clauses) == 0 {
		return "", nil
	}
	return "(" + strings.Join(clauses, " OR ") + ")", args
}

func hashedLookupCondition(p *metadata.Placeholder, expr string, count int) string {
	if count == 1 {
		return expr + " = " + p.Next()
	}
	params := make([]string, count)
	for i := range params {
		params[i] = p.Next()
	}
	return expr + " IN (" + strings.Join(params, ", ") + ")"
}

// prepareIndexedRead keeps the resolved hint and exact BSON bounds aligned
// with the optional SQL equality and range predicates used by Query and Explain.
func (c *collection) prepareIndexedRead(p *metadata.Placeholder, meta *metadata.Collection, filter *types.Document,
	hint any, min, max *types.Document, ordered, useHashEquality bool,
) (string, []any, *types.Document, *indexbounds.Bounds, error) {
	predicate, bounds, hinted, err := c.readIndex(meta.Indexes, hint, min, max, ordered, filter)
	if err != nil {
		return "", nil, nil, nil, err
	}
	var hashes string
	var hashArgs []any
	if useHashEquality {
		indexes := meta.Indexes
		if hinted != nil {
			indexes = metadata.Indexes{*hinted}
		}
		var fields []string
		hashes, hashArgs, fields = hashedWhere(p, c.dbName, indexes, filter, hinted != nil)
		filter = backends.WithoutHashedIndexFields(filter, fields)
	}

	where, args, err := c.prepareReadWhere(p, filter)
	if err != nil {
		return "", nil, nil, nil, err
	}
	where = appendIndexPredicate(where, predicate)
	where = appendIndexPredicate(where, hashes)
	args = append(hashArgs, args...)
	prefix, hashField := bounds.HashedSeekPrefix()
	if hinted != nil && hashField != "" {
		next := *p
		var predicates []string
		var operands []any
		for _, field := range prefix.Keys() {
			value := must.NotFail(prefix.Get(field))
			condition, values := hashedPrefixWhere(&next, field, []any{value})
			if condition != "" {
				predicates = append(predicates, condition)
				operands = append(operands, values...)
			}
		}
		expr := metadata.HashedIndexExpr(c.dbName, hashField, hinted.Key)
		if seek, values := bounds.HashedSeek(expr, next.Next); seek != "" {
			*p = next
			where = appendIndexPredicate(where, strings.Join(append(predicates, seek), " AND "))
			args = append(args, operands...)
			return where, append(args, values...), filter, bounds, nil
		}
	}
	seek, seekArgs := indexRangePredicate(p, bounds, c.r.BytewiseJSONB())
	where = appendIndexPredicate(where, seek)
	return where, append(args, seekArgs...), filter, bounds, nil
}

// Keep arrays even when no individual element satisfies both bounds.
// Quoted payloads can represent Decimal128 or nonfinite doubles.
func unionRangeCondition(p *metadata.Placeholder, field string, bounds []backends.UnionRangeBound) (string, []any) {
	expr := metadata.IndexFieldExpr(field)
	decoded := "convert_to((" + expr + ") #>> '{}', 'UTF8')"
	if checks, args := backends.UnionTextRange(bounds, decoded, p.Next); checks != "" {
		text := "(" + expr + " >= '\"\"'::jsonb AND " + expr + " < '0'::jsonb AND " + checks + ")"
		array := "(" + expr + " >= '[null]'::jsonb AND " + expr + " < '{}'::jsonb)"
		return backends.UnionPathCondition(field, expr, "("+text+" OR "+array+" OR ("+expr+") ? '$nul')"), args
	}
	var checks []string
	var args []any
	finite, quoted := backends.UnionNumericArms(bounds)
	for _, bound := range bounds {
		if !finite || bound.AllFinite {
			continue
		}
		checks = append(checks, expr+" "+bound.SQL+" "+p.Next()+"::jsonb")
		args = append(args, string(must.NotFail(sjson.MarshalJSONBValue(bound.Endpoint))))
	}
	arms := []string{"(" + expr + " >= '[null]'::jsonb AND " + expr + " < '{}'::jsonb)"}
	if finite {
		if len(checks) == 0 {
			checks = append(checks, "jsonb_typeof("+expr+") = 'number'")
		}
		arms = append(arms, "("+strings.Join(checks, " AND ")+")")
	}
	if quoted {
		arms = append(arms, "("+expr+" >= '\"\"'::jsonb AND "+expr+" < '0'::jsonb)")
	}
	return backends.UnionPathCondition(field, expr, "("+strings.Join(arms, " OR ")+")"), args
}
