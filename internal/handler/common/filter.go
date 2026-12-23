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

package common

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/commonpath"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// ValidateGraphLookupFilter checks traversal predicates without evaluating
// expressions or depending on the contents of the foreign collection.
func ValidateGraphLookupFilter(filter *types.Document) error {
	return validateQueryFilter(filter, func(any) error {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "$text is not allowed in this context")
	})
}

// ValidateGeoNearFilter checks query syntax before geospatial index planning.
func ValidateGeoNearFilter(filter *types.Document, hasTextIndex bool) error {
	return validateQueryFilter(filter, func(operand any) error {
		if _, _, err := parseTextFilter(operand, 4); err != nil {
			return err
		}
		if !hasTextIndex {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrIndexNotFound, "text index required for $text query")
		}
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "text and geoNear not allowed in same query")
	})
}

func validateQueryFilter(filter *types.Document, validateText func(any) error) error {
	for _, key := range filter.Keys() {
		value := must.NotFail(filter.Get(key))
		switch key {
		case "$and", "$or", "$nor":
			branches, ok := value.(*types.Array)
			if !ok || branches.Len() == 0 {
				return handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "$and/$or/$nor must be a nonempty array")
			}
			for i := range branches.Len() {
				branch, ok := must.NotFail(branches.Get(i)).(*types.Document)
				if !ok {
					return handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "$and/$or/$nor entries need to be full objects")
				}
				if err := validateQueryFilter(branch, validateText); err != nil {
					return err
				}
			}
		case "$jsonSchema":
			if _, err := matchJSONSchema(context.Background(), value, nil); err != nil {
				return err
			}
		case "$text":
			return validateText(value)
		case "$where":
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, key+" is not allowed in this context")
		case "$expr":
			if err := validateGraphFilterExpression(value); err != nil {
				return err
			}
		case "$sampleRate":
			if _, err := parseSampleRate(value); err != nil {
				return err
			}
		default:
			switch {
			case strings.HasPrefix(key, "$"):
				if _, err := filterOperator(context.Background(), types.MakeDocument(0), key, value); err != nil {
					return err
				}
			default:
				switch value := value.(type) {
				case *types.Document:
					if isFieldQueryExpression(value) {
						if err := validateGraphFieldFilter(key, value); err != nil {
							return err
						}
					}
				case types.Regex:
					if _, err := filterFieldRegex(context.Background(), types.Null, value); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

// Validate each operator separately to avoid the matcher's normal short
// circuit when an earlier predicate would reject the probe document.
func validateGraphFieldFilter(field string, predicates *types.Document) error {
	probe := types.MakeDocument(0)
	for _, name := range predicates.Keys() {
		operand := must.NotFail(predicates.Get(name))
		switch name {
		case "$options":
			if !predicates.Has("$regex") {
				return handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "$options needs a $regex")
			}
			continue
		case "$not":
			if inner, ok := operand.(*types.Document); ok {
				if inner.Len() == 0 || !operators.IsOperator(inner) {
					return handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "$not needs a regex or a document with operators")
				}
				if err := validateGraphFieldFilter(field, inner); err != nil {
					return err
				}
				continue
			}
		case "$elemMatch":
			if inner, ok := operand.(*types.Document); ok {
				key := inner.Command()
				switch key {
				case "$and", "$or", "$nor", "$comment", "$expr", "$where", "$text", "$sampleRate":
					if err := checkElemMatchScope(inner); err != nil {
						return err
					}
					if err := ValidateGraphLookupFilter(inner); err != nil {
						return err
					}
				default:
					if strings.HasPrefix(key, "$") {
						if err := validateGraphFieldFilter(field, inner); err != nil {
							return err
						}
					} else if err := ValidateGraphLookupFilter(inner); err != nil {
						return err
					}
				}
				continue
			}
		}
		single := must.NotFail(types.NewDocument(name, operand))
		if name == "$regex" && predicates.Has("$options") {
			single.Set("$options", must.NotFail(predicates.Get("$options")))
		}
		if _, err := filterFieldExpr(context.Background(), probe, field, field, single); err != nil {
			return err
		}
	}
	return nil
}

func validateGraphFilterExpression(value any) error {
	switch value := value.(type) {
	case *types.Document:
		if operators.IsOperator(value) {
			if _, err := operators.NewOperator(value); err != nil {
				return handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, err.Error())
			}
			if value.Command() == "$literal" || value.Command() == "$const" {
				return nil
			}
		}
		for _, key := range value.Keys() {
			if err := validateGraphFilterExpression(must.NotFail(value.Get(key))); err != nil {
				return err
			}
		}
	case *types.Array:
		for i := range value.Len() {
			if err := validateGraphFilterExpression(must.NotFail(value.Get(i))); err != nil {
				return err
			}
		}
	}
	return nil
}

// FilterDocument returns true if given document satisfies given filter expression.
//
// Passed arguments must not be modified.
func FilterDocument(doc, filter *types.Document) (bool, error) {
	return FilterDocumentContext(context.Background(), doc, filter)
}

// FilterDocumentContext tests a filter with operation cancellation.
func FilterDocumentContext(ctx context.Context, doc, filter *types.Document) (bool, error) {
	iter := iterator.WithContext(ctx, filter.Iterator())
	defer iter.Close()

	for {
		filterKey, filterValue, err := iter.Next()
		if err != nil {
			if errors.Is(err, iterator.ErrIteratorDone) {
				return true, nil
			}

			return false, lazyerrors.Error(err)
		}

		// top-level filters are ANDed together
		var matches bool
		var trace *validationTrace
		if filterKey == "$expr" || filterKey == "$sampleRate" {
			trace, _ = ctx.Value(validationTraceKey{}).(*validationTrace)
		}
		if trace != nil {
			matches, err = trace.evaluate(ctx, doc, filter, filterKey, filterValue)
		} else {
			matches, err = filterDocumentPair(ctx, doc, filterKey, filterValue)
		}
		if err != nil {
			return false, lazyerrors.Error(err)
		}
		if !matches {
			return false, nil
		}
	}
}

// filterDocumentPair handles a single filter element key/value pair {filterKey: filterValue}.
func filterDocumentPair(ctx context.Context, doc *types.Document, filterKey string, filterValue any) (bool, error) {
	var vals []any
	filterSuffix := filterKey

	if strings.ContainsRune(filterKey, '.') {
		path, err := types.NewPathFromString(filterKey)
		if err != nil {
			return false, lazyerrors.Error(err)
		}

		filterSuffix = path.Suffix()

		if matched, handled, err := filterDottedPredicates(ctx, doc, path, filterValue); handled {
			return matched, err
		}

		// filter using dot notation returns the value by valid array index
		// or values for the given key in array's document
		if vals, err = commonpath.FindValues(doc, path, &commonpath.FindValuesOpts{
			FindArrayIndex:     true,
			FindArrayDocuments: true,
		}); err != nil {
			return false, lazyerrors.Error(err)
		}
	} else {
		if val, _ := doc.Get(filterKey); val != nil {
			vals = []any{val}
		}
	}

	if strings.HasPrefix(filterKey, "$") {
		// {$operator: filterValue}
		return filterOperator(ctx, doc, filterKey, filterValue)
	}

	switch filterValue := filterValue.(type) {
	case *types.Document:
		var docs []*types.Document
		for _, val := range vals {
			docs = append(docs, must.NotFail(types.NewDocument(filterSuffix, val)))
		}

		if len(docs) == 0 {
			// operators like $nin uses empty document to filter non-existent field
			docs = append(docs, types.MakeDocument(0))
		}

		// A path through an array of documents gives several values. A
		// negation - $ne, $nin, $not - holds only when it holds for every one
		// of them ({"a.b": {$ne: 1}} matches when NO element's b is 1); any
		// other operator holds when it holds for one. Each operator of the
		// expression is quantified on its own, and the expression is their AND.
		if len(docs) > 1 && isFieldQueryExpression(filterValue) {
			return filterQuantified(ctx, docs, filterKey, filterSuffix, filterValue)
		}

		for _, doc := range docs {
			// {field: {expr}} or {field: {document}}
			ok, err := filterFieldExpr(ctx, doc, filterKey, filterSuffix, filterValue)
			if err != nil {
				return false, err
			}

			if ok {
				return true, nil
			}
		}
	case types.NullType:
		if len(vals) == 0 {
			// comparing non-existent field with null returns true
			return true, nil
		}

		for _, val := range vals {
			if result := types.Compare(val, filterValue); result == types.Equal {
				return true, nil
			}
		}
	case types.Regex:
		for _, val := range vals {
			ok, err := filterFieldRegex(ctx, val, filterValue)
			if err != nil {
				return false, err
			}

			if ok {
				return true, nil
			}
		}
	default:
		for _, val := range vals {
			if matchesEquality(ctx, val, filterValue) {
				return true, nil
			}
		}
	}

	// If we got here, it means that none of the documents matched the filter.
	return false, nil
}

