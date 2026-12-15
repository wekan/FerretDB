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
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// ResolveGeoNearConstants evaluates command variables in the supported
// $geoNear options before the aggregation stages parse their arguments.
func ResolveGeoNearConstants(pipeline []any, vars *types.Document) (bool, error) {
	return resolveGeoNearPipeline(pipeline, vars)
}

func resolveGeoNearPipeline(pipeline []any, vars *types.Document) (bool, error) {
	found := false
	for i, value := range pipeline {
		stage, ok := value.(*types.Document)
		if !ok || stage.Len() != 1 {
			continue
		}
		switch stage.Command() {
		case "$geoNear":
			spec, err := common.GetRequiredParam[*types.Document](stage, "$geoNear")
			if err != nil {
				return false, err
			}
			spec = spec.DeepCopy()
			for _, key := range []string{"near", "minDistance", "maxDistance"} {
				expr, err := spec.Get(key)
				if err != nil {
					continue
				}
				resolved, err := operators.EvaluateConstant(expr, vars)
				if err != nil {
					return false, err
				}
				spec.Set(key, resolved)
			}
			pipeline[i] = must.NotFail(types.NewDocument("$geoNear", spec))
			found = true

		case "$documents":
			found = true

		case "$lookup":
			if spec, ok := must.NotFail(stage.Get("$lookup")).(*types.Document); ok && spec.Has("pipeline") {
				// The subpipeline's expressions are resolved per outer document.
				found = true
			}

		case "$unionWith", "$facet":
			name := stage.Command()
			spec, ok := must.NotFail(stage.Get(name)).(*types.Document)
			if !ok {
				continue
			}
			keys := []string{"pipeline"}
			if name == "$facet" {
				keys = spec.Keys()
			}
			var bound *types.Document
			for _, key := range keys {
				value, _ := spec.Get(key)
				nested, ok := value.(*types.Array)
				if !ok {
					continue
				}
				nestedPipeline := make([]any, nested.Len())
				for j := range nestedPipeline {
					nestedPipeline[j] = must.NotFail(nested.Get(j))
				}
				nestedFound, err := resolveGeoNearPipeline(nestedPipeline, vars)
				if err != nil {
					return false, err
				}
				if nestedFound {
					if bound == nil {
						bound = spec.DeepCopy()
					}
					bound.Set(key, must.NotFail(types.NewArray(nestedPipeline...)))
				}
			}
			if bound != nil {
				pipeline[i] = must.NotFail(types.NewDocument(name, bound))
				found = true
			}
		}
	}
	return found, nil
}
