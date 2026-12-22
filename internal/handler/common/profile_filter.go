// Copyright 2026 FerretDB contributors.
// SPDX-License-Identifier: Apache-2.0

package common

import (
	"context"
	"strings"
	"time"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// ProfileFilter holds the immutable predicate and its precompiled patterns.
type ProfileFilter struct {
	doc          *types.Document
	patterns     map[types.Regex]*types.CompiledRegex
	count, bytes int
	scoped       bool
}
type profileFilterKey struct{}

// CompileProfileFilter validates all branches before publishing a filter.
func CompileProfileFilter(filter *types.Document) (*ProfileFilter, error) {
	p := new(ProfileFilter)
	if err := p.validateProfileClauses(filter); err != nil {
		return nil, err
	}
	if err := ValidateMatchFilter(filter); err != nil {
		return nil, err
	}
	p.doc = filter.DeepCopy()
	p.doc.Freeze()
	return p, nil
}

// Document returns the original BSON predicate for profile status replies.
func (p *ProfileFilter) Document() *types.Document { return p.doc.DeepCopy() }

// Match shares one deadline across all patterns and array elements.
func (p *ProfileFilter) Match(ctx context.Context, doc *types.Document) (bool, error) {
	if p.scoped || len(p.patterns) > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 10*time.Millisecond)
		defer cancel()
	}
	ctx = context.WithValue(ctx, profileFilterKey{}, p)
	return FilterDocumentContext(ctx, doc, p.doc)
}

func (p *ProfileFilter) addRegex(regex types.Regex) error {
	p.count++
	p.bytes += len(regex.Pattern) + len(regex.Options)
	if p.count > 32 || p.bytes > 4096 {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "Profiling filters allow up to 32 regular expressions and 4096 total pattern and option bytes")
	}
	if p.patterns[regex] != nil {
		return nil
	}
	re, err := compileFieldRegex(regex)
	if err != nil {
		return err
	}
	if p.patterns == nil {
		p.patterns = make(map[types.Regex]*types.CompiledRegex)
	}
	p.patterns[regex] = re
	return nil
}

func unsupportedProfileFilter() error {
	return handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "Unsupported profiling filter")
}