// matchesEquality matches an array operand against either the whole field
// array or an exact array element, without recursively flattening elements.
func matchesEquality(ctx context.Context, fieldValue, operand any) bool {
	fieldValue, operand = comparisonOperands(ctx, fieldValue, operand)
	switch operand.(type) {
	case *types.Array, *types.Document:
		if types.CompareForAggregation(fieldValue, operand) == types.Equal {
			return true
		}
		if array, ok := fieldValue.(*types.Array); ok {
			for i := range array.Len() {
				if types.CompareForAggregation(must.NotFail(array.Get(i)), operand) == types.Equal {
					return true
				}
			}
		}
		return false
	}
	return types.Compare(fieldValue, operand) == types.Equal
}

// filterOperator handles a top-level operator filter {$operator: filterValue}.
func filterOperator(ctx context.Context, doc *types.Document, operator string, filterValue any) (bool, error) {
	switch operator {
	case "$jsonSchema":
		return matchJSONSchema(ctx, filterValue, doc)
	case "$and":
		// {$and: [{expr1}, {expr2}, ...]}
		exprs, ok := filterValue.(*types.Array)
		if !ok {
			return false, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrBadValue,
				"$and must be an array",
				operator,
			)
		}

		if exprs.Len() == 0 {
			return false, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrBadValue,
				"$and/$or/$nor must be a nonempty array",
				operator,
			)
		}

		for i := 0; i < exprs.Len(); i++ {
			_, ok := must.NotFail(exprs.Get(i)).(*types.Document)
			if !ok {
				return false, handlererrors.NewCommandErrorMsgWithArgument(
					handlererrors.ErrBadValue,
					"$or/$and/$nor entries need to be full objects",
					operator,
				)
			}
		}

		for i := 0; i < exprs.Len(); i++ {
			expr := must.NotFail(exprs.Get(i)).(*types.Document)

			matches, err := FilterDocumentContext(ctx, doc, expr)
			if err != nil {
				return false, err
			}
			if !matches {
				return false, nil
			}
		}

		return true, nil

	case "$or":
		// {$or: [{expr1}, {expr2}, ...]}
		exprs, ok := filterValue.(*types.Array)
		if !ok {
			return false, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrBadValue,
				"$or must be an array",
				operator,
			)
		}

		if exprs.Len() == 0 {
			return false, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrBadValue,
				"$and/$or/$nor must be a nonempty array",
				operator,
			)
		}

		for i := 0; i < exprs.Len(); i++ {
			_, ok := must.NotFail(exprs.Get(i)).(*types.Document)
			if !ok {
				return false, handlererrors.NewCommandErrorMsgWithArgument(
					handlererrors.ErrBadValue,
					"$or/$and/$nor entries need to be full objects",
					operator,
				)
			}
		}

		for i := 0; i < exprs.Len(); i++ {
			expr := must.NotFail(exprs.Get(i)).(*types.Document)

			matches, err := FilterDocumentContext(ctx, doc, expr)
			if err != nil {
				return false, err
			}
			if matches {
				return true, nil
			}
		}

		return false, nil

	case "$nor":
		// {$nor: [{expr1}, {expr2}, ...]}
		exprs, ok := filterValue.(*types.Array)
		if !ok {
			return false, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrBadValue,
				"$nor must be an array",
				operator,
			)
		}

		if exprs.Len() == 0 {
			return false, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrBadValue,
				"$and/$or/$nor must be a nonempty array",
				operator,
			)
		}

		for i := 0; i < exprs.Len(); i++ {
			_, ok := must.NotFail(exprs.Get(i)).(*types.Document)
			if !ok {
				return false, handlererrors.NewCommandErrorMsgWithArgument(
					handlererrors.ErrBadValue,
					"$or/$and/$nor entries need to be full objects",
					operator,
				)
			}
		}

		for i := 0; i < exprs.Len(); i++ {
			expr := must.NotFail(exprs.Get(i)).(*types.Document)

			matches, err := FilterDocumentContext(ctx, doc, expr)
			if err != nil {
				return false, err
			}
			if matches {
				return false, nil
			}
		}

		return true, nil

	case "$comment":
		return true, nil

	case "$sampleRate":
		rate, err := parseSampleRate(filterValue)
		if err != nil {
			return false, err
		}
		return rate == 1 || rate != 0 && rand.Float64() < rate, nil

	case "$expr":
		return filterExprOperator(ctx, doc, must.NotFail(types.NewDocument(operator, filterValue)))

	case "$where":
		return filterWhereOperator(ctx, doc, filterValue)

	case "$text":
		return filterTextOperator(ctx, doc, filterValue)
	default:
		msg := fmt.Sprintf(
			`unknown top level operator: %s. `+
				`If you have a field name that starts with a '$' symbol, consider using $getField or $setField.`,
			operator,
		)

		return false, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue, msg, "$operator")
	}
}

// filterExprOperator uses $expr operator to allow usage of aggregation expression.
// It returns boolean indicating filter has matched.
//
// $expr is primary used by operators such as $gt and $cond which return boolean result.
// However, if non-boolean result is returned from processing aggregation expression,
// it returns false for null or zero value and true for all other values.
func filterExprOperator(ctx context.Context, doc, filter *types.Document) (bool, error) {
	v, err := evaluateFilterExpression(ctx, doc, filter)
	return err == nil && operators.IsTruthy(v), err
}

func evaluateFilterExpression(ctx context.Context, doc, filter *types.Document) (any, error) {
	// Profile predicates were validated at configuration time. Evaluate
	// only the selected conditional branch against the actual record.
	if _, ok := ctx.Value(profileFilterKey{}).(*ProfileFilter); ok {
		return operators.EvaluateProfileExpression(ctx, must.NotFail(filter.Get("$expr")), doc)
	}
	// TODO https://github.com/FerretDB/FerretDB/issues/3170
	op, err := operators.NewExprContext(ctx, filter, "$expr")
	if err != nil {
		return nil, err
	}

	v, err := operators.ProcessPreservingMissingContext(ctx, op, doc)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	return v, nil
}

// ValidateQueryPredicates checks expression syntax and constant failures
// before scanning, including logical branches that may never run. Ordinary
// selector values are data, even when they start with a dollar sign.
func ValidateQueryPredicates(ctx context.Context, filter *types.Document, checkWhere bool) error {
	return validatePredicates(ctx, filter, checkWhere, map[string]bool{})
}

// ValidateMatchPredicates checks $match after the pipeline has validated
// variable references in their own scope, including correlated lookups.
func ValidateMatchPredicates(ctx context.Context, filter *types.Document) error {
	return validatePredicates(ctx, filter, false, nil)
}

func validatePredicates(ctx context.Context, filter *types.Document, checkWhere bool, scope map[string]bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if filter == nil {
		return nil
	}
	for _, key := range filter.Keys() {
		switch key {
		case "$and", "$or", "$nor":
			branches, ok := must.NotFail(filter.Get(key)).(*types.Array)
			if !ok {
				continue
			}
			for i := range branches.Len() {
				branch, _ := must.NotFail(branches.Get(i)).(*types.Document)
				if err := validatePredicates(ctx, branch, checkWhere, scope); err != nil {
					return err
				}
			}
		case "$expr":
			value := must.NotFail(filter.Get(key))
			if scope != nil {
				if err := operators.ValidateExpressionVariables(value, scope); err != nil {
					return err
				}
			}
			if _, _, err := operators.ParseConstantExpression(ctx, value); err != nil {
				return err
			}
		case "$where":
			if !checkWhere {
				continue
			}

			code, err := whereSource(must.NotFail(filter.Get(key)))
			if err != nil {
				return err
			}
			if _, err := operators.CompileWhere(code); err != nil {
				return operators.JavaScriptError("$where compile failure", err)
			}
		}
	}
	return nil
}

