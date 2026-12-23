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

package handler

import (
	"context"
	"fmt"
	"maps"
	"math"
	"strings"

	"github.com/cockroachdb/apd/v3"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/indexcollation"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/stages"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// aggregationWriteStage identifies a top-level write stage and checks its position.
func aggregationWriteStage(stage *types.Document, last bool) (string, error) {
	if !stage.Has("$out") && !stage.Has("$merge") {
		return "", nil
	}
	if stage.Len() != 1 {
		return "", handlererrors.NewCommandErrorMsg(handlererrors.ErrStageInvalid,
			"A pipeline stage specification object must contain exactly one field.")
	}
	name := stage.Command()
	if !last {
		return "", handlererrors.NewCommandErrorMsg(handlererrors.ErrStageMustBeLast,
			name+" can only be the final stage in the pipeline")
	}
	return name, nil
}

// validateAggregationWriteTarget checks options and reads index metadata when required.
func (h *Handler) validateAggregationWriteTarget(ctx context.Context, stage string, target any, command, collation *types.Document) error {
	var err error
	switch value := target.(type) {
	case string:
		err = validateExplainTargetCollection(stage, value)
	case *types.Document:
		if stage == "$merge" {
			return h.validateExplainMerge(ctx, value, command, collation)
		}
		err = validateExplainTargetNamespace(stage, "$out", value)
	default:
		if stage == "$out" {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrOutTargetType,
				fmt.Sprintf("$out only supports a string or object argument, but found %s", handlerparams.AliasFromType(value)))
		}
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch,
			fmt.Sprintf("$merge requires a string or object argument, but found %s", handlerparams.AliasFromType(value)))
	}
	if err != nil {
		return err
	}
	db, collection := aggregateWriteNamespace(must.NotFail(command.Get("$db")).(string), target)
	action := "update"
	if stage == "$out" {
		action = "remove"
	}
	return authorizeAggregationTarget(ctx, stage, db, collection, command, "insert", action)
}

// aggregateWriteNamespace resolves a validated string or document target.
func aggregateWriteNamespace(db string, target any) (string, string) {
	if name, ok := target.(string); ok {
		return db, name
	}
	spec := target.(*types.Document)
	if value, err := spec.Get("db"); err == nil {
		db = value.(string)
	}
	return db, must.NotFail(spec.Get("coll")).(string)
}

func validateAggregationWriteDatabase(stage, db string) error {
	switch db {
	case "admin", "config", "local":
		code := handlererrors.ErrorCode(31320)
		if stage == "$out" {
			code = 31321
		}
		return handlererrors.NewCommandErrorMsg(code, stage+" cannot target internal database "+db)
	default:
		return nil
	}
}

// validateExplainTargetNamespace parses the document forms of $out and $merge.into.
func validateExplainTargetNamespace(stage, prefix string, doc *types.Document) error {
	var collection, database string
	for _, key := range doc.Keys() {
		value := must.NotFail(doc.Get(key))
		if key != "db" && key != "coll" {
			if stage == "$out" && key == "timeseries" {
				if value == types.Null {
					continue
				}
				opts, presence, err := decodeTimeSeriesOptions(stage, value)
				if err != nil {
					return err
				}
				if presence.granularity {
					if _, err := timeSeriesGranularitySpan(stage, opts.Granularity); err != nil {
						return err
					}
				}
				continue
			}
			return unknownExplainWriteField(prefix + "." + key)
		}
		name, ok := value.(string)
		if !ok {
			return explainWriteFieldType(prefix+"."+key, value, "string")
		}
		if key == "db" {
			database = name
		} else {
			collection = name
		}
	}

	if stage == "$out" {
		for _, required := range []string{"coll", "db"} {
			if !doc.Has(required) {
				return missingExplainWriteField(prefix + "." + required)
			}
		}
	} else if collection == "" {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrMergeMissingCollection,
			"$merge 'into' field must specify a 'coll' that is not empty, null or undefined")
	}
	if doc.Has("db") && (database == "" || strings.ContainsRune(database, 0)) {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidNamespace, "Invalid "+stage+" target database")
	}
	return validateExplainTargetCollection(stage, collection)
}