func (p *ProfileFilter) validateProfileClauses(filter *types.Document) error {
	for _, field := range filter.Keys() {
		value := must.NotFail(filter.Get(field))
		switch field {
		case "$and", "$or", "$nor":
			branches, ok := value.(*types.Array)
			if !ok || branches.Len() == 0 {
				return unsupportedProfileFilter()
			}
			for i := range branches.Len() {
				branch, ok := must.NotFail(branches.Get(i)).(*types.Document)
				if !ok {
					return unsupportedProfileFilter()
				}
				if err := p.validateProfileClauses(branch); err != nil {
					return err
				}
			}
		case "$sampleRate":
			if _, err := parseSampleRate(value); err != nil {
				return err
			}
		case "$expr":
			if err := p.validateProfileExpression(value); err != nil {
				return err
			}
			// Validate syntax without evaluating branches against a nil record.
			if err := validateGraphFilterExpression(value); err != nil {
				return err
			}
			// MongoDB accepts these names at installation. Some have no
			// runtime binding in a profiler, even on a replica set.
			scope := map[string]bool{
				"ROOT": true, "CURRENT": true, "SEARCH_META": true, "REMOVE": true,
				"NOW": true, "CLUSTER_TIME": true, "USER_ROLES": true, "JS_SCOPE": true,
			}
			if err := operators.ValidateExpressionVariables(value, scope); err != nil {
				return err
			}
		default:
			if strings.HasPrefix(field, "$") {
				return unsupportedProfileFilter()
			}
			if err := validateProfilePath(field); err != nil {
				return err
			}
			switch v := value.(type) {
			case types.Regex:
				if err := p.addRegex(v); err != nil {
					return err
				}
			case *types.Document:
				if isFieldQueryExpression(v) {
					if err := p.validateProfilePredicates(v); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

func (p *ProfileFilter) validateProfilePredicates(doc *types.Document) error {
	for _, op := range doc.Keys() {
		arg := must.NotFail(doc.Get(op))
		switch op {
		case "$ne":
			if _, ok := arg.(types.Regex); ok {
				return unsupportedProfileFilter()
			}
		case "$in", "$nin", "$all":
			values, ok := arg.(*types.Array)
			if !ok {
				return unsupportedProfileFilter()
			}
			for i := range values.Len() {
				switch v := must.NotFail(values.Get(i)).(type) {
				case types.Regex:
					if err := p.addRegex(v); err != nil {
						return err
					}
				case *types.Document:
					if v.Has("$elemMatch") {
						return unsupportedProfileFilter()
					}
				}
			}
		case "$options":
			if !doc.Has("$regex") {
				return handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "$options needs a $regex")
			}
		case "$regex":
			options, _ := doc.Get("$options")
			re, err := fieldRegex(arg, options)
			if err != nil {
				return err
			}
			if err := p.addRegex(re); err != nil {
				return err
			}
		case "$exists":
			if _, ok := arg.(bool); !ok {
				return unsupportedProfileFilter()
			}
		case "$not":
			if regex, ok := arg.(types.Regex); ok {
				if err := p.addRegex(regex); err != nil {
					return err
				}
				continue
			}
			inner, ok := arg.(*types.Document)
			if !ok || inner.Len() == 0 {
				return unsupportedProfileFilter()
			}
			if err := p.validateProfilePredicates(inner); err != nil {
				return err
			}
		case "$size":
			if _, err := filterFieldExprSize(nil, arg); err != nil {
				return err
			}
		case "$mod":
			if _, err := filterFieldMod(int32(0), arg); err != nil {
				return err
			}
		case "$geoWithin", "$within", "$geoIntersects":
			continue // ValidateMatchFilter validates the geometry.
		default:
			if !validPartialFilterOperator(op, arg) {
				return unsupportedProfileFilter()
			}
		}
	}
	return nil
}

// Restrict expressions to approved operations on the redacted profile record.
// Check nested operands before calling the expression parser, which can fold constants.
func (p *ProfileFilter) validateProfileExpression(value any) error {
	switch v := value.(type) {
	case *types.Document:
		// Named $cond arguments, $switch options and individual branches
		// are documents. Inspect every value, including unreachable branches.
		// The expression parser checks the operator-specific option names.
		if v.Len() == 0 || !strings.HasPrefix(v.Command(), "$") {
			for _, key := range v.Keys() {
				if strings.HasPrefix(key, "$") {
					return unsupportedProfileFilter()
				}
				if err := p.validateProfileExpression(must.NotFail(v.Get(key))); err != nil {
					return err
				}
			}
			return nil
		}
		if v.Len() != 1 {
			return unsupportedProfileFilter()
		}
		op := v.Command()
		switch op {
		case "$literal", "$const":
			return nil
		case "$let", "$map", "$filter", "$reduce":
			p.scoped = true
			return p.validateProfileExpression(must.NotFail(v.Get(op)))
		case "$eq", "$ne", "$gt", "$gte", "$lt", "$lte", "$cmp", "$and", "$or", "$not",
			"$add", "$subtract", "$multiply", "$divide", "$mod", "$ifNull", "$abs", "$isNumber", "$type",
			"$cond", "$switch", "$round", "$trunc", "$ceil", "$floor",
			"$in", "$isArray", "$size", "$arrayElemAt", "$first", "$last", "$indexOfArray",
			"$concat", "$strcasecmp", "$strLenBytes", "$strLenCP", "$substrBytes", "$substrCP",
			"$toLower", "$toUpper", "$indexOfBytes", "$indexOfCP",
			"$convert", "$toBool", "$toDate", "$toDecimal", "$toDouble", "$toInt", "$toLong", "$toObjectId", "$toString", "$toUUID",
			"$dateAdd", "$dateSubtract", "$dateDiff", "$dateTrunc", "$dateFromParts", "$dateToParts", "$dateFromString", "$dateToString",
			"$year", "$month", "$week", "$dayOfYear", "$dayOfMonth", "$dayOfWeek", "$isoDayOfWeek", "$isoWeek", "$isoWeekYear",
			"$hour", "$minute", "$second", "$millisecond":
			return p.validateProfileExpression(must.NotFail(v.Get(op)))
		default:
			return unsupportedProfileFilter()
		}
	case *types.Array:
		for i := range v.Len() {
			if err := p.validateProfileExpression(must.NotFail(v.Get(i))); err != nil {
				return err
			}
		}
	case string:
		path, ref := strings.CutPrefix(v, "$")
		if !ref {
			return nil
		}
		if variable, ok := strings.CutPrefix(path, "$"); ok {
			name, field, nested := strings.Cut(variable, ".")
			if nested && (name == "ROOT" || name == "CURRENT") {
				return validateProfilePath(field)
			}
			// Validate lexical scope after walking the complete expression.
			return nil
		}
		return validateProfilePath(path)
	}
	return nil
}

func validateProfilePath(path string) error {
	field, _, _ := strings.Cut(path, ".")
	switch field {
	case "_id", "ts", "ns", "command", "op", "millis", "ok", "errCode", "errName", "errMsg",
		"planSummary", "execStats", "cursorid", "cursorExhausted", "nreturned", "ninserted", "ndeleted",
		"nMatched", "nModified", "nUpserted", "docsExamined", "keysExamined", "indexesUsed",
		"nCandidatesRead", "nJournalRecordsExamined":
		return nil
	default:
		return handlererrors.NewCommandErrorMsg(4910200, "No such field (or fields) available for profile filter: "+field)
	}
}
