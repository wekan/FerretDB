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
	"strings"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// MatchSourcePath returns the original path for a predicate that may move
// before a stage. Computed fields and paths overlapping modified children
// cannot move. Direct aliases to top-level output fields can be rewritten.
func MatchSourcePath(stage aggregations.Stage, path string, redactSafe bool) (string, bool) {
	switch stage := stage.(type) {
	case *match:
		return path, true
	case *redact:
		return path, redactSafe && RedactSafeMatchPath(path)
	case *project:
		return matchSourceProjection(stage.projection, path, !stage.inclusion, true)
	case *unset:
		return matchSourceProjection(stage.exclusion, path, true, true)
	case *set:
		return matchSourceProjection(stage.newField, path, true, false)
	case *addFields:
		return matchSourceProjection(stage.newField, path, true, false)
	default:
		return "", false
	}
}

// RedactSafeMatchPath reports whether redaction can shift a path's array positions.
func RedactSafeMatchPath(path string) bool {
	for _, segment := range strings.Split(path, ".") {
		if segment != "" && strings.Trim(segment, "0123456789") == "" {
			return false
		}
	}
	return true
}

func matchSourceProjection(fields *types.Document, path string, preserveOthers, selectors bool) (string, bool) {
	for _, field := range fields.Keys() {
		if strings.HasPrefix(field, path+".") {
			return "", false
		}
		suffix, ancestor := strings.CutPrefix(path, field+".")
		if field != path && !ancestor {
			continue
		}
		value := must.NotFail(fields.Get(field))
		if selected, ok := value.(bool); selectors && ok {
			return path, selected
		}
		if alias, ok := value.(string); ok && !strings.Contains(field, ".") {
			source, reference := strings.CutPrefix(alias, "$")
			if reference && source != "" && !strings.HasPrefix(source, "$") {
				if ancestor {
					source += "." + suffix
				}
				return source, true
			}
		}
		return "", false
	}
	return path, preserveOthers
}