func validateExplainTargetCollection(stage, collection string) error {
	if collection == "" || strings.ContainsRune(collection, 0) {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidNamespace, "Invalid "+stage+" target collection")
	}
	if strings.HasPrefix(collection, "system.") {
		code := handlererrors.ErrMergeSystemCollection
		if stage == "$out" {
			code = handlererrors.ErrOutSystemCollection
		}
		return handlererrors.NewCommandErrorMsg(code, fmt.Sprintf("Cannot %s to special collection: %s", stage, collection))
	}
	return nil
}

// validateExplainMerge validates the destination, merge keys, and mode combinations.
func (h *Handler) validateExplainMerge(ctx context.Context, spec, command, collation *types.Document) error {
	matched, notMatched := "merge", "insert"
	var let *types.Document
	var matchedPipeline *types.Array
	var keys map[string]struct{}
	for _, key := range spec.Keys() {
		value := must.NotFail(spec.Get(key))
		switch key {
		case "into":
			var err error
			switch target := value.(type) {
			case string:
				err = validateExplainTargetCollection("$merge", target)
			case *types.Document:
				err = validateExplainTargetNamespace("$merge", "into", target)
			default:
				err = handlererrors.NewCommandErrorMsg(handlererrors.ErrMergeIntoType,
					fmt.Sprintf("$merge 'into' field must be either a string or an object, but found %s", handlerparams.AliasFromType(value)))
			}
			if err != nil {
				return err
			}
		case "on":
			var err error
			if keys, err = parseExplainMergeKeys(value); err != nil {
				return err
			}
		case "whenMatched":
			switch mode := value.(type) {
			case string:
				switch mode {
				case "replace", "keepExisting", "merge", "fail":
					matched = mode
				default:
					return invalidExplainMergeMode("whenMatched", mode)
				}
			case *types.Array:
				matched, matchedPipeline = "pipeline", mode
			default:
				return handlererrors.NewCommandErrorMsg(handlererrors.ErrMergeWhenMatchedType,
					fmt.Sprintf("$merge 'whenMatched' field must be either a string or an array, but found %s", handlerparams.AliasFromType(value)))
			}
		case "whenNotMatched":
			mode, ok := value.(string)
			if !ok {
				return explainWriteFieldType("$merge.whenNotMatched", value, "string")
			}
			switch mode {
			case "insert", "discard", "fail":
				notMatched = mode
			default:
				return invalidExplainMergeMode("$merge.whenNotMatched", mode)
			}
		case "let":
			var ok bool
			if let, ok = value.(*types.Document); !ok {
				return explainWriteFieldType("$merge.let", value, "object")
			}
		default:
			return unknownExplainWriteField("$merge." + key)
		}
	}
	if !spec.Has("into") {
		return missingExplainWriteField("$merge.into")
	}

	if (matched == "fail" && notMatched != "insert") || (matched == "keepExisting" && notMatched == "fail") {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrMergeModeCombination,
			fmt.Sprintf("Combination of $merge modes 'whenMatched: %s' and 'whenNotMatched: %s' is not supported", matched, notMatched))
	}
	if let != nil {
		if matched != "pipeline" {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrMergeLetMode,
				fmt.Sprintf("Cannot use 'let' variables with 'whenMatched: %s' mode", matched))
		}
		if value, err := let.Get("new"); err == nil && value != "$$ROOT" {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrMergeReservedNew,
				"'let' may not define a value for the reserved 'new' variable other than '$$ROOT'")
		}
	}
	if matchedPipeline != nil {
		if err := validateExplainMergePipeline(ctx, matchedPipeline, let, command, notMatched == "insert"); err != nil {
			return err
		}
	}
	target := must.NotFail(spec.Get("into"))
	database, collection := aggregateWriteNamespace(must.NotFail(command.Get("$db")).(string), target)
	var actions []string
	if matched != "fail" {
		actions = append(actions, "update")
	}
	if notMatched == "insert" {
		actions = append(actions, "insert")
	}
	if err := authorizeAggregationTarget(ctx, "$merge", database, collection, command, actions...); err != nil {
		return err
	}
	if len(keys) != 0 {
		if err := h.validateExplainMergeIndex(ctx, database, collection, keys, collation); err != nil {
			return err
		}
	}
	return nil
}

