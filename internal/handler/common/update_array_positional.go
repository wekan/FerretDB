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
	"fmt"
	"strconv"
	"strings"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func arraySelector(part string) (string, bool) {
	if body, ok := strings.CutPrefix(part, "$["); ok {
		return strings.CutSuffix(body, "]")
	}
	return "", false
}

func validArrayIdentifier(name string) bool {
	for i, ch := range name {
		if ch >= 'a' && ch <= 'z' || i > 0 && (ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9') {
			continue
		}
		return false
	}
	return name != ""
}

func parseArrayUpdateFilters(command string, param *Update) (map[string]*types.Document, error) {
	if !param.HasUpdateOperators {
		if param.ArrayFilters != nil {
			return nil, NewUpdateError(handlererrors.ErrFailedToParse, "arrayFilters require an update modifier", command)
		}
		return nil, nil
	}

	filters := make(map[string]*types.Document)
	if list := param.ArrayFilters; list != nil {
		for i := 0; i < list.Len(); i++ {
			document, ok := must.NotFail(list.Get(i)).(*types.Document)
			if !ok {
				return nil, NewUpdateError(handlererrors.ErrTypeMismatch, "each array filter must be an object", command)
			}
			name, err := arrayFilterIdentifier(document)
			if err != nil {
				return nil, NewUpdateError(handlererrors.ErrFailedToParse, err.Error(), command)
			}
			if filters[name] != nil {
				return nil, NewUpdateError(handlererrors.ErrFailedToParse, "multiple array filters for identifier '"+name+"'", command)
			}
			filters[name] = document
		}
	}

	used := make(map[string]bool)
	for _, item := range getSortedKVOps(param.Update) {
		paths := []string{item.Key}
		if item.Operator == "$rename" {
			paths = append(paths, item.Value.(string))
		}
		for _, path := range paths {
			for i, part := range strings.Split(path, ".") {
				name, positional := arraySelector(part)
				if !positional {
					if strings.HasPrefix(part, "$[") {
						return nil, NewUpdateError(handlererrors.ErrBadValue, "invalid array update path '"+path+"'", command)
					}
					continue
				}
				if i == 0 || item.Operator == "$rename" || name != "" && !validArrayIdentifier(name) {
					return nil, NewUpdateError(handlererrors.ErrBadValue, "invalid array update path '"+path+"'", command)
				}
				if name != "" && filters[name] == nil {
					return nil, NewUpdateError(handlererrors.ErrBadValue, "no array filter for identifier '"+name+"' in path '"+path+"'", command)
				}
				used[name] = true
			}
		}
	}
	for name := range filters {
		if !used[name] {
			return nil, NewUpdateError(handlererrors.ErrFailedToParse, "unused array filter for identifier '"+name+"'", command)
		}
	}
	return filters, nil
}

func arrayFilterIdentifier(doc *types.Document) (string, error) {
	var name string
	for _, key := range doc.Keys() {
		var found []string
		switch key {
		case "$or", "$and", "$nor":
			list, ok := must.NotFail(doc.Get(key)).(*types.Array)
			if !ok || list.Len() == 0 {
				return "", fmt.Errorf("%s in arrayFilters requires a nonempty array of objects", key)
			}
			for i := 0; i < list.Len(); i++ {
				child, ok := must.NotFail(list.Get(i)).(*types.Document)
				if !ok {
					return "", fmt.Errorf("%s in arrayFilters requires an array of objects", key)
				}
				childName, err := arrayFilterIdentifier(child)
				if err != nil {
					return "", err
				}
				found = append(found, childName)
			}
		default:
			candidate, _, _ := strings.Cut(key, ".")
			if !validArrayIdentifier(candidate) {
				return "", fmt.Errorf("invalid array filter field %q", key)
			}
			found = []string{candidate}
		}
		for _, candidate := range found {
			if name != "" && name != candidate {
				return "", fmt.Errorf("array filter refers to both %q and %q", name, candidate)
			}
			name = candidate
		}
	}
	if name == "" {
		return "", fmt.Errorf("array filter does not specify an identifier")
	}
	return name, nil
}

type arrayUpdateTargets struct {
	before  *types.Array
	indexes map[int]struct{}
}