func whereSource(value any) (string, error) {
	var code string
	switch v := value.(type) {
	case string:
		code = v
	case types.JavaScript:
		code = string(v)
	default:
		return "", handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "$where got bad type")
	}
	if code == "" {
		return "", handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "code for $where cannot be empty")
	}
	return code, nil
}

func filterWhereOperator(ctx context.Context, doc *types.Document, filterValue any) (bool, error) {
	code, err := whereSource(filterValue)
	if err != nil {
		return false, err
	}
	matches, err := operators.EvalWhere(ctx, code, doc)
	if err != nil {
		return false, operators.JavaScriptError("$where execution failure", err)
	}
	return matches, nil
}

func parseTextFilter(filterValue any, missingSearchCode handlererrors.ErrorCode) (string, textMatchOptions, error) {
	textDoc, ok := filterValue.(*types.Document)
	if !ok {
		return "", textMatchOptions{}, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrBadValue,
			"$text expects an object",
			"$text",
		)
	}

	searchVal, err := textDoc.Get("$search")
	if err != nil {
		return "", textMatchOptions{}, handlererrors.NewCommandErrorMsgWithArgument(
			missingSearchCode,
			"$search is required for $text",
			"$text",
		)
	}

	search, ok := searchVal.(string)
	if !ok {
		return "", textMatchOptions{}, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrTypeMismatch,
			fmt.Sprintf("$search had the wrong type. Expected string, found %s", handlerparams.AliasFromType(searchVal)),
			"$text",
		)
	}

	var options textMatchOptions

	if v, err := textDoc.Get("$caseSensitive"); err == nil {
		b, ok := v.(bool)
		if !ok {
			return "", textMatchOptions{}, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrTypeMismatch,
				"$caseSensitive must be a boolean",
				"$text",
			)
		}

		options.caseSensitive = b
	}

	// Language and diacritic options must have the proper BSON types.
	if v, err := textDoc.Get("$language"); err == nil {
		if _, ok := v.(string); !ok {
			return "", textMatchOptions{}, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrTypeMismatch,
				"$language must be a string",
				"$text",
			)
		}
	}

	if v, err := textDoc.Get("$diacriticSensitive"); err == nil {
		b, ok := v.(bool)
		if !ok {
			return "", textMatchOptions{}, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrTypeMismatch,
				"$diacriticSensitive must be a boolean",
				"$text",
			)
		}
		options.diacriticSensitive = b
	}

	return search, options, nil
}

// indexedSearchLanguage resolves the search language independently of a
// document's index language. A nil language keeps legacy unindexed matching.
func indexedSearchLanguage(ctx context.Context, spec *types.Document) (*textLanguage, error) {
	index := textIndex(ctx)
	if index == nil {
		return nil, nil
	}
	value, _ := spec.Get("$language")
	name, _ := value.(string)
	if name == "" {
		return index.defaultLanguage, nil
	}
	language := index.lookupLanguage(name)
	if language == nil {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "unsupported text search language: "+name)
	}
	return language, nil
}

func indexedSearchTerms(language *textLanguage, words, phrases []string, options textMatchOptions) ([]string, []string) {
	if language == nil {
		return words, phrases
	}
	var terms []string
	for _, word := range words {
		terms = append(terms, language.terms(word, options)...)
	}
	for i, phrase := range phrases {
		phrases[i] = options.normalizeDiacritics(phrase)
	}
	return terms, phrases
}

// filterTextOperator matches analyzed words and literal phrases against searchable fields.
func filterTextOperator(ctx context.Context, doc *types.Document, filterValue any) (bool, error) {
	search, options, err := parseTextFilter(filterValue, handlererrors.ErrBadValue)
	if err != nil {
		return false, err
	}
	language, err := indexedSearchLanguage(ctx, filterValue.(*types.Document))
	if err != nil {
		return false, err
	}
	options = options.forIndex(textIndex(ctx))
	posWords, posPhrases, negWords, negPhrases := parseTextSearch(search, language != nil)
	posWords, posPhrases = indexedSearchTerms(language, posWords, posPhrases, options)
	negWords, negPhrases = indexedSearchTerms(language, negWords, negPhrases, options)
	if language != nil && len(posWords) == 0 {
		return false, nil
	}
	texts := searchableText(ctx, doc, options)

	// A document containing any negated term/phrase is excluded.
	for _, w := range negWords {
		if containsWord(texts, w, options.caseSensitive, true) {
			return false, nil
		}
	}

	for _, p := range negPhrases {
		if containsPhrase(texts, p, options) {
			return false, nil
		}
	}

	// If there are no positive terms (only negations), the document matches
	// as long as it was not excluded above.
	if len(posWords) == 0 && len(posPhrases) == 0 {
		return true, nil
	}

	if language != nil {
		for _, phrase := range posPhrases {
			if !containsPhrase(texts, phrase, options) {
				return false, nil
			}
		}
	}

	for _, w := range posWords {
		if containsWord(texts, w, options.caseSensitive, options.caseSensitive) {
			return true, nil
		}
	}

	if language != nil {
		return false, nil
	}

	for _, p := range posPhrases {
		if containsPhrase(texts, p, options) {
			return true, nil
		}
	}

	return false, nil
}

// textSearchScore computes the score for the positive terms of a text filter.
func textSearchScore(ctx context.Context, doc *types.Document, textDoc *types.Document) (float64, error) {
	search, options, err := parseTextFilter(textDoc, handlererrors.ErrBadValue)
	if err != nil {
		return 0, err
	}
	options = options.forIndex(textIndex(ctx))

	language, err := indexedSearchLanguage(ctx, textDoc)
	if err != nil {
		return 0, err
	}
	posWords, posPhrases, _, _ := parseTextSearch(search, language != nil)
	if index := textIndex(ctx); index != nil {
		return indexedTextScore(searchableText(ctx, doc, textMatchOptions{}.forIndex(index)), language, index, posWords), nil
	}

	posWords, posPhrases = indexedSearchTerms(language, posWords, posPhrases, options)

	if len(posWords) == 0 && len(posPhrases) == 0 {
		return 1, nil
	}

	texts := searchableText(ctx, doc, options)

	var score float64

	for _, w := range posWords {
		score += float64(countWord(texts, w, options.caseSensitive))
	}

	for _, p := range posPhrases {
		score += float64(countPhrase(texts, p, options.caseSensitive))
	}

	return score, nil
}

// indexedTextScore adds each distinct positive term's contribution from each
// indexed string. Case and accent sensitivity determine matches separately.
func indexedTextScore(texts []weightedText, language *textLanguage, index *TextIndex, words []string) float64 {
	var terms []string
	seen := make(map[string]bool)
	for _, input := range words {
		for _, term := range language.terms(input, textMatchOptions{}.forIndex(index)) {
			if !seen[term] {
				terms = append(terms, term)
				seen[term] = true
			}
		}
	}

	var score float64
	for _, entry := range texts {
		var total int64
		for _, count := range entry.terms {
			total += count
		}
		for _, term := range terms {
			count := entry.terms[term]
			if count == 0 {
				continue
			}
			frequency := 2 - math.Ldexp(1, 1-int(count))
			contribution := frequency * (0.5 + 0.5*float64(count)/float64(total))
			if equalTextIgnoringASCIICase(entry.original, term) {
				contribution *= 1.1
			}
			score += float64(entry.weight) * contribution
		}
	}
	return score
}

// equalTextIgnoringASCIICase compares the original field with a scored term.
func equalTextIgnoringASCIICase(original, term string) bool {
	if len(original) != len(term) {
		return false
	}
	for i := 0; i < len(original); i++ {
		b := original[i]
		if b >= 'A' && b <= 'Z' {
			b += 'a' - 'A'
		}
		if b != term[i] {
			return false
		}
	}
	return true
}