// validateExplainMergePipeline parses the matched pipeline without executing
// its stages or substituting values for variables supplied by source documents.
func validateExplainMergePipeline(ctx context.Context, pipeline *types.Array, let, command *types.Document, insert bool) error {
	outer := map[string]bool{
		"ROOT": true, "CURRENT": true, "REMOVE": true, "NOW": true,
		"CLUSTER_TIME": true, "SEARCH_META": true, "USER_ROLES": true,
		"DESCEND": true, "PRUNE": true, "KEEP": true,
	}
	if raw, _ := command.Get("let"); raw != nil {
		if vars, ok := raw.(*types.Document); ok {
			for _, name := range vars.Keys() {
				outer[name] = true
			}
		}
	}

	scope, err := operators.ValidateVariableBindings(let, outer)
	if err != nil {
		return err
	}
	if let == nil || insert {
		scope = maps.Clone(scope)
		scope["new"] = true
	}

	for i := 0; i < pipeline.Len(); i++ {
		doc, ok := must.NotFail(pipeline.Get(i)).(*types.Document)
		if !ok {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch,
				"Each element of the 'pipeline' array must be an object")
		}
		if _, err := stages.NewStageContext(ctx, doc); err != nil {
			return err
		}
		if err := stages.ValidateStageVariables(ctx, doc, scope); err != nil {
			return err
		}
	}
	return nil
}

func parseExplainMergeKeys(value any) (map[string]struct{}, error) {
	var keys []string
	switch v := value.(type) {
	case string:
		keys = []string{v}
	case *types.Array:
		if v.Len() == 0 {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrMergeKeysEmpty,
				"If explicitly specifying $merge 'on', must include at least one field")
		}
		keys = make([]string, v.Len())
		for i := range keys {
			elem := must.NotFail(v.Get(i))
			key, ok := elem.(string)
			if !ok {
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrMergeKeyType,
					fmt.Sprintf("$merge 'on' array elements must be strings, but found %s", handlerparams.AliasFromType(elem)))
			}
			keys[i] = key
		}
	default:
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrMergeKeysType,
			fmt.Sprintf("$merge 'on' field must be either a string or an array of strings, but found %s", handlerparams.AliasFromType(value)))
	}
	seen := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		if code, message := aggregations.FieldPathError(key); code != 0 {
			return nil, handlererrors.NewCommandErrorMsg(code, message)
		}
		if _, ok := seen[key]; ok {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrMergeDuplicateKey, fmt.Sprintf("Found a duplicate field '%s'", key))
		}
		seen[key] = struct{}{}
	}
	return seen, nil
}

// validateExplainMergeIndex checks an explicit merge key against ready index metadata.
// No destination collection or index is created by the dry run.
func (h *Handler) validateExplainMergeIndex(ctx context.Context, database, collection string, keys map[string]struct{}, collation *types.Document) error {
	db, err := h.b.Database(database)
	if err != nil {
		return err
	}
	coll, err := db.Collection(collection)
	if err != nil {
		return err
	}
	indexes, err := coll.ListIndexes(ctx, nil)
	switch {
	case backends.ErrorCodeIs(err, backends.ErrorCodeCollectionDoesNotExist, backends.ErrorCodeDatabaseDoesNotExist):
		if _, ok := keys["_id"]; ok && len(keys) == 1 {
			// A new destination would be created with its unique _id index.
			return nil
		}
	case err != nil:
		return err
	default:
		for _, index := range indexes.Indexes {
			if mergeIndexSupportsKeys(index, keys, collation) {
				return nil
			}
		}
	}
	return handlererrors.NewCommandErrorMsg(handlererrors.ErrMergeUniqueIndexRequired,
		"Cannot find index to verify that join fields will be unique")
}

func mergeIndexSupportsKeys(index backends.IndexInfo, keys map[string]struct{}, collation *types.Document) bool {
	implicitID := index.Name == "_id_" && len(index.Key) == 1 && index.Key[0].Field == "_id"
	if (!index.Unique && !implicitID) || len(index.Key) != len(keys) || index.PartialFilterExpression != nil ||
		!indexCollationsEqual(index.Collation, collation) {
		return false
	}
	for _, key := range index.Key {
		if _, ok := keys[key.Field]; !ok || key.Hashed || key.Text || key.Sphere2D || key.Plane2D {
			return false
		}
	}
	return true
}

