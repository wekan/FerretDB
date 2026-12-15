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

package backends

import (
	"strings"

	"github.com/google/uuid"

	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// CollectionChange describes a committed collection namespace operation.
type CollectionChange struct {
	Operation       string
	Name            string
	UUID            string
	Target          string
	CappedSize      int64
	CappedDocuments int64
}

// Visible reports whether the operation is in a database watch's collection scope.
func (c CollectionChange) Visible() bool {
	return !strings.HasPrefix(c.Name, "system.")
}

// EventFields returns the optional metadata persisted alongside a lifecycle event.
func (c CollectionChange) EventFields(database string) *types.Document {
	event := types.MakeDocument(3)
	if id, err := uuid.Parse(c.UUID); err == nil {
		event.Set("collectionUUID", types.Binary{B: id[:], Subtype: types.BinaryUUID})
	}

	switch c.Operation {
	case "create":
		key := must.NotFail(types.NewDocument("_id", int32(1)))
		index := must.NotFail(types.NewDocument("v", int32(2), "key", key, "name", DefaultIndexName))
		description := must.NotFail(types.NewDocument("idIndex", index))
		if c.CappedSize > 0 {
			description.Set("capped", true)
			description.Set("size", c.CappedSize)
			if c.CappedDocuments > 0 {
				description.Set("max", c.CappedDocuments)
			}
		}
		event.Set("operationDescription", description)
	case "rename":
		target := must.NotFail(types.NewDocument("db", database, "coll", c.Target))
		event.Set("to", target)
		event.Set("operationDescription", must.NotFail(types.NewDocument("to", target.DeepCopy())))
	}
	return event
}