// countWord counts how many times term appears as a whole word across texts.
// It is containsWord that keeps counting instead of returning at the first hit.
func countWord(texts []weightedText, term string, caseSensitive bool) int64 {
	if term == "" {
		return 0
	}

	if !caseSensitive {
		term = strings.ToLower(term)
	}

	var n int64

	for _, entry := range texts {
		if entry.terms != nil {
			n += entry.terms[term] * int64(entry.weight)
			continue
		}
		text := entry.value
		if !caseSensitive {
			text = strings.ToLower(text)
		}

		for _, word := range strings.FieldsFunc(text, isTextWordSeparator) {
			if word == term {
				n += int64(entry.weight)
			}
		}
	}

	return n
}

// countPhrase counts how many times phrase appears as a substring across texts.
// Occurrences are counted without overlapping, as strings.Count does.
func countPhrase(texts []weightedText, phrase string, caseSensitive bool) int64 {
	if phrase == "" {
		return 0
	}

	if !caseSensitive {
		phrase = strings.ToLower(phrase)
	}

	var n int64

	for _, entry := range texts {
		text := entry.value
		if !caseSensitive {
			text = strings.ToLower(text)
		}

		n += int64(strings.Count(text, phrase)) * int64(entry.weight)
	}

	return n
}

// parseTextSearch separates indexed query terms and literal phrase checks.
func parseTextSearch(search string, indexed bool) (posWords, posPhrases, negWords, negPhrases []string) {
	if !indexed {
		return parseUnindexedTextSearch(search)
	}

	negated, boundary := false, true
	phraseStart := -1
	for i := 0; i < len(search); {
		switch search[i] {
		case ' ', '\n', '\v', '\f', '\r':
			boundary = true
			i++
			continue
		case '-':
			if boundary && phraseStart < 0 {
				negated = true
			}
			i++
		case '"':
			if phraseStart < 0 {
				if boundary {
					negated = false
				}
				phraseStart = i + 1
			} else {
				if phraseStart < i {
					phrase := search[phraseStart:i]
					if negated {
						negPhrases = append(negPhrases, phrase)
					} else {
						posPhrases = append(posPhrases, phrase)
					}
				}
				phraseStart = -1
			}
			i++
		default:
			start := i
			for i < len(search) && !strings.ContainsRune(" \n\v\f\r-\"", rune(search[i])) {
				i++
			}
			if !negated || phraseStart < 0 {
				if boundary {
					negated = false
				}
				if negated {
					negWords = append(negWords, search[start:i])
				} else {
					posWords = append(posWords, search[start:i])
				}
			}
		}
		boundary = false
	}
	return posWords, posPhrases, negWords, negPhrases
}

// parseUnindexedTextSearch tokenizes a $text $search string into positive/negative words and
// phrases. Double-quoted runs become phrases; a leading '-' marks a term as negated.
func parseUnindexedTextSearch(search string) (posWords, posPhrases, negWords, negPhrases []string) {
	runes := []rune(search)
	i := 0

	for i < len(runes) {
		// skip whitespace
		if runes[i] == ' ' || runes[i] == '\t' || runes[i] == '\n' || runes[i] == '\r' {
			i++
			continue
		}

		negate := false
		if runes[i] == '-' {
			negate = true
			i++

			if i >= len(runes) {
				break
			}
		}

		if runes[i] == '"' {
			i++
			start := i

			for i < len(runes) && runes[i] != '"' {
				i++
			}

			phrase := string(runes[start:i])

			if i < len(runes) {
				i++ // skip closing quote
			}

			if phrase == "" {
				continue
			}

			if negate {
				negPhrases = append(negPhrases, phrase)
			} else {
				posPhrases = append(posPhrases, phrase)
			}

			continue
		}

		start := i
		for i < len(runes) && runes[i] != ' ' && runes[i] != '\t' && runes[i] != '\n' && runes[i] != '\r' {
			i++
		}

		word := string(runes[start:i])
		if word == "" {
			continue
		}

		if negate {
			negWords = append(negWords, word)
		} else {
			posWords = append(posWords, word)
		}
	}

	return posWords, posPhrases, negWords, negPhrases
}

// collectStrings recursively collects all string values from the given value into out.
func collectStrings(v any, out *[]weightedText) {
	switch v := v.(type) {
	case *types.Document:
		for _, k := range v.Keys() {
			collectStrings(must.NotFail(v.Get(k)), out)
		}
	case *types.Array:
		for i := 0; i < v.Len(); i++ {
			collectStrings(must.NotFail(v.Get(i)), out)
		}
	case string:
		*out = append(*out, weightedText{value: v, weight: 1})
	}
}

// isTextWordSeparator reports whether r separates words for $text matching.
func isTextWordSeparator(r rune) bool {
	return !unicode.IsLetter(r) && !unicode.IsDigit(r)
}

// containsWord reports whether term appears as a whole word in any of the texts.
func containsWord(texts []weightedText, term string, caseSensitive, checkPrefix bool) bool {
	if term == "" {
		return false
	}

	comparisonTerm := term
	if !caseSensitive {
		comparisonTerm = strings.ToLower(term)
	}

	for _, entry := range texts {
		if checkPrefix && entry.prefixTerms != nil {
			if entry.prefixTerms[term] {
				return true
			}
			continue
		}
		if entry.terms != nil {
			if entry.terms[term] > 0 {
				return true
			}
			continue
		}
		text := entry.value
		if !caseSensitive {
			text = strings.ToLower(text)
		}

		for _, word := range strings.FieldsFunc(text, isTextWordSeparator) {
			if word == comparisonTerm {
				return true
			}
		}
	}

	return false
}

// containsPhrase reports whether phrase appears as a contiguous substring in any of the texts.
func containsPhrase(texts []weightedText, phrase string, options textMatchOptions) bool {
	if phrase == "" {
		return false
	}

	if !options.caseSensitive {
		if options.basicTokenizer {
			phrase, _, _ = strings.Cut(phrase, "\x00")
		}
		phrase = options.foldCase(phrase)
	}

	for _, entry := range texts {
		text := entry.value
		if !options.caseSensitive {
			text = options.foldCase(text)
		}

		if strings.Contains(text, phrase) {
			return true
		}
	}

	return false
}

// filterFieldExpr handles {field: {expr}} or {field: {document}} filter.
func filterFieldExpr(ctx context.Context, doc *types.Document, filterKey, filterSuffix string, expr *types.Document) (bool, error) {
	return matchFieldExpression(ctx, doc, filterKey, filterSuffix, expr, false)
}