// requireBinaryCollation accepts the binary comparisons implemented by the executor.
func requireBinaryCollation(command *types.Document) error {
	value, _ := command.Get("collation")
	return requireBinaryCollationValue(command.Command(), value)
}

func requireBinaryCollationValue(command string, value any) error {
	collation, err := parseCollationValue(command, value)
	if err != nil {
		return err
	}
	if collation != nil {
		return handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrNotImplemented,
			"Only simple binary collation is supported", "collation")
	}
	return nil
}

// readComparisonKey builds one collator per command or cursor.
func readComparisonKey(spec *types.Document) (func(any) any, error) {
	// Canonicalize strength (including Decimal128) and explicit
	// defaults in the same way as index collation metadata.
	spec = normalizeMergeCollation(spec)
	if spec.Has("backwards") {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrNotImplemented, "Custom backwards ordering is unsupported for reads", "collation")
	}
	c, err := indexcollation.New(spec)
	if err != nil {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrNotImplemented, "Unsupported read collation", "collation")
	}
	return c.Transform(), nil
}

// legacyReadCollation keeps count and distinct execution and explain aligned.
func legacyReadCollation(ctx context.Context, cmd, filter *types.Document) (context.Context, error) {
	spec, err := parseCommandCollation(cmd)
	if err != nil || spec == nil {
		return ctx, err
	}
	transform, err := readComparisonKey(spec)
	if err != nil {
		return ctx, err
	}
	return common.WithReadCollation(ctx, transform, filter)
}

// parseCommandCollation validates collation and returns nil for binary comparisons.
func parseCommandCollation(command *types.Document) (*types.Document, error) {
	value, _ := command.Get("collation")
	return parseCollationValue(command.Command(), value)
}

func parseCollationValue(command string, value any) (*types.Document, error) {
	if value == nil || value == types.Null {
		return nil, nil
	}
	spec, ok := value.(*types.Document)
	if !ok {
		return nil, explainWriteFieldType(command+".collation", value, "object")
	}
	if spec == nil || spec.Len() == 0 {
		return nil, nil
	}
	value, err := spec.Get("locale")
	if err != nil || value == types.Null {
		return nil, missingExplainWriteField("collation.locale")
	}
	locale, ok := value.(string)
	if !ok {
		return nil, explainWriteFieldType("collation.locale", value, "string")
	}
	if !validExplainCollationLocale(locale) {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue,
			fmt.Sprintf("Field 'locale' is invalid in collation: %q", locale))
	}
	opts := mergeCollationDefaults(locale)
	for _, key := range spec.Keys() {
		value := must.NotFail(spec.Get(key))
		field := "collation." + key
		switch key {
		case "locale":
			continue
		case "caseLevel", "numericOrdering", "normalization", "backwards":
			if value == types.Null && key != "backwards" {
				continue
			}
			if _, ok := value.(bool); !ok {
				return nil, explainWriteFieldType(field, value, "bool")
			}
			opts[key] = value
		case "strength":
			if value == types.Null {
				continue
			}
			strength, err := explainCollationStrength(value)
			if err != nil {
				return nil, err
			}
			opts[key] = strength
		case "caseFirst", "alternate", "maxVariable", "version":
			if value == types.Null {
				continue
			}
			text, ok := value.(string)
			if !ok {
				return nil, explainWriteFieldType(field, value, "string")
			}
			switch key {
			case "caseFirst":
				if text != "off" && text != "upper" && text != "lower" {
					return nil, invalidExplainMergeMode(field, text)
				}
			case "alternate":
				if text != "non-ignorable" && text != "shifted" {
					return nil, invalidExplainMergeMode(field, text)
				}
			case "maxVariable":
				if text != "punct" && text != "space" {
					return nil, invalidExplainMergeMode(field, text)
				}
			}
			opts[key] = text
		default:
			return nil, unknownExplainWriteField(field)
		}
	}
	if locale == "simple" {
		return nil, nil
	}
	if version := opts["version"].(string); version != explainCollationVersion {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrIncompatibleCollationVersion,
			fmt.Sprintf("Requested collation version %s but the only available collator version was %s", version, explainCollationVersion))
	}
	strength := opts["strength"].(int64)
	if strength == 1 && opts["backwards"].(bool) {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "'backwards' is invalid with 'strength' of 1")
	}
	if strength <= 2 && opts["caseFirst"] != "off" && !opts["caseLevel"].(bool) {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue,
			"'caseFirst' is invalid unless 'caseLevel' is on or 'strength' is greater than 2")
	}
	return spec, nil
}

