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

package stages

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/stages/projection"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// ValidateStageVariables checks expression slots and nested pipeline scopes
// without executing or substituting values. Validate assignment paths before
// visiting the expressions attached to them.
func ValidateStageVariables(ctx context.Context, stage *types.Document, scope map[string]bool) error {
	return validateStage(ctx, stage, scope, false)
}

// ValidateStageForExplain checks lexical scope and parses stage arguments that
// can be validated without constructing a pipeline.
func ValidateStageForExplain(ctx context.Context, stage *types.Document, scope map[string]bool) error {
	return validateStage(ctx, stage, scope, true)
}

func validateStage(ctx context.Context, stage *types.Document, scope map[string]bool, explain bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validateStageShape(stage); err != nil {
		return err
	}
	name := stage.Command()
	// Validate nested pipelines in their own scopes before advancing the
	// caller's scope. A lookup let expression still sees its input metadata.
	if _, tracked := scope["SEARCH_META"]; tracked {
		switch name {
		case "$search":
			scope["SEARCH_META"] = true
		case "$searchMeta", "$lookup", "$unionWith":
			parent := scope
			defer func() { parent["SEARCH_META"] = false }()
		}
	}
	if _, registered := Stages[name]; !registered {
		if _, recognized := unsupportedStages[name]; !recognized {
			return unrecognizedStage(name)
		}
	}
	switch name {
	case "$search", "$searchMeta", "$count", "$limit", "$sample", "$skip", "$sort", "$unset", "$unwind":
		if explain {
			_, err := NewStageContext(ctx, stage)
			return err
		}
		return nil
	case "$lookup", "$unionWith", "$facet":
		if explain && name == "$facet" {
			_, err := parseFacet(stage, func(name string, branch []any) (facetField, error) {
				scope := maps.Clone(scope)
				for _, child := range branch {
					if err := validateStage(ctx, child.(*types.Document), scope, true); err != nil {
						return facetField{}, err
					}
				}
				return facetField{name: name}, nil
			})
			return err
		}
		if explain {
			switch name {
			case "$lookup":
				if _, err := parseLookup(stage, validateForeignSource); err != nil {
					return err
				}
			case "$unionWith":
				coll, pipeline, err := parseUnionOptions(must.NotFail(stage.Get(name)))
				if err != nil {
					return err
				}
				if pipeline != nil {
					if _, err := validateForeignSource(coll, pipeline); err != nil {
						return err
					}
				}
			}
		}
		spec, _ := must.NotFail(stage.Get(name)).(*types.Document)
		if spec == nil {
			return nil // A string $unionWith has no nested pipeline.
		}
		if name == "$facet" {
			for _, branch := range spec.Keys() {
				if err := validateNestedPipelineVariables(ctx, spec, branch, maps.Clone(scope), explain); err != nil {
					return err
				}
			}
			return nil
		}
		if name == "$lookup" {
			value, _ := spec.Get("let")
			bindings, _ := value.(*types.Document)
			var err error
			scope, err = operators.ValidateVariableBindings(bindings, scope)
			if err != nil {
				return err
			}
		}
		scope = maps.Clone(scope)
		if _, tracked := scope["SEARCH_META"]; tracked {
			scope["SEARCH_META"] = false
		}
		return validateNestedPipelineVariables(ctx, spec, "pipeline", scope, explain)
	default:
		switch name {
		case "$set", "$addFields":
			if fields, ok := must.NotFail(stage.Get(name)).(*types.Document); ok {
				if err := validateFieldPath(name, fields); err != nil {
					return err
				}
			}
		case "$project":
			if fields, ok := must.NotFail(stage.Get(name)).(*types.Document); ok {
				if err := projection.ValidatePaths(fields, name); err != nil {
					return err
				}
			}
		}
		validate := func(value any) (any, error) {
			return value, operators.ValidateExpressionVariables(value, scope)
		}
		_, err := bindPipelineStage(ctx, stage, validate, pipelineBindOptions{windowBound: validate})
		var cmdErr *handlererrors.CommandError
		if (name == "$project" || name == "$set" || name == "$addFields") && errors.As(err, &cmdErr) {
			switch cmdErr.Code() {
			case handlererrors.ErrFailedToParse, handlererrors.ErrGroupInvalidFieldPath, handlererrors.ErrGroupUndefinedVariable,
				handlererrors.ErrInvalidFieldPath, handlererrors.ErrPathContainsEmptyElement, handlererrors.ErrFieldPathInvalidName,
				handlererrors.ErrFieldPathEmbeddedNull, handlererrors.ErrOverflow:
				return handlererrors.NewCommandErrorMsgWithArgument(cmdErr.Code(), "Invalid "+name+" :: caused by :: "+cmdErr.Err().Error(), name+" (stage)")
			}
		}
		if err != nil || !explain {
			return err
		}
		switch name {
		case "$group":
			_, err = parseGroup(ctx, stage, false)
			return err
		case "$match":
			_, err = parseMatchFilter(stage)
			return err
		case "$project":
			fields, err := projectFields(stage)
			if err != nil {
				return err
			}
			return projection.ValidateProjectionShape(fields)
		case "$addFields", "$replaceRoot", "$set", "$setWindowFields":
			_, err = NewStageContext(ctx, stage)
			return err
		}
		return nil
	}
}