// singleElement binds value-form $elemMatch predicates to the selected
// BSON element. Only explicit array operators may inspect its contents.
func matchFieldExpression(ctx context.Context, doc *types.Document, filterKey, filterSuffix string, expr *types.Document, singleElement bool) (bool, error) {
	if !isFieldQueryExpression(expr) {
		fieldValue, err := doc.Get(filterSuffix)
		if err != nil {
			return false, nil
		}
		return matchesEquality(ctx, fieldValue, expr), nil
	}

	for _, exprKey := range expr.Keys() {
		if exprKey == "$options" {
			// handled by $regex
			continue
		}

		exprValue := must.NotFail(expr.Get(exprKey))

		fieldValue, err := doc.Get(filterSuffix)
		if err != nil {
			switch exprKey {
			case "$exists", "$not", "$elemMatch", "$type":
			default:
				// Set non-existent field to null for the operator
				// to compute result. The comparison treats non-existent
				// field on documents as equivalent.
				fieldValue = types.Null
			}
		}

		if !strings.HasPrefix(exprKey, "$") {
			return matchesEquality(ctx, fieldValue, expr), nil
		}

		if _, array := fieldValue.(*types.Array); singleElement && array {
			switch exprKey {
			case "$eq", "$ne", "$gt", "$gte", "$lt", "$lte":
				if _, regex := exprValue.(types.Regex); regex && exprKey != "$eq" {
					break // retain normal operand validation
				}
				found := matchesPositionalPredicate(ctx, exprKey, exprValue, []any{fieldValue})
				if found == (exprKey == "$ne") {
					return false, nil
				}
				continue
			case "$regex", "$mod", "$bitsAllClear", "$bitsAllSet", "$bitsAnyClear", "$bitsAnySet":
				// Validate the operand without traversing the selected array.
				fieldValue = types.Null
			case "$not":
				if _, regex := exprValue.(types.Regex); regex {
					fieldValue = types.Null
				}
			}
		}

		switch exprKey {
		case "$eq":
			if !matchesEquality(ctx, fieldValue, exprValue) {
				return false, nil
			}

		case "$ne":
			if _, regex := exprValue.(types.Regex); regex {
				return false, handlererrors.NewCommandErrorMsgWithArgument(
					handlererrors.ErrBadValue,
					"Can't have regex as arg to $ne.",
					exprKey,
				)
			}
			if matchesEquality(ctx, fieldValue, exprValue) {
				return false, nil
			}

		case "$gt":
			// {field: {$gt: exprValue}}
			if _, ok := exprValue.(types.Regex); ok {
				msg := fmt.Sprintf(`Can't have RegEx as arg to predicate over field '%s'.`, filterKey)
				return false, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue, msg, exprKey)
			}

			// Array and non-array comparison with $gt compares the non-array
			// value against the maximum value of the same BSON type value of the array.
			// Filter the array by only keeping the same type as the non-array value,
			// then find the maximum value from the array.
			// If array does not contain same BSON type, returns false.
			// All numbers are treated as the same type.
			// Example:
			// expr {v: {$gt: 42}}
			// value [{v: 40}, {v: 41.5}, {v: "foo"}, {v: nil}]
			// Above compares the maximum number of array 41.5 to the filter 42,
			// and results in Less. Other values "foo" and nil which are
			// not number type are not considered for $gt comparison.

			result := compareFilterOrder(ctx, fieldValue, exprValue, types.Descending)
			if result != types.Greater {
				return false, nil
			}

		case "$gte":
			// {field: {$gte: exprValue}}
			if _, ok := exprValue.(types.Regex); ok {
				msg := fmt.Sprintf(`Can't have RegEx as arg to predicate over field '%s'.`, filterKey)
				return false, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue, msg, exprKey)
			}

			// Array and non-array comparison with $gte compares the non-array
			// value against the maximum value of the same BSON type value of the array.
			// Filter the array by only keeping the same type as the non-array value,
			// then find the maximum value from the array.
			// If array does not contain same BSON type, returns false.
			// All numbers are treated as the same type.
			// Example:
			// expr {v: {$gte: 42}}
			// value [{v: 40}, {v: 41.5}, {v: "foo"}, {v: nil}]
			// Above compares the maximum number of array 41.5 to the filter 42,
			// and results in Less. Other values "foo" and nil which are
			// not number type are not considered for $gte comparison.
			result := compareFilterOrder(ctx, fieldValue, exprValue, types.Descending)
			if result != types.Equal && result != types.Greater {
				return false, nil
			}

		case "$lt":
			// {field: {$lt: exprValue}}
			if _, ok := exprValue.(types.Regex); ok {
				msg := fmt.Sprintf(`Can't have RegEx as arg to predicate over field '%s'.`, filterKey)
				return false, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue, msg, exprKey)
			}

			// Array and non-array comparison with $lt compares the non-array
			// value against the minimum value of the same BSON type value of the array.
			// Filter the array by only keeping the same type as the non-array value,
			// then find the minimum value from the array.
			// If array does not contain same BSON type, returns false.
			// All numbers are treated as the same type.
			// Example:
			// expr {v: {$gte: 42}}
			// value [{v: 40}, {v: 41.5}, {v: "foo"}, {v: nil}]
			// Above compares the minimum number of array 40 to the filter 42,
			// and results in Less. Other values "foo" and nil which are
			// not number type are not considered for $lt comparison.

			result := compareFilterOrder(ctx, fieldValue, exprValue, types.Ascending)
			if result != types.Less {
				return false, nil
			}

		case "$lte":
			// {field: {$lte: exprValue}}
			if _, ok := exprValue.(types.Regex); ok {
				msg := fmt.Sprintf(`Can't have RegEx as arg to predicate over field '%s'.`, filterKey)
				return false, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue, msg, exprKey)
			}

			// Array and non-array comparison with $lte compares the non-array
			// value against the minimum value of the same BSON type value of the array.
			// Filter the array by only keeping the same type as the non-array value,
			// then find the minimum value from the array.
			// If array does not contain same BSON type, returns false.
			// All numbers are treated as the same type.
			// Example:
			// expr {v: {$gte: 42}}
			// value [{v: 40}, {v: 41.5}, {v: "foo"}, {v: nil}]
			// Above compares the minimum number of array 40 to the filter 42,
			// and results in Less. Other values "foo" and nil which are
			// not number type are not considered for $lt comparison.

			result := compareFilterOrder(ctx, fieldValue, exprValue, types.Ascending)
			if result != types.Equal && result != types.Less {
				return false, nil
			}

		case "$in", "$nin":
			found, err := filterFieldMembership(ctx, fieldValue, exprValue, exprKey, singleElement)
			if err != nil || found != (exprKey == "$in") {
				return false, err
			}

		case "$not":
			// {field: {$not: {expr}}}
			switch exprValue := exprValue.(type) {
			case *types.Document:
				res, err := matchFieldExpression(ctx, doc, filterKey, filterSuffix, exprValue, singleElement)
				if res || err != nil {
					return false, err
				}
			case types.Regex:
				optionsAny, _ := expr.Get("$options")
				res, err := filterFieldExprRegex(ctx, fieldValue, exprValue, optionsAny)
				if res || err != nil {
					return false, err
				}
			default:
				return false, handlererrors.NewCommandErrorMsgWithArgument(
					handlererrors.ErrBadValue,
					"$not needs a regex or a document",
					exprKey,
				)
			}

		case "$regex":
			// {field: {$regex: exprValue}}
			optionsAny, _ := expr.Get("$options")
			res, err := filterFieldExprRegex(ctx, fieldValue, exprValue, optionsAny)
			if !res || err != nil {
				return false, err
			}

		case "$elemMatch":
			// {field: {$elemMatch: value}}
			res, err := filterFieldExprElemMatch(ctx, doc, filterKey, filterSuffix, exprValue)
			if !res || err != nil {
				return false, err
			}

		case "$size":
			// {field: {$size: value}}
			res, err := filterFieldExprSize(fieldValue, exprValue)
			if !res || err != nil {
				return false, err
			}

		case "$all":
			// {field: {$all: [value, another_value, ...]}}
			res, err := filterFieldExprAll(ctx, []*types.Document{doc}, filterKey, filterSuffix, exprValue)
			if !res || err != nil {
				return false, err
			}

		case "$bitsAllClear", "$bitsAllSet", "$bitsAnyClear", "$bitsAnySet":
			res, err := filterFieldBits(exprKey, fieldValue, exprValue)
			if !res || err != nil {
				return false, err
			}

		case "$geoWithin", "$within":
			region, err := parseGeoWithin(exprKey, exprValue)
			if err != nil {
				return false, err
			}
			if !region.contains(fieldValue) {
				return false, nil
			}

		case "$geoIntersects":
			query, err := parseGeoIntersects(exprValue)
			if err != nil {
				return false, err
			}
			if !query.matches(fieldValue) {
				return false, nil
			}

		case "$mod":
			// {field: {$mod: [divisor, remainder]}}
			res, err := filterFieldMod(fieldValue, exprValue)
			if !res || err != nil {
				return false, err
			}

		case "$exists":
			// {field: {$exists: value}}
			if (fieldValue != nil) != types.IsTruthy(exprValue) {
				return false, nil
			}

		case "$type":
			// {field: {$type: value}}
			res, err := filterFieldExprType(fieldValue, exprValue, !singleElement)
			if !res || err != nil {
				return false, err
			}

		default:
			return false, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrBadValue,
				fmt.Sprintf("unknown operator: %s", exprKey),
				"$operator",
			)
		}
	}

	return true, nil
}

// isFieldQueryExpression distinguishes operators from literal documents,
// including DBRefs, based on the first key.
func isFieldQueryExpression(doc *types.Document) bool {
	return strings.HasPrefix(doc.Command(), "$") && !(doc.Has("$ref") && doc.Has("$id"))
}