// explainCollationVersion is the ICU version reported by MongoDB 8.0 collation metadata.
const explainCollationVersion = "57.1"

func explainCollationStrength(value any) (int64, error) {
	var n float64
	switch v := value.(type) {
	case int32:
		n = float64(v)
	case int64:
		n = float64(v)
	case float64:
		n = math.Trunc(v)
	case types.Decimal128:
		decimal, err := operators.DecimalOperand(v)
		if err != nil {
			return 0, err
		}
		// Truncate before converting to double so values just below an
		// integer boundary do not round up.
		if decimal.Form == apd.Finite {
			var whole, fraction apd.Decimal
			decimal.Modf(&whole, &fraction)
			n, err = whole.Float64()
			if err != nil {
				n = 0
			}
		}
	default:
		return 0, explainWriteFieldType("collation.strength", value, "number")
	}
	if !(n >= 1 && n <= 5) {
		return 0, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue,
			fmt.Sprintf("Invalid value for collation.strength: %v", value))
	}
	return int64(n), nil
}

// validExplainCollationLocale accepts exact ICU locale identifiers. The base
// locales and special variants come from the MongoDB 8.0 collation table.
// MongoDB 8.0 also accepts the ICU search and eor variants for those bases.
func validExplainCollationLocale(locale string) bool {
	if locale == "simple" {
		return true
	}
	base, variant, hasVariant := strings.Cut(locale, "@collation=")
	if hasVariant && variant != "search" && variant != "eor" {
		switch locale {
		case "zh@collation=stroke", "zh_Hant@collation=pinyin",
			"ar@collation=compat", "bn@collation=traditional", "de@collation=phonebook",
			"de_AT@collation=phonebook", "es@collation=traditional", "fi@collation=traditional",
			"ja@collation=unihan", "kn@collation=traditional", "ko@collation=searchjl",
			"ko@collation=unihan", "ln@collation=phonetic", "si@collation=dictionary",
			"vi@collation=traditional", "zh@collation=big5han", "zh@collation=gb2312han",
			"zh@collation=unihan", "zh@collation=zhuyin", "zh_Hant@collation=big5han",
			"zh_Hant@collation=gb2312han", "zh_Hant@collation=unihan", "zh_Hant@collation=zhuyin":
			return true
		}
		return false
	}
	switch base {
	case "af", "am", "ar", "as", "az", "be", "bg", "bn", "bo",
		"bs", "bs_Cyrl", "ca", "chr", "cs", "cy", "da", "de", "de_AT",
		"dsb", "dz", "ee", "el", "en", "en_US", "en_US_POSIX", "eo", "es",
		"et", "fa", "fa_AF", "fi", "fil", "fo", "fr", "fr_CA", "ga",
		"gl", "gu", "ha", "haw", "he", "hi", "hr", "hsb", "hu",
		"hy", "id", "ig", "is", "it", "ja", "ka", "kk", "kl",
		"km", "kn", "ko", "kok", "ky", "lb", "lkt", "ln", "lo",
		"lt", "lv", "mk", "ml", "mn", "mr", "ms", "mt", "my",
		"nb", "ne", "nl", "nn", "om", "or", "pa", "pl", "ps",
		"pt", "ro", "ru", "se", "si", "sk", "sl", "smn", "sq",
		"sr", "sr_Latn", "sv", "sw", "ta", "te", "th", "to", "tr",
		"ug", "uk", "ur", "vi", "wae", "yi", "yo", "zh", "zh_Hant",
		"zu":
		return true
	}
	return false
}

// indexCollationsEqual compares effective collation options, ignoring option order.
func indexCollationsEqual(index, requested *types.Document) bool {
	index, requested = normalizeMergeCollation(index), normalizeMergeCollation(requested)
	if index.Len() != requested.Len() {
		return false
	}
	for _, key := range index.Keys() {
		value, err := requested.Get(key)
		if err != nil || !types.Identical(value, must.NotFail(index.Get(key))) {
			return false
		}
	}
	return true
}

