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

	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// CollectionChange describes a committed collection namespace operation.
type CollectionChange struct {
	Operation          string
	Name               string
	UUID               string
	Target             string
	DropTargetUUID     string
	CappedSize         int64
	CappedDocuments    int64
	Indexes            *types.Array
	ImagesEnabled      bool
	ModifiedImages     *bool
	Validation         ValidationOptions
	PreviousValidation *ValidationOptions
	ModifiedIndex      *types.Document
	PreviousIndex      *PreviousIndexOptions
}

// Visible reports whether the operation is in a database watch's collection scope.
func (c CollectionChange) Visible() bool {
	return !strings.HasPrefix(c.Name, "system.")
}

// EventFields returns the optional metadata persisted alongside a lifecycle event.
func (c CollectionChange) EventFields(database string) (*types.Document, error) {
	event := types.MakeDocument(3)
	if id, err := uuid.Parse(c.UUID); err == nil {
		event.Set("collectionUUID", types.Binary{B: id[:], Subtype: types.BinaryUUID})
	}

	switch c.Operation {
	case "create":
		key := must.NotFail(types.NewDocument("_id", int32(1)))
		index := must.NotFail(types.NewDocument("v", int32(2), "key", key, "name", DefaultIndexName))
		description, err := c.collectionOptions(c.Validation)
		if err != nil {
			return nil, err
		}
		description.Set("idIndex", index)
		event.Set("operationDescription", description)
	case "modify":
		if c.PreviousValidation != nil {
			description := types.MakeDocument(3)
			if err := c.Validation.AppendTo(description); err != nil {
				return nil, err
			}
			if c.ModifiedIndex != nil {
				description.Set("index", c.ModifiedIndex)
			}
			if c.ModifiedImages != nil {
				description.Set("changeStreamPreAndPostImages", must.NotFail(types.NewDocument("enabled", *c.ModifiedImages)))
			}
			previous, err := c.collectionOptions(*c.PreviousValidation)
			if err != nil {
				return nil, err
			}
			if id, err := event.Get("collectionUUID"); err == nil {
				previous.Set("uuid", id)
			}
			event.Set("operationDescription", description)
			state := must.NotFail(types.NewDocument("collectionOptions", previous))
			if old := c.PreviousIndex; old != nil {
				opts := types.MakeDocument(3)
				if old.Expiration != nil {
					opts.Set("expireAfterSeconds", int64(*old.Expiration))
				}
				if old.Hidden != nil {
					opts.Set("hidden", *old.Hidden)
				}
				if old.PrepareUnique != nil {
					opts.Set("prepareUnique", *old.PrepareUnique)
				}
				state.Set("indexOptions", opts)
			}
			event.Set("stateBeforeChange", state)
			break
		}
		options := must.NotFail(types.NewDocument("enabled", c.ImagesEnabled))
		event.Set("operationDescription", must.NotFail(types.NewDocument("changeStreamPreAndPostImages", options)))
	case "createIndexes", "dropIndexes":
		event.Set("operationDescription", must.NotFail(types.NewDocument("indexes", c.Indexes)))

	case "rename":
		target := must.NotFail(types.NewDocument("db", database, "coll", c.Target))
		event.Set("to", target)
		event.Set("ns", must.NotFail(types.NewDocument("db", database, "coll", c.Name)))
		description := must.NotFail(types.NewDocument("to", target.DeepCopy()))
		if id, err := uuid.Parse(c.DropTargetUUID); err == nil {
			description.Set("dropTarget", types.Binary{B: id[:], Subtype: types.BinaryUUID})
		}
		event.Set("operationDescription", description)
	}
	return event, nil
}

// CollectionIndexChanges emits one creation event per batch and one removal
// event per dropped index, preserving the index order within the operation.
func CollectionIndexChanges(operation, collection, id string, indexes []IndexInfo) []CollectionChange {
	change := CollectionChange{Operation: operation, Name: collection, UUID: id}
	if operation == "dropIndexes" {
		result := make([]CollectionChange, 0, len(indexes))
		for _, index := range indexes {
			change.Indexes = must.NotFail(types.NewArray(index.Document()))
			result = append(result, change)
		}
		return result
	}
	change.Indexes = types.MakeArray(len(indexes))
	for _, index := range indexes {
		change.Indexes.Append(index.Document())
	}
	return []CollectionChange{change}
}

func (c CollectionChange) collectionOptions(validation ValidationOptions) (*types.Document, error) {
	description := types.MakeDocument(4)
	if c.CappedSize > 0 {
		description.Set("capped", true)
		description.Set("size", c.CappedSize)
		if c.CappedDocuments > 0 {
			description.Set("max", c.CappedDocuments)
		}
	}
	if c.ImagesEnabled {
		description.Set("changeStreamPreAndPostImages", must.NotFail(types.NewDocument("enabled", true)))
	}

	if err := validation.AppendTo(description); err != nil {
		return nil, err
	}
	// MongoDB omits an empty validator from stored options but includes it
	// in the modify operation that clears the rule.
	if value, _ := description.Get("validator"); value != nil && value.(*types.Document).Len() == 0 {
		description.Remove("validator")
	}
	return description, nil
}

// AppendTo exposes only options explicitly stored in the catalog.
func (v ValidationOptions) AppendTo(doc *types.Document) error {
	if v.Validator != "" {
		filter, err := sjson.Unmarshal([]byte(v.Validator))
		if err != nil {
			return err
		}
		doc.Set("validator", filter)
	}
	if v.Level != "" {
		doc.Set("validationLevel", v.Level)
	}
	if v.Action != "" {
		doc.Set("validationAction", v.Action)
	}
	return nil
}