func membershipDocumentError(value any, operator string) error {
	if doc, ok := value.(*types.Document); ok && isFieldQueryExpression(doc) {
		return handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue,
			"cannot nest $ under $in", operator)
	}
	return nil
}

func filterFieldMembership(ctx context.Context, fieldValue, operand any, operator string, singleElement bool) (bool, error) {
	values, ok := operand.(*types.Array)
	if !ok {
		return false, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue,
			operator+" needs an array", operator)
	}
	_, array := fieldValue.(*types.Array)
	wholeArray := singleElement && array
	regexTarget := fieldValue
	if wholeArray {
		// Still compile regex operands, but never search inside this element.
		regexTarget = types.Null
	}
	for i := range values.Len() {
		value := must.NotFail(values.Get(i))
		if err := membershipDocumentError(value, operator); err != nil {
			return false, err
		}
		if regex, ok := value.(types.Regex); ok {
			matched, err := filterFieldRegex(ctx, regexTarget, regex)
			if matched || err != nil {
				return matched, err
			}
		} else if wholeArray {
			if types.CompareForAggregation(comparisonOperands(ctx, fieldValue, value)) == types.Equal {
				return true, nil
			}
		} else if matchesEquality(ctx, fieldValue, value) {
			return true, nil
		}
	}
	return false, nil
}

func compileFieldRegex(regex types.Regex) (*types.CompiledRegex, error) {
	for _, option := range regex.Options {
		if !slices.Contains([]rune{'i', 'm', 's', 'u', 'x'}, option) {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrBadRegexOption,
				fmt.Sprintf(" invalid flag in regex options: %c", option),
				"$options",
			)
		}
	}

	re, err := regex.Compile()
	if err != nil {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrRegexMissingParen,
			err.Error(),
			"$regex",
		)
	}

	return re, nil
}

// filterFieldRegex handles {field: /regex/} filter. Provides regular expression capabilities
// for matching strings and BSON symbols, including array elements.
func filterFieldRegex(ctx context.Context, fieldValue any, regex types.Regex) (bool, error) {
	profile, _ := ctx.Value(profileFilterKey{}).(*ProfileFilter)
	var re *types.CompiledRegex
	if profile != nil {
		re = profile.patterns[regex]
		if re == nil {
			return false, unsupportedProfileFilter()
		}
	} else {
		var err error
		re, err = compileFieldRegex(regex)
		if err != nil {
			return false, err
		}
	}
	matchString := re.MatchStringContext
	if profile != nil {
		matchString = re.MatchStringLimited
	}
	match := func(input string) (bool, error) {
		matched, err := matchString(ctx, input)
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if err != nil {
			return false, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue, err.Error(), "$regex")
		}
		return matched, nil
	}

	matchValue := func(value any) (bool, error) {
		switch value := value.(type) {
		case string:
			return match(value)
		case types.Symbol:
			return match(string(value))
		case types.Regex:
			return types.Compare(value, regex) == types.Equal, nil
		default:
			return false, nil
		}
	}
	if array, ok := fieldValue.(*types.Array); ok {
		for i := range array.Len() {
			if matched, err := matchValue(must.NotFail(array.Get(i))); matched || err != nil {
				return matched, err
			}
		}
		return false, nil
	}
	return matchValue(fieldValue)
}

// filterFieldExprRegex handles {field: {$regex: regexValue, $options: optionsValue}} filter.
func filterFieldExprRegex(ctx context.Context, fieldValue any, regexValue, optionsValue any) (bool, error) {
	regex, err := fieldRegex(regexValue, optionsValue)
	if err != nil {
		return false, err
	}
	return filterFieldRegex(ctx, fieldValue, regex)
}

func fieldRegex(regexValue, optionsValue any) (types.Regex, error) {
	var options string
	if optionsValue != nil {
		var ok bool
		if options, ok = optionsValue.(string); !ok {
			return types.Regex{}, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrBadValue,
				"$options has to be a string",
				"$options",
			)
		}
	}

	switch regexValue := regexValue.(type) {
	case string:
		regex := types.Regex{
			Pattern: regexValue,
			Options: options,
		}
		return regex, nil

	case types.Regex:
		if options != "" {
			if regexValue.Options != "" {
				return types.Regex{}, handlererrors.NewCommandErrorMsg(
					handlererrors.ErrRegexOptions,
					"options set in both $regex and $options",
				)
			}
			regexValue.Options = options
		}
		return regexValue, nil

	default:
		return types.Regex{}, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrBadValue,
			"$regex has to be a string",
			"$regex",
		)
	}
}

// filterFieldExprSize handles {field: {$size: sizeValue}} filter.
func filterFieldExprSize(fieldValue any, sizeValue any) (bool, error) {
	size, err := handlerparams.GetWholeNumberParam(sizeValue)
	if err != nil {
		switch err {
		case handlerparams.ErrUnexpectedType:
			return false, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrBadValue,
				fmt.Sprintf(`Failed to parse $size. Expected a number in: $size: %s`, types.FormatAnyValue(sizeValue)),
				"$size",
			)
		case handlerparams.ErrNotWholeNumber:
			return false, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrBadValue,
				fmt.Sprintf(`Failed to parse $size. Expected an integer: $size: %s`, types.FormatAnyValue(sizeValue)),
				"$size",
			)
		case handlerparams.ErrInfinity:
			return false, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrBadValue,
				fmt.Sprintf(
					`Failed to parse $size. Cannot represent as a 64-bit integer: $size: %s`,
					types.FormatAnyValue(sizeValue),
				),
				"$size",
			)
		default:
			return false, err
		}
	}

	if size < 0 {
		return false, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrBadValue,
			fmt.Sprintf(
				`Failed to parse $size. Expected a non-negative number in: $size: %s`,
				types.FormatAnyValue(sizeValue),
			),
			"$size",
		)
	}

	arr, ok := fieldValue.(*types.Array)
	if !ok {
		return false, nil
	}

	if arr.Len() != int(size) {
		return false, nil
	}

	return true, nil
}

// parseAllMode validates the structure of $all and distinguishes a list of
// $elemMatch conditions from a list of equality and regex operands.
func parseAllMode(query *types.Array) (bool, error) {
	elementMode := false
	if query.Len() > 0 {
		first, _ := must.NotFail(query.Get(0)).(*types.Document)
		elementMode = first.Command() == "$elemMatch"
	}
	for i := range query.Len() {
		operand := must.NotFail(query.Get(i))
		entry, _ := operand.(*types.Document)
		if elementMode {
			if entry.Command() != "$elemMatch" {
				return false, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue,
					"$all/$elemMatch has to be consistent", "$all")
			}
			condition, ok := must.NotFail(entry.Get("$elemMatch")).(*types.Document)
			if !ok {
				return false, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue,
					"$elemMatch needs an Object", "$elemMatch")
			}
			if err := checkElemMatchScope(condition); err != nil {
				return false, err
			}
			continue
		}
		switch entry.Command() {
		case "$eq", "$ne", "$lt", "$lte", "$gt", "$gte", "$in", "$nin", "$exists", "$type", "$size",
			"$all", "$elemMatch", "$mod", "$regex", "$options", "$not", "$bitsAnySet", "$bitsAnyClear",
			"$bitsAllSet", "$bitsAllClear", "$geoWithin", "$within", "$geoIntersects", "$near", "$nearSphere":
			return false, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue,
				"no $ expressions in $all", "$all")
		}
	}
	return elementMode, nil
}

// filterFieldExprAll requires each member to match independently. A dotted
// path can supply a different candidate field value for each member.
func filterFieldExprAll(ctx context.Context, docs []*types.Document, filterKey, filterSuffix string, allValue any) (bool, error) {
	query, ok := allValue.(*types.Array)
	if !ok {
		return false, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue, "$all needs an array", "$all")
	}
	if query.Len() == 0 {
		return false, nil
	}
	elementMode, err := parseAllMode(query)
	if err != nil {
		return false, err
	}
	for i := range query.Len() {
		operand := must.NotFail(query.Get(i))
		if elementMode {
			operand = must.NotFail(operand.(*types.Document).Get("$elemMatch"))
		}
		var matched bool
		for _, doc := range docs {
			if elementMode {
				matched, err = filterFieldExprElemMatch(ctx, doc, filterKey, filterSuffix, operand)
			} else {
				value, getErr := doc.Get(filterSuffix)
				if getErr != nil {
					value = types.Null
				}
				if regex, ok := operand.(types.Regex); ok {
					matched, err = filterFieldRegex(ctx, value, regex)
				} else {
					matched = matchesEquality(ctx, value, operand)
				}
			}
			if err != nil {
				return false, err
			}
			if matched {
				break
			}
		}
		if !matched {
			return false, nil
		}
	}
	return true, nil
}