// normalizeMergeCollation removes explicit defaults for metadata comparison.
// See “Explain a $merge target” in docs/aggregation-operations/aggregation-stages.md.
func normalizeMergeCollation(spec *types.Document) *types.Document {
	locale, _ := spec.Get("locale")
	if locale == "simple" {
		return nil
	}
	name, ok := locale.(string)
	if !ok || name == "" {
		return spec
	}

	normalized := spec.DeepCopy()
	defaults := mergeCollationDefaults(name)

	if strength, err := normalized.Get("strength"); err == nil {
		if n, err := explainCollationStrength(strength); err == nil {
			normalized.Set("strength", n)
		}
	}
	for key, defaultValue := range defaults {
		if value, err := normalized.Get(key); err == nil && (value == types.Null || types.Identical(value, defaultValue)) {
			normalized.Remove(key)
		}
	}
	return normalized
}

func mergeCollationDefaults(name string) map[string]any {
	defaults := map[string]any{
		"caseLevel":       false,
		"version":         explainCollationVersion,
		"caseFirst":       "off",
		"strength":        int64(3),
		"numericOrdering": false,
		"alternate":       "non-ignorable",
		"maxVariable":     "punct",
		"normalization":   strings.HasSuffix(name, "@collation=search") || defaultCollationNormalization(name),
		"backwards":       name == "fr_CA",
	}
	switch name {
	case "da", "mt":
		defaults["caseFirst"] = "upper"
	case "th":
		defaults["alternate"] = "shifted"
	}

	return defaults
}

func defaultCollationNormalization(locale string) bool {
	switch locale {
	case "as", "bn", "bn@collation=traditional", "my", "el", "gu", "he", "hi", "ig",
		"kn", "kn@collation=traditional", "km", "kok", "mr", "or", "ps", "fa", "fa_AF",
		"pa", "si", "si@collation=dictionary", "ta", "te", "th", "vi",
		"vi@collation=traditional", "yi", "yo":
		return true
	default:
		return false
	}
}

func missingExplainWriteField(field string) error {
	return handlererrors.NewCommandErrorMsg(handlererrors.ErrMissingField,
		fmt.Sprintf("BSON field '%s' is missing but a required field", field))
}

func unknownExplainWriteField(field string) error {
	return handlererrors.NewCommandErrorMsg(handlererrors.ErrFailedToParseInput,
		fmt.Sprintf("BSON field '%s' is an unknown field.", field))
}

func explainWriteFieldType(field string, value any, expected string) error {
	return handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch,
		fmt.Sprintf("BSON field '%s' is the wrong type '%s', expected type '%s'", field, handlerparams.AliasFromType(value), expected))
}

func invalidExplainMergeMode(field, value string) error {
	return handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue,
		fmt.Sprintf("Enumeration value '%s' for field '%s' is not a valid value.", value, field))
}

// authorizeAggregationTarget runs before any destination metadata lookup.
func authorizeAggregationTarget(ctx context.Context, stage, db, collection string, command *types.Document, actions ...string) error {
	if err := checkValidationBypass(ctx, command, db, collection); err != nil {
		return err
	}
	if err := validateAggregationWriteDatabase(stage, db); err != nil {
		return err
	}
	if common.HasDatabaseRole(ctx, db, true) {
		return nil
	}
	for _, action := range actions {
		if !common.HasCollectionAction(ctx, db, collection, action) {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrUnauthorized, "Not authorized to write "+stage+" destination in "+db)
		}
	}
	return nil
}

// checkValidationBypass checks the flag even for read-only pipelines. Only
// writing commands require the privilege, including when explained.
func checkValidationBypass(ctx context.Context, command *types.Document, destination, collection string) error {
	const key = "bypassDocumentValidation"
	value, _ := command.Get(key)
	if value == nil {
		return nil
	}
	var bypass bool
	if _, ok := value.(types.Decimal128); ok {
		bypass = types.NumericEqualityKey(value) != "0"
	} else {
		var err error
		bypass, err = handlerparams.GetBoolOptionalParam(key, value)
		if err != nil {
			return err
		}
	}
	if destination != "" && bypass && common.HasLocalRoleRestrictions(ctx) && !common.HasDatabaseAdmin(ctx, destination) &&
		!common.HasCollectionAction(ctx, destination, collection, key) {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrUnauthorized, "Not authorized to bypass document validation")
	}
	return nil
}
