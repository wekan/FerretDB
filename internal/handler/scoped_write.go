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
	"strings"

	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
)

// hasScopedWrite checks the complete command before dispatch, including all
// OP_MSG sequence entries. An upsert requires insert even if a row matches.
func hasScopedWrite(ctx context.Context, db string, doc *types.Document) bool {
	name := doc.Command()
	target, _ := doc.Get(name)
	coll, ok := target.(string)
	if !ok || coll == "" || strings.HasPrefix(coll, "system.") || strings.HasPrefix(coll, "$") {
		return false
	}
	has := func(action string) bool { return common.HasCollectionAction(ctx, db, coll, action) }
	switch name {
	case "insert":
		return has("insert")
	case "delete":
		return has("remove")
	case "update":
		if !has("update") {
			return false
		}
		raw, _ := doc.Get("updates")
		updates, _ := raw.(*types.Array)
		for i := range updates.Len() {
			item, _ := updates.Get(i)
			spec, _ := item.(*types.Document)
			if flag, _ := spec.Get("upsert"); flag != nil {
				upsert, err := handlerparams.GetBoolOptionalParam("upsert", flag)
				if err == nil && upsert {
					return has("insert")
				}
			}
		}
		return true
	case "findAndModify", "findandmodify":
		if !common.HasDatabaseRole(ctx, db, false) && !has("find") {
			return false
		}
		remove, _ := doc.Get("remove")
		if remove == true {
			return has("remove")
		}
		upsert, _ := doc.Get("upsert")
		return has("update") && (upsert != true || has("insert"))
	}
	return false
}