// filterFieldBits evaluates a bit predicate on a scalar or an immediate array element.
func filterFieldBits(operator string, fieldValue, maskValue any) (bool, error) {
	mask, err := getBinaryMaskParam(operator, maskValue)
	if err != nil {
		return false, err
	}
	if array, ok := fieldValue.(*types.Array); ok {
		for i := range array.Len() {
			if matchFieldBits(operator, must.NotFail(array.Get(i)), mask) {
				return true, nil
			}
		}
		return false, nil
	}
	return matchFieldBits(operator, fieldValue, mask), nil
}

func matchFieldBits(operator string, value any, mask bitQueryMask) bool {
	var anySet, anyClear bool
	if data, ok := value.(types.Binary); ok {
		anySet, anyClear = matchBinaryMask(data.B, mask)
	} else {
		number, integral, ok := types.NumericInt64Ceiling(value)
		if !ok || !integral {
			return false
		}
		anySet = uint64(number)&mask.numeric != 0
		anyClear = ^uint64(number)&mask.numeric != 0
	}
	switch operator {
	case "$bitsAllClear":
		return !anySet
	case "$bitsAllSet":
		return !anyClear
	case "$bitsAnyClear":
		return anyClear
	default:
		return anySet
	}
}

func matchBinaryMask(data []byte, mask bitQueryMask) (anySet, anyClear bool) {
	if mask.positions != nil {
		for _, position := range mask.positions {
			index := position / 8
			set := index < int64(len(data)) && data[index]&(1<<(position%8)) != 0
			anySet = anySet || set
			anyClear = anyClear || !set
			if anySet && anyClear {
				break
			}
		}
		return anySet, anyClear
	}

	expected := mask.bytes
	if expected == nil {
		var numeric [8]byte
		binary.LittleEndian.PutUint64(numeric[:], mask.numeric)
		expected = numeric[:]
	}
	for i, bits := range expected {
		var value byte
		if i < len(data) {
			value = data[i]
		}
		anySet = anySet || value&bits != 0
		anyClear = anyClear || ^value&bits != 0
		if anySet && anyClear {
			break
		}
	}
	return anySet, anyClear
}

// filterFieldMod handles {field: {$mod: [divisor, remainder]}} filter.
func filterFieldMod(fieldValue, exprValue any) (bool, error) {
	arr, ok := exprValue.(*types.Array)
	if !ok {
		return false, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue, "$mod needs an array", "$mod")
	}
	if arr.Len() < 2 {
		return false, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrBadValue,
			`malformed mod, not enough elements`,
			"$mod",
		)
	}
	if arr.Len() > 2 {
		return false, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrBadValue,
			`malformed mod, too many elements`,
			"$mod",
		)
	}

	var divisor, remainder int64
	switch d := must.NotFail(arr.Get(0)).(type) {
	case float64:
		if math.IsNaN(d) || math.IsInf(d, 0) {
			return false, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrBadValue,
				`malformed mod, divisor value is invalid :: caused by :: `+`Unable to coerce NaN/Inf to integral type`,
				"$mod",
			)
		}

		d = math.Trunc(d)
		if d >= float64(math.MaxInt64) || d < float64(math.MinInt64) {
			return false, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrBadValue,
				`malformed mod, divisor value is invalid :: caused by :: `+`Out of bounds coercing to integral value`,
				"$mod",
			)
		}

		divisor = int64(d)

	case int32:
		divisor = int64(d)

	case int64:
		divisor = d

	default:
		return false, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrBadValue,
			`malformed mod, divisor not a number`,
			"$mod",
		)
	}

	switch r := must.NotFail(arr.Get(1)).(type) {
	case float64:
		if math.IsNaN(r) || math.IsInf(r, 0) {
			return false, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrBadValue,
				`malformed mod, remainder value is invalid :: caused by :: `+
					`Unable to coerce NaN/Inf to integral type`, "$mod",
			)
		}

		r = math.Trunc(r)

		if r >= float64(math.MaxInt64) || r < float64(math.MinInt64) {
			return false, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrBadValue,
				`malformed mod, remainder value is invalid :: caused by :: `+
					`Out of bounds coercing to integral value`, "$mod",
			)
		}

		remainder = int64(r)

	case int32:
		remainder = int64(r)

	case int64:
		remainder = r

	default:
		return false, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrBadValue,
			`malformed mod, remainder not a number`,
			"$mod",
		)
	}

	if divisor == 0 {
		return false, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrBadValue,
			`divisor cannot be 0`,
			"$mod",
		)
	}

	if array, ok := fieldValue.(*types.Array); ok {
		for i := range array.Len() {
			if matchesModulo(must.NotFail(array.Get(i)), divisor, remainder) {
				return true, nil
			}
		}
		return false, nil
	}
	return matchesModulo(fieldValue, divisor, remainder), nil
}

func matchesModulo(value any, divisor, remainder int64) bool {
	// $mod truncates fractional doubles toward zero before matching.
	if v, ok := value.(float64); ok {
		value = math.Trunc(v)
	}
	field, err := handlerparams.GetWholeNumberParam(value)
	return err == nil && field%divisor == remainder
}

// parseQueryTypeCodes validates every member before matching a field value.
func parseQueryTypeCodes(operand any) ([]handlerparams.TypeCode, error) {
	if array, ok := operand.(*types.Array); ok {
		if array.Len() == 0 {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrFailedToParse,
				"$type must match at least one type", "$type")
		}
		codes := make([]handlerparams.TypeCode, 0, array.Len())
		for i := range array.Len() {
			code, err := parseQueryTypeCode(must.NotFail(array.Get(i)))
			if err != nil {
				return nil, err
			}
			codes = append(codes, code)
		}
		return codes, nil
	}
	code, err := parseQueryTypeCode(operand)
	if err != nil {
		return nil, err
	}
	return []handlerparams.TypeCode{code}, nil
}

func parseQueryTypeCode(value any) (handlerparams.TypeCode, error) {
	switch value := value.(type) {
	case string:
		if value == "missing" {
			return 0, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue,
				"'missing' is not a legal type name. To query for non-existence of a field, use {$exists:false}.", "$type")
		}
		return handlerparams.ParseTypeCode(value)
	case int32, int64, float64, types.Decimal128:
		number, integral, ok := types.NumericInt64Ceiling(value)
		if ok && integral && number >= math.MinInt32 && number <= math.MaxInt32 && number != int64(handlerparams.TypeCodeNumber) {
			if number == 0 {
				return 0, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue,
					"Invalid numerical type code: 0. Instead use {$exists:false}.", "$type")
			}
			return handlerparams.NewTypeCode(int32(number))
		}
		return 0, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue,
			fmt.Sprintf("Invalid numerical type code: %v", value), "$type")
	default:
		return 0, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrTypeMismatch,
			"type must be represented as a number or a string", "$type")
	}
}

func filterFieldExprType(fieldValue, exprValue any, traverseArray bool) (bool, error) {
	codes, err := parseQueryTypeCodes(exprValue)
	if err != nil {
		return false, err
	}
	return matchesQueryTypes(fieldValue, codes, traverseArray)
}

func matchesQueryTypes(value any, codes []handlerparams.TypeCode, traverseArray bool) (bool, error) {
	for _, code := range codes {
		matched, err := filterFieldValueByTypeCode(value, code, traverseArray)
		if matched || err != nil {
			return matched, err
		}
	}
	return false, nil
}