// validateForeignSource checks the pipeline namespace without compiling sub-stages,
// whose arguments and scope are validated separately.
func validateForeignSource(from string, pipeline *types.Array) (foreignPipeline, error) {
	stages := must.NotFail(iterator.ConsumeValues(pipeline.Iterator()))
	_, err := foreignPipelineSource(from, stages)
	return foreignPipeline{}, err
}

// validateNestedPipelineVariables checks stages from a parsed subpipeline.
func validateNestedPipelineVariables(ctx context.Context, spec *types.Document, key string, scope map[string]bool, explain bool) error {
	raw, _ := spec.Get(key)
	pipeline, ok := raw.(*types.Array)
	if !ok {
		return nil
	}
	for i := 0; i < pipeline.Len(); i++ {
		doc, ok := must.NotFail(pipeline.Get(i)).(*types.Document)
		if !ok {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch,
				"Each element of the 'pipeline' array must be an object")
		}
		if err := ValidateTextMatchPosition(doc, i == 0); err != nil {
			return err
		}
		if err := validateStage(ctx, doc, scope, explain); err != nil {
			return err
		}
	}
	return nil
}

// BindPipelineNow fixes the timestamp of $$NOW in expression slots before
// constructing stages. The same value is used in each nested pipeline.
func BindPipelineNow(ctx context.Context, pipeline []any, now time.Time) error {
	return BindPipelineTimes(ctx, pipeline, now, 0)
}

// BindPipelineTimes freezes command times and the local role list in expression slots.
// A zero timestamp denotes a standalone server.
func BindPipelineTimes(ctx context.Context, pipeline []any, now time.Time, stamp types.Timestamp) error {
	replacements := map[string]any{
		"$$NOW":        must.NotFail(types.NewDocument("$literal", now)),
		"$$USER_ROLES": must.NotFail(types.NewDocument("$literal", common.ExpressionRoles(ctx))),
	}
	if stamp != 0 {
		replacements["$$CLUSTER_TIME"] = must.NotFail(types.NewDocument("$literal", stamp))
	}
	return bindPipelineExpressions(ctx, pipeline, func(value any) (any, error) {
		return replaceExpressionReferences(ctx, value, replacements, true)
	}, pipelineBindOptions{bindSystemVariables: true, bindGeoNearQuery: true, bindMerge: true})
}

// BindPipelineConstants applies command variables to expression slots.
// Lookup pipelines bind their own variables when the foreign pipeline is prepared.
func BindPipelineConstants(ctx context.Context, pipeline []any, vars *types.Document) error {
	if vars.Len() == 0 {
		return nil
	}
	return bindPipelineExpressions(ctx, pipeline, func(value any) (any, error) {
		return operators.BindLookupExpressionContext(ctx, value, vars)
	}, pipelineBindOptions{commandVars: vars, windowBound: func(value any) (any, error) { return operators.BindWindowBound(ctx, value, vars, nil) }})
}

// FoldPipelineConstants prepares deterministic expressions in aggregate
// stages, including in collectionless and nested pipelines.
func FoldPipelineConstants(ctx context.Context, pipeline []any) error {
	return pipelineOptimizationError(bindPipelineExpressions(ctx, pipeline, func(value any) (any, error) { return operators.FoldPipelineExpressionContext(ctx, value) }, pipelineBindOptions{foldConstants: true}))
}

// BindWindowConstants prepares window stages for planning without evaluating
// other stages or changing the pipeline rendered by explain.
func BindWindowConstants(ctx context.Context, stage *types.Document, vars *types.Document) (*types.Document, error) {
	if vars.Len() == 0 {
		return stage, nil
	}
	bind := func(v any) (any, error) { return operators.BindWindowBound(ctx, v, vars, nil) }
	result, err := bindPipelineStage(ctx, stage, bind, pipelineBindOptions{commandVars: vars, windowOnly: true, windowBound: bind})
	if err != nil {
		return nil, err
	}
	return result.(*types.Document), nil
}

