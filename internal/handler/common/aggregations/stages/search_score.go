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
	"math"
	"strings"

	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

type searchScoreExpr func(*types.Document, float64) float64

func searchNumber(value any) (float64, bool) {
	switch n := value.(type) {
	case int32:
		return float64(n), true
	case int64:
		return float64(n), true
	case float64:
		return n, !math.IsNaN(n) && !math.IsInf(n, 0)
	default:
		return 0, false
	}
}

func (stage *textSearch) parseSearchScore(raw any) (searchScoreExpr, error) {
	score, ok := raw.(*types.Document)
	if !ok || score.Len() != 1 || (!score.Has("constant") && !score.Has("boost") && !score.Has("function")) {
		return nil, searchError("score requires exactly one of constant, boost or function")
	}
	arg, _ := score.Get(score.Keys()[0])
	if score.Has("function") {
		expr, err := stage.parseScoreExpr(arg)
		if err != nil {
			return nil, err
		}
		return func(doc *types.Document, base float64) float64 {
			n := expr(doc, base)
			if n < 0 || math.IsNaN(n) || math.IsInf(n, 0) {
				return 0
			}
			return n
		}, nil
	}
	opts, ok := arg.(*types.Document)
	if !ok {
		return nil, searchError("Search score modifier requires an object")
	}
	if score.Has("constant") || opts.Has("value") {
		raw, _ := opts.Get("value")
		n, ok := searchNumber(raw)
		if !ok || opts.Len() != 1 {
			return nil, searchError("Expected a single finite numeric value")
		}
		if score.Has("constant") {
			return func(*types.Document, float64) float64 { return n }, nil
		}
		if n <= 0 {
			return nil, searchError("boost.value must be positive")
		}
		return func(_ *types.Document, base float64) float64 { return base * n }, nil
	}
	factor, err := stage.scorePath(opts, "path")
	if err != nil {
		return nil, err
	}
	return func(doc *types.Document, base float64) float64 { return base * factor(doc, base) }, nil
}

func (stage *textSearch) scorePath(opts *types.Document, key string) (searchScoreExpr, error) {
	field, _ := opts.Get(key)
	name, _ := field.(string)
	path, err := types.NewPathFromString(name)
	if err != nil || name == "" || strings.HasPrefix(name, "$") {
		return nil, searchError("Invalid score path")
	}
	var fallback float64
	var ok bool
	if opts.Has("undefined") {
		raw, _ := opts.Get("undefined")
		fallback, ok = searchNumber(raw)
		if !ok {
			return nil, searchError("Score path fallback must be a finite number")
		}
	}
	if opts.Len() > 2 || opts.Len() == 2 && !opts.Has("undefined") {
		return nil, searchError("Unknown score path option")
	}
	_, mapped := stage.mapping.resolve(path.Slice(), "number", "")
	return func(doc *types.Document, base float64) float64 {
		if !mapped {
			return fallback
		}
		v, _ := doc.GetByPath(path)
		n, ok := searchNumber(v)
		if !ok {
			n = fallback
		}
		return n
	}, nil
}

func (stage *textSearch) functionPath(raw any) (searchScoreExpr, error) {
	switch v := raw.(type) {
	case string:
		return stage.scorePath(must.NotFail(types.NewDocument("value", v)), "value")
	case *types.Document:
		return stage.scorePath(v, "value")
	default:
		return nil, searchError("Expected a numeric field path")
	}
}

// Compile once per pipeline. Undefined logarithms propagate through arithmetic
// as NaN. Only the outer score modifier floors negative or undefined results.
func (stage *textSearch) parseScoreExpr(raw any) (searchScoreExpr, error) {
	spec, ok := raw.(*types.Document)
	if !ok || spec.Len() != 1 {
		return nil, searchError("Expected a single search score expression")
	}
	op := spec.Keys()[0]
	arg, _ := spec.Get(op)
	switch op {
	case "score":
		if arg != "relevance" {
			return nil, searchError("Expected relevance score")
		}
		return func(_ *types.Document, base float64) float64 { return base }, nil
	case "constant":
		value, ok := searchNumber(arg)
		if !ok {
			return nil, searchError("Expected a finite score constant")
		}
		return func(*types.Document, float64) float64 { return value }, nil
	case "path":
		return stage.functionPath(arg)
	case "gauss":
		return stage.parseSearchGauss(arg)
	case "log", "log1p":
		child, err := stage.parseScoreExpr(arg)
		if err != nil {
			return nil, err
		}
		return func(doc *types.Document, base float64) float64 {
			x := child(doc, base)
			if op == "log1p" {
				return math.Log1p(x) / math.Ln10
			}
			return math.Log10(x)
		}, nil
	case "add", "multiply":
		args, ok := arg.(*types.Array)
		if !ok || args.Len() < 2 {
			return nil, searchError(op + " requires at least two score expressions")
		}
		children := make([]searchScoreExpr, args.Len())
		for i := range children {
			child, err := stage.parseScoreExpr(must.NotFail(args.Get(i)))
			if err != nil {
				return nil, err
			}
			children[i] = child
		}
		return func(doc *types.Document, base float64) float64 {
			result := children[0](doc, base)
			for _, child := range children[1:] {
				if op == "add" {
					result += child(doc, base)
				} else {
					result *= child(doc, base)
				}
			}
			return result
		}, nil
	default:
		return nil, searchError("Unknown search score expression: " + op)
	}
}

func (stage *textSearch) parseSearchGauss(raw any) (searchScoreExpr, error) {
	spec, ok := raw.(*types.Document)
	if !ok || !spec.Has("origin") || !spec.Has("scale") {
		return nil, searchError("gauss requires origin, scale and path")
	}
	field, _ := spec.Get("path")
	path, err := stage.functionPath(field)
	if err != nil {
		return nil, err
	}
	params := map[string]float64{"origin": 0, "scale": 0, "decay": 0.5, "offset": 0}
	for _, key := range spec.Keys() {
		if key == "path" {
			continue
		}
		if _, ok := params[key]; !ok {
			return nil, searchError("Unknown gauss parameter: " + key)
		}
		arg, _ := spec.Get(key)
		n, ok := searchNumber(arg)
		if !ok {
			return nil, searchError("Expected finite gauss parameter: " + key)
		}
		params[key] = n
	}
	origin, scale, offset, decay := params["origin"], params["scale"], params["offset"], params["decay"]
	if scale <= 0 || offset < 0 || decay <= 0 || decay >= 1 {
		return nil, searchError("Invalid gauss scale, offset or decay")
	}
	return func(doc *types.Document, base float64) float64 {
		distance := max(0, math.Abs(path(doc, base)-origin)-offset) / scale
		return math.Pow(decay, distance*distance)
	}, nil
}
