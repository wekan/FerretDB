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
	"fmt"
	"maps"
	"strings"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/stages"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// validateExplainWriteTarget checks static options without opening the destination.
func validateExplainWriteTarget(stage string, target any, command *types.Document) error {
	switch value := target.(type) {
	case string:
		return validateExplainTargetCollection(stage, value)
	case *types.Document:
		if stage == "$out" {
			return validateExplainTargetNamespace(stage, "$out", value)
		}
		return validateExplainMerge(value, command)
	default:
		if stage == "$out" {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrOutTargetType,
				fmt.Sprintf("$out only supports a string or object argument, but found %s", handlerparams.AliasFromType(value)))
		}
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch,
			fmt.Sprintf("$merge requires a string or object argument, but found %s", handlerparams.AliasFromType(value)))
	}
}

// validateExplainTargetNamespace parses the document forms of $out and $merge.into.
func validateExplainTargetNamespace(stage, prefix string, doc *types.Document) error {
	var collection, database string
	for _, key := range doc.Keys() {
		value := must.NotFail(doc.Get(key))
		if key != "db" && key != "coll" {
			if stage == "$out" && key == "timeseries" {
				if _, ok := value.(*types.Document); !ok {
					return explainWriteFieldType("$out.timeseries", value, "object")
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
func validateExplainMerge(spec, command *types.Document) error {
	matched, notMatched := "merge", "insert"
	var let *types.Document
	var matchedPipeline *types.Array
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
			if err := validateExplainMergeKeys(value); err != nil {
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
		return validateExplainMergePipeline(matchedPipeline, let, command, notMatched == "insert")
	}
	return nil
}

// validateExplainMergePipeline parses the matched pipeline without executing
// its stages or substituting values for variables supplied by source documents.
func validateExplainMergePipeline(pipeline *types.Array, let, command *types.Document, insert bool) error {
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

	scope := maps.Clone(outer)
	if let == nil || insert {
		scope["new"] = true
	}
	for _, name := range let.Keys() {
		if message := operators.VariableNameErrorMessage(name, true); message != "" {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrFailedToParse, message)
		}
		if err := operators.ValidateExpressionVariables(must.NotFail(let.Get(name)), outer); err != nil {
			return err
		}
		scope[name] = true
	}

	for i := 0; i < pipeline.Len(); i++ {
		doc, ok := must.NotFail(pipeline.Get(i)).(*types.Document)
		if !ok {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch,
				"Each element of the 'pipeline' array must be an object")
		}
		if _, err := stages.NewStage(doc); err != nil {
			return err
		}
		if err := stages.ValidateStageVariables(doc, scope); err != nil {
			return err
		}
	}
	return nil
}

func validateExplainMergeKeys(value any) error {
	var keys []string
	switch v := value.(type) {
	case string:
		keys = []string{v}
	case *types.Array:
		if v.Len() == 0 {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrMergeKeysEmpty,
				"If explicitly specifying $merge 'on', must include at least one field")
		}
		keys = make([]string, v.Len())
		for i := range keys {
			elem := must.NotFail(v.Get(i))
			key, ok := elem.(string)
			if !ok {
				return handlererrors.NewCommandErrorMsg(handlererrors.ErrMergeKeyType,
					fmt.Sprintf("$merge 'on' array elements must be strings, but found %s", handlerparams.AliasFromType(elem)))
			}
			keys[i] = key
		}
	default:
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrMergeKeysType,
			fmt.Sprintf("$merge 'on' field must be either a string or an array of strings, but found %s", handlerparams.AliasFromType(value)))
	}
	seen := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		if key == "" {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrEmptyFieldPath, "FieldPath cannot be constructed with empty string")
		}
		if _, ok := seen[key]; ok {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrMergeDuplicateKey, fmt.Sprintf("Found a duplicate field '%s'", key))
		}
		seen[key] = struct{}{}
	}
	return nil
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