type pipelineBindOptions struct {
	commandVars         *types.Document
	windowOnly          bool
	locals              map[string]bool
	windowBound         expressionBinder
	bindGeoNearQuery    bool
	bindSystemVariables bool
	bindMerge           bool
	foldConstants       bool
}

func bindPipelineExpressions(ctx context.Context, pipeline []any, bind expressionBinder, options pipelineBindOptions) error {
	for i, stage := range pipeline {
		value, err := bindPipelineStage(ctx, stage, bind, options)
		if err != nil {
			return err
		}
		pipeline[i] = value
	}
	return nil
}

func bindPipelineStage(ctx context.Context, value any, bind expressionBinder, options pipelineBindOptions) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	stage, ok := value.(*types.Document)
	if !ok || stage.Len() != 1 {
		return value, nil
	}

	name := stage.Command()
	if options.windowOnly {
		switch name {
		case "$lookup", "$unionWith", "$facet", "$setWindowFields":
		default:
			return stage, nil
		}
	}
	spec := must.NotFail(stage.Get(name))
	switch name {
	case "$documents":
		bound, err := bind(spec)
		if err != nil {
			return nil, err
		}
		return types.NewDocument(name, bound)
	case "$lookup", "$unionWith", "$facet", "$geoNear", "$bucket", "$bucketAuto", "$rankFusion", "$scoreFusion":
		fields, ok := spec.(*types.Document)
		if !ok {
			return stage, nil
		}
		if name == "$lookup" && !options.bindSystemVariables {
			// Window bounds are parsed before the first outer row. Keep
			// local references unresolved, including shadowed command names.
			if options.commandVars == nil {
				return stage, nil
			}
			options.windowOnly = true
			raw, _ := fields.Get("let")
			bindings, _ := raw.(*types.Document)
			locals := make(map[string]bool)
			maps.Copy(locals, options.locals)
			for _, key := range bindings.Keys() {
				locals[key] = true
			}
			options.locals = locals
			bind = func(v any) (any, error) { return operators.BindWindowBound(ctx, v, options.commandVars, locals) }
			options.windowBound = bind
		}
		fields = fields.DeepCopy()
		switch name {
		case "$lookup", "$unionWith":
			if name == "$lookup" && !options.windowOnly {
				if err := bindExpressionFields(fields, bind, "let"); err != nil {
					return nil, err
				}
			}
			if err := bindNestedPipeline(ctx, fields, "pipeline", bind, options); err != nil {
				return nil, err
			}
		case "$rankFusion", "$scoreFusion":
			input, _ := common.GetRequiredParam[*types.Document](fields, "input")
			pipelines, _ := common.GetRequiredParam[*types.Document](input, "pipelines")
			for _, key := range pipelines.Keys() {
				if err := bindNestedPipeline(ctx, pipelines, key, bind, options); err != nil {
					return nil, err
				}
			}
			if name == "$scoreFusion" {
				combo, _ := common.GetRequiredParam[*types.Document](fields, "combination")
				method, _ := combo.Get("method")
				expression, _ := combo.Get("expression")
				if method == "expression" && expression != nil {
					bound, err := bindScoreFusionExpression(pipelines, expression, bind)
					if err != nil {
						return nil, err
					}
					combo.Set("expression", bound)
				}
			}
		case "$facet":
			for _, key := range fields.Keys() {
				if err := bindNestedPipeline(ctx, fields, key, bind, options); err != nil {
					return nil, err
				}
			}
		case "$geoNear":
			if err := bindExpressionFields(fields, bind, "near", "minDistance", "maxDistance"); err != nil {
				return nil, err
			}
			if options.bindGeoNearQuery {
				query, _ := fields.Get("query")
				if query, ok := query.(*types.Document); ok {
					bound, err := bindQueryExpressions(query, bind)
					if err != nil {
						return nil, err
					}
					fields.Set("query", bound)
				}
			}
		case "$bucket", "$bucketAuto":
			if err := bindExpressionFields(fields, bind, "groupBy"); err != nil {
				return nil, err
			}
			if name == "$bucket" {
				if err := bindExpressionFields(fields, bind, "boundaries", "default"); err != nil {
					return nil, err
				}
			}
			if raw, _ := fields.Get("output"); raw != nil {
				if output, ok := raw.(*types.Document); ok {
					for _, key := range output.Keys() {
						expression, err := bindAccumulatorOperand(ctx, name, must.NotFail(output.Get(key)), bind, options.foldConstants)
						if err != nil {
							return nil, err
						}
						output.Set(key, expression)
					}
				}
			}
		}
		return types.NewDocument(name, fields)
	case "$merge":
		fields, ok := spec.(*types.Document)
		if !options.bindMerge || !ok {
			return stage, nil
		}
		fields = fields.DeepCopy()
		if err := bindExpressionFields(fields, bind, "let"); err != nil {
			return nil, err
		}
		if err := bindNestedPipeline(ctx, fields, "whenMatched", bind, options); err != nil {
			return nil, err
		}
		return types.NewDocument(name, fields)
	default:
		return bindStageExpressions(ctx, stage, bind, false, options)
	}
}

