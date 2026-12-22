// Copyright 2026 FerretDB contributors.
// SPDX-License-Identifier: Apache-2.0

package common

import (
	"strings"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// ValidateProfileFilter checks every branch before installing a filter that
// will run on other clients' operations. Never evaluate arbitrary expressions.
func ValidateProfileFilter(filter *types.Document) error {
	if err := validateProfileClauses(filter); err != nil {
		return err
	}
	return ValidateMatchFilter(filter)
}

func unsupportedProfileFilter() error {
	return handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "Unsupported profiling filter")
}

func validateProfileClauses(filter *types.Document) error {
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
				if err := validateProfileClauses(branch); err != nil {
					return err
				}
			}
		case "$sampleRate":
			if _, err := parseSampleRate(value); err != nil {
				return err
			}
		case "$expr":
			if err := validateProfileExpression(value); err != nil {
				return err
			}
			if _, err := operators.NewExpr(filter, "$expr"); err != nil {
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
				return unsupportedProfileFilter()
			case *types.Document:
				if isFieldQueryExpression(v) {
					if err := validateProfilePredicates(v); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

func validateProfilePredicates(doc *types.Document) error {
	for _, op := range doc.Keys() {
		arg := must.NotFail(doc.Get(op))
		switch op {
		case "$ne":
			if _, ok := arg.(types.Regex); ok {
				return unsupportedProfileFilter()
			}
		case "$nin":
			if !validPartialFilterOperator("$in", arg) {
				return unsupportedProfileFilter()
			}
		case "$exists":
			if _, ok := arg.(bool); !ok {
				return unsupportedProfileFilter()
			}
		case "$not":
			inner, ok := arg.(*types.Document)
			if !ok || inner.Len() == 0 {
				return unsupportedProfileFilter()
			}
			if err := validateProfilePredicates(inner); err != nil {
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

// Restrict expressions to scalar operations on the redacted profile record.
// Check nested operands before calling the expression parser, which can fold constants.
func validateProfileExpression(value any) error {
	switch v := value.(type) {
	case *types.Document:
		if v.Len() != 1 {
			return unsupportedProfileFilter()
		}
		op := v.Command()
		switch op {
		case "$literal", "$const":
			return nil
		case "$eq", "$ne", "$gt", "$gte", "$lt", "$lte", "$cmp", "$and", "$or", "$not",
			"$add", "$subtract", "$multiply", "$divide", "$mod", "$ifNull", "$abs", "$isNumber", "$type":
			return validateProfileExpression(must.NotFail(v.Get(op)))
		default:
			return unsupportedProfileFilter()
		}
	case *types.Array:
		for i := range v.Len() {
			if err := validateProfileExpression(must.NotFail(v.Get(i))); err != nil {
				return err
			}
		}
	case string:
		path, ref := strings.CutPrefix(v, "$")
		if !ref {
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