func resolveArrayUpdates(ctx context.Context, command string, doc, update *types.Document, filters map[string]*types.Document) (*types.Document, map[string]*arrayUpdateTargets, error) {
	var dynamic bool
	for _, op := range update.Keys() {
		fields := must.NotFail(update.Get(op)).(*types.Document)
		for _, key := range fields.Keys() {
			dynamic = dynamic || strings.Contains(key, "$[")
		}
	}
	if !dynamic {
		return update, nil, nil
	}
	targets := make(map[string]*arrayUpdateTargets)
	out := types.MakeDocument(update.Len())
	paths := make(map[string]bool)
	for _, item := range getSortedKVOps(update) {
		keys, err := expandArrayUpdatePath(ctx, doc, strings.Split(item.Key, "."), nil, filters, targets)
		if err != nil {
			return nil, nil, NewUpdateError(handlererrors.ErrBadValue, err.Error(), command)
		}
		raw, _ := out.Get(item.Operator)
		fields, _ := raw.(*types.Document)
		if fields == nil {
			fields = types.MakeDocument(len(keys))
			out.Set(item.Operator, fields)
		}
		for _, key := range keys {
			if paths[key] {
				return nil, nil, NewUpdateError(handlererrors.ErrConflictingUpdateOperators, "conflicting array updates at '"+key+"'", command)
			}
			paths[key] = true
			fields.Set(key, item.Value)
		}
	}
	for key := range paths {
		for i := range len(key) {
			if key[i] == '.' && paths[key[:i]] {
				return nil, nil, NewUpdateError(handlererrors.ErrConflictingUpdateOperators, "conflicting array updates at '"+key+"'", command)
			}
		}
	}
	return out, targets, nil
}

func expandArrayUpdatePath(ctx context.Context, doc *types.Document, parts []string, prefix []string, filters map[string]*types.Document, targets map[string]*arrayUpdateTargets) ([]string, error) {
	for i, part := range parts {
		name, selector := arraySelector(part)
		if !selector {
			prefix = append(prefix, part)
			continue
		}

		path := types.NewStaticPath(prefix...)
		value, err := doc.GetByPath(path)
		if err != nil {
			return nil, fmt.Errorf("The path '%s' must exist in the document in order to apply array updates.", path)
		}
		array, ok := value.(*types.Array)
		if !ok {
			return nil, fmt.Errorf("Cannot apply array updates to non-array element %s", path)
		}
		var keys []string
		for index := 0; index < array.Len(); index++ {
			if name != "" {
				element := must.NotFail(array.Get(index))
				matched, err := FilterDocumentContext(ctx, must.NotFail(types.NewDocument(name, element)), filters[name])
				if err != nil {
					return nil, err
				}
				if !matched {
					continue
				}
			}
			target := targets[path.String()]
			if target == nil {
				target = &arrayUpdateTargets{before: array.DeepCopy(), indexes: make(map[int]struct{})}
				targets[path.String()] = target
			}
			target.indexes[index] = struct{}{}
			child, err := expandArrayUpdatePath(ctx, doc, parts[i+1:], append(prefix, strconv.Itoa(index)), filters, targets)
			if err != nil {
				return nil, err
			}
			keys = append(keys, child...)
		}
		return keys, nil
	}
	return []string{strings.Join(prefix, ".")}, nil
}

// MongoDB reports a whole array when multiple matched elements changed, and
// the whole element when multiple elements matched but only one changed.
func describeExpandedArrayWrites(doc *types.Document, targets map[string]*arrayUpdateTargets) []string {
	var assigned []string
	for path, target := range targets {
		if len(target.indexes) < 2 {
			continue
		}
		value, _ := doc.GetByPath(must.NotFail(types.NewPathFromString(path)))
		after, ok := value.(*types.Array)
		if !ok {
			continue
		}
		changed := -1
		for index := range target.indexes {
			if types.Identical(must.NotFail(target.before.Get(index)), must.NotFail(after.Get(index))) {
				continue
			}
			if changed >= 0 {
				assigned = append(assigned, path)
				changed = -1
				break
			}
			changed = index
		}
		if changed >= 0 {
			assigned = append(assigned, path+"."+strconv.Itoa(changed))
		}
	}
	return assigned
}