// bindScoreFusionExpression protects branch variables from outer variable
// substitution while allowing the combination to refer to command variables.
func bindScoreFusionExpression(pipelines *types.Document, expression any, bind expressionBinder) (any, error) {
	vars := types.MakeDocument(pipelines.Len())
	for _, name := range pipelines.Keys() {
		vars.Set(name, int32(0))
	}
	spec := must.NotFail(types.NewDocument("vars", vars, "in", expression))
	wrapped := must.NotFail(types.NewDocument("$let", spec))
	bound, err := bind(wrapped)
	if err != nil {
		return nil, err
	}
	scoped := must.NotFail(bound.(*types.Document).Get("$let")).(*types.Document)
	return scoped.Get("in")
}

func bindNestedPipeline(ctx context.Context, spec *types.Document, key string, bind expressionBinder, options pipelineBindOptions) error {
	value, _ := spec.Get(key)
	pipeline, ok := value.(*types.Array)
	if !ok {
		return nil
	}
	bound := types.MakeArray(pipeline.Len())
	for i := 0; i < pipeline.Len(); i++ {
		stage, err := bindPipelineStage(ctx, must.NotFail(pipeline.Get(i)), bind, options)
		if err != nil {
			if !options.bindSystemVariables {
				return pipelineOptimizationError(err)
			}
			return err
		}
		bound.Append(stage)
	}
	spec.Set(key, bound)
	return nil
}

func pipelineOptimizationError(err error) error {
	var commandErr *handlererrors.CommandError
	if errors.As(err, &commandErr) {
		return handlererrors.NewCommandError(commandErr.Code(),
			fmt.Errorf("Failed to optimize pipeline :: caused by :: %w", commandErr.Err()))
	}
	return err
}

// ValidateLegacyQueryTime rejects command time references in count and
// distinct expressions without treating ordinary selector values as variables.
func ValidateLegacyQueryTime(ctx context.Context, filter *types.Document) error {
	_, err := bindQueryExpressions(filter, func(value any) (any, error) {
		return replaceExpressionReferences(ctx, value, nil, true)
	})
	return err
}

func replaceExpressionReferences(ctx context.Context, value any, replacements map[string]any, replaceDotted bool) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch value := value.(type) {
	case string:
		if replaceDotted {
			name, _, dotted := strings.Cut(value, ".")
			_, ok := replacements[name]
			if !ok && (name == "$$CLUSTER_TIME" || name == "$$NOW" || name == "$$USER_ROLES") {
				return nil, handlererrors.NewCommandErrorMsg(51144, "Builtin variable '"+name+"' is not available")
			}
			if dotted && ok {
				if name == "$$USER_ROLES" {
					literal := replacements[name].(*types.Document)
					roles := must.NotFail(literal.Get("$literal"))
					return operators.BindLookupExpressionContext(ctx, value, must.NotFail(types.NewDocument("USER_ROLES", roles)))
				}
				return "$$REMOVE", nil
			}
		}
		if replacement, ok := replacements[value]; ok {
			return replacement, nil
		}
	case *types.Document:
		if value.Len() == 1 && (value.Has("$literal") || value.Has("$const")) {
			return value, nil
		}
		fields := make([]any, 0, 2*value.Len())
		iter := value.Iterator()
		defer iter.Close()
		for {
			key, operand, err := iter.Next()
			if errors.Is(err, iterator.ErrIteratorDone) {
				return types.NewDocument(fields...)
			}
			if err != nil {
				return nil, err
			}
			bound, err := replaceExpressionReferences(ctx, operand, replacements, replaceDotted)
			if err != nil {
				return nil, err
			}
			fields = append(fields, key, bound)
		}
	case *types.Array:
		bound := types.MakeArray(value.Len())
		for i := 0; i < value.Len(); i++ {
			elem, err := replaceExpressionReferences(ctx, must.NotFail(value.Get(i)), replacements, replaceDotted)
			if err != nil {
				return nil, err
			}
			bound.Append(elem)
		}
		return bound, nil
	}
	return value, nil
}