// filterFieldValueByTypeCode filters fieldValue by given type code.
func filterFieldValueByTypeCode(fieldValue any, code handlerparams.TypeCode, traverseArray bool) (bool, error) {
	// check types.Array elements for match to given code.
	if array, ok := fieldValue.(*types.Array); ok && traverseArray && code != handlerparams.TypeCodeArray {
		for i := 0; i < array.Len(); i++ {
			value, _ := array.Get(i)

			// Skip embedded arrays.
			if _, ok := value.(*types.Array); ok {
				continue
			}

			res, err := filterFieldValueByTypeCode(value, code, false)
			if err != nil {
				return false, err
			}

			if res {
				return true, nil
			}
		}
	}

	switch code {
	case handlerparams.TypeCodeArray:
		if _, ok := fieldValue.(*types.Array); !ok {
			return false, nil
		}
	case handlerparams.TypeCodeObject:
		if _, ok := fieldValue.(*types.Document); !ok {
			return false, nil
		}
	case handlerparams.TypeCodeDouble:
		if _, ok := fieldValue.(float64); !ok {
			return false, nil
		}
	case handlerparams.TypeCodeJavaScriptWithScope:
		_, ok := fieldValue.(types.CodeWithScope)
		return ok, nil
	case handlerparams.TypeCodeDBPointer:
		_, ok := fieldValue.(types.DBPointer)
		return ok, nil
	case handlerparams.TypeCodeJavaScript:
		_, ok := fieldValue.(types.JavaScript)
		return ok, nil
	case handlerparams.TypeCodeSymbol:
		_, ok := fieldValue.(types.Symbol)
		return ok, nil
	case handlerparams.TypeCodeString:
		if _, ok := fieldValue.(string); !ok {
			return false, nil
		}
	case handlerparams.TypeCodeBinData:
		if _, ok := fieldValue.(types.Binary); !ok {
			return false, nil
		}
	case handlerparams.TypeCodeObjectID:
		if _, ok := fieldValue.(types.ObjectID); !ok {
			return false, nil
		}
	case handlerparams.TypeCodeBool:
		if _, ok := fieldValue.(bool); !ok {
			return false, nil
		}
	case handlerparams.TypeCodeDate:
		if _, ok := fieldValue.(time.Time); !ok {
			return false, nil
		}
	case handlerparams.TypeCodeUndefined:
		if _, ok := fieldValue.(types.UndefinedType); !ok {
			return false, nil
		}
	case handlerparams.TypeCodeNull:
		if _, ok := fieldValue.(types.NullType); !ok {
			return false, nil
		}
	case handlerparams.TypeCodeRegex:
		if _, ok := fieldValue.(types.Regex); !ok {
			return false, nil
		}
	case handlerparams.TypeCodeInt:
		if _, ok := fieldValue.(int32); !ok {
			return false, nil
		}
	case handlerparams.TypeCodeTimestamp:
		if _, ok := fieldValue.(types.Timestamp); !ok {
			return false, nil
		}
	case handlerparams.TypeCodeLong:
		if _, ok := fieldValue.(int64); !ok {
			return false, nil
		}
	case handlerparams.TypeCodeNumber:
		// The number alias matches every BSON numeric type.
		switch fieldValue.(type) {
		case float64, int32, int64, types.Decimal128:
			return true, nil
		default:
			return false, nil
		}
	case handlerparams.TypeCodeDecimal:
		_, ok := fieldValue.(types.Decimal128)
		return ok, nil
	case handlerparams.TypeCodeMinKey:
		_, ok := fieldValue.(types.MinKeyType)
		return ok, nil
	case handlerparams.TypeCodeMaxKey:
		_, ok := fieldValue.(types.MaxKeyType)
		return ok, nil
	default:
		return false, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrBadValue,
			fmt.Sprintf(`Unknown type name alias: %s`, code.String()),
			"$type",
		)
	}

	return true, nil
}

// filterFieldExprElemMatch handles {field: {$elemMatch: value}}.
// Returns false if doc value is not an array.
func filterFieldExprElemMatch(ctx context.Context, doc *types.Document, filterKey, filterSuffix string, exprValue any) (bool, error) {
	expr, ok := exprValue.(*types.Document)
	if !ok {
		return false, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrBadValue,
			"$elemMatch needs an Object",
			"$elemMatch",
		)
	}

	value, _ := doc.Get(filterSuffix)
	arr, _ := value.(*types.Array)
	index, err := firstElemMatch(ctx, arr, expr, filterKey, filterSuffix)
	return index >= 0, err
}

// firstElemMatch returns the index of the first matching array element, or -1.
// Queries and projections use the same element matcher.
func firstElemMatch(ctx context.Context, arr *types.Array, expr *types.Document, filterKey, filterSuffix string) (int, error) {
	if err := checkElemMatchScope(expr); err != nil {
		return -1, err
	}
	// A leading field or a pathless logical operator describes a document.
	// Otherwise the predicates apply directly to one array element.
	first := expr.Command()
	fieldForm := !strings.HasPrefix(first, "$") || first == "$and" || first == "$or" || first == "$nor" || first == "$comment"
	probe := types.MakeDocument(1)
	for i := 0; i < arr.Len(); i++ {
		element := must.NotFail(arr.Get(i))
		var matched bool
		var err error
		if fieldForm {
			switch element := element.(type) {
			case *types.Document:
				matched, err = FilterDocumentContext(ctx, element, expr)
			case *types.Array:
				// BSON arrays also have document keys for their indexes.
				indexed := types.MakeDocument(element.Len())
				for j := 0; j < element.Len(); j++ {
					indexed.Set(strconv.Itoa(j), must.NotFail(element.Get(j)))
				}
				matched, err = FilterDocumentContext(ctx, indexed, expr)
			}
		} else {
			probe.Set(filterSuffix, element)
			matched, err = matchFieldExpression(ctx, probe, filterKey, filterSuffix, expr, true)
		}
		if err != nil {
			return -1, err
		}
		if matched {
			return i, nil
		}
	}
	return -1, nil
}

// checkElemMatchScope rejects top-level-only operators even in logical branches
// that would not be visited during element matching.
func checkElemMatchScope(expr *types.Document) error {
	for _, key := range expr.Keys() {
		switch key {
		case "$text", "$where", "$expr", "$sampleRate":
			return handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue,
				fmt.Sprintf("%s can only be applied to the top-level document", key), "$elemMatch")
		case "$and", "$or", "$nor":
			if branches, ok := must.NotFail(expr.Get(key)).(*types.Array); ok {
				for i := 0; i < branches.Len(); i++ {
					if branch, ok := must.NotFail(branches.Get(i)).(*types.Document); ok {
						if err := checkElemMatchScope(branch); err != nil {
							return err
						}
					}
				}
			}
		}
	}
	return nil
}

// negationOperators hold for a multi-valued path only when they hold for every value.
var negationOperators = []string{"$ne", "$nin", "$not"}

// filterQuantified evaluates each operator of expr over docs - every value for a
// negation, any value otherwise - and ANDs them. $options travels with $regex.
func filterQuantified(ctx context.Context, docs []*types.Document, filterKey, filterSuffix string, expr *types.Document) (bool, error) {
	for _, k := range expr.Keys() {
		if k == "$options" && expr.Has("$regex") {
			continue
		}

		if k == "$all" {
			matched, err := filterFieldExprAll(ctx, docs, filterKey, filterSuffix, must.NotFail(expr.Get(k)))
			if !matched || err != nil {
				return false, err
			}
			continue
		}

		sub := must.NotFail(types.NewDocument(k, must.NotFail(expr.Get(k))))
		if k == "$regex" && expr.Has("$options") {
			sub.Set("$options", must.NotFail(expr.Get("$options")))
		}

		if len(docs) == 0 {
			switch k {
			case "$size", "$mod", "$bitsAllClear", "$bitsAllSet", "$bitsAnyClear", "$bitsAnySet":
				// Validate the operand even when no path value can match.
				_, err := filterFieldExpr(ctx, types.MakeDocument(0), filterKey, filterSuffix, sub)
				return false, err
			}
		}

		every := slices.Contains(negationOperators, k)
		matched := every

		for _, doc := range docs {
			ok, err := filterFieldExpr(ctx, doc, filterKey, filterSuffix, sub)
			if err != nil {
				return false, err
			}

			if every && !ok {
				matched = false
				break
			}

			if !every && ok {
				matched = true
				break
			}
		}

		if !matched {
			return false, nil
		}
	}

	return true, nil
}
