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
	"strings"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/types"
)

// timeSeriesUpdateRestriction returns the first time-series restriction violated by update.
func timeSeriesUpdateRestriction(opts *backends.TimeSeriesOptions, update *common.Update, filter *types.Document) string {
	switch {
	case !update.Multi:
		return "Cannot perform a non-multi update on a time-series collection"
	case update.Upsert:
		return "Cannot perform an upsert on a time-series collection"
	case !opts.HasMetaField:
		return "Cannot perform an update on a time-series collection that does not have a metaField"
	case update.Pipeline != nil:
		return "Cannot perform an update on a time-series collection using a pipeline update"
	case !update.HasUpdateOperators:
		return "Cannot perform an update on a time-series collection using a replacement document"
	}

	if message := timeSeriesFilterRestriction(filter, opts.MetaField); message != "" {
		return message
	}

	message := fmt.Sprintf("Cannot perform an update on a time-series collection which updates a field that is not the metaField '%s'", opts.MetaField)
	for _, operator := range update.Update.Keys() {
		value, _ := update.Update.Get(operator)
		fields, ok := value.(*types.Document)
		if !ok {
			continue // Modifier type errors are handled by the normal update validator.
		}

		for _, path := range fields.Keys() {
			if !timeSeriesMetaPath(path, opts.MetaField) {
				return message
			}

			if operator == "$rename" {
				value, _ := fields.Get(path)
				if target, ok := value.(string); ok && !timeSeriesMetaPath(target, opts.MetaField) {
					return message
				}
			}
		}
	}

	return ""
}

func timeSeriesMetaPath(path, metaField string) bool {
	root, _, _ := strings.Cut(path, ".")
	return root == metaField
}

// timeSeriesFilterRestriction examines query paths, leaving field values and
// predicate syntax to the normal matcher.
func timeSeriesFilterRestriction(filter *types.Document, metaField string) string {
	if filter == nil {
		return ""
	}

	for _, key := range filter.Keys() {
		switch key {
		case "$and", "$or", "$nor":
			value, _ := filter.Get(key)
			clauses, ok := value.(*types.Array)
			if !ok {
				continue
			}

			for i := 0; i < clauses.Len(); i++ {
				value, _ := clauses.Get(i)
				if clause, ok := value.(*types.Document); ok {
					if message := timeSeriesFilterRestriction(clause, metaField); message != "" {
						return message
					}
				}
			}
		case "$comment":
			continue
		case "$expr":
			return "Cannot use $expr when performing an update or delete on a time-series collection"
		default:
			if !timeSeriesMetaPath(key, metaField) {
				return fmt.Sprintf("Cannot perform an update or delete on a time-series collection when querying on a field that is not the metaField '%s'", metaField)
			}
		}
	}

	return ""
}
