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

// Package metadata provides access to databases and collections information.
package metadata

import (
	"database/sql"
	"database/sql/driver"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

const (
	// DefaultColumn is a column name for all fields.
	DefaultColumn = backends.ReservedPrefix + "sjson"

	// IDColumn is the expression for the _id field.
	//
	// JSON_EXTRACT, not the `->` operator: `->` is MySQL's, and MARIADB DOES NOT
	// HAVE IT - every statement carrying one failed there with
	// "Error 1064 (42000): ... near '>'$._id')) STORED'", so a MariaDB instance
	// could not even create a collection. JSON_EXTRACT is the standard spelling and
	// works on both.
	IDColumn = "JSON_EXTRACT(" + DefaultColumn + ", '$._id')"

	// IDIndexColumn is a column name for MySQL generated column on the field '_id'.
	IDIndexColumn = DefaultColumn + "_id"

	// TableIndexColumn is a column name for MySQL generated column on the field 'table'.
	TableIndexColumn = DefaultColumn + "_table"

	// RecordIDColumn is a name for record IDs in capped and ordinary collections.
	RecordIDColumn = backends.ReservedPrefix + "record_id"
)

// Collection represents collection metadata.
//
// Collection value should be immutable to avoid data races.
// Use [deepCopy] to replace whole value instead of modifying fields of existing value.
type Collection struct {
	Validation        backends.ValidationOptions
	Name              string
	UUID              string
	TableName         string
	Indexes           Indexes
	CappedSize        int64
	CappedDocuments   int64
	RecordOrderColumn string // discovered from the physical table
}

// deepCopy returns a deep copy.
func (c *Collection) deepCopy() *Collection {
	if c == nil {
		return nil
	}

	return &Collection{
		Validation:        c.Validation,
		Name:              c.Name,
		UUID:              c.UUID,
		TableName:         c.TableName,
		Indexes:           c.Indexes.deepCopy(),
		CappedSize:        c.CappedSize,
		CappedDocuments:   c.CappedDocuments,
		RecordOrderColumn: c.RecordOrderColumn,
	}
}

// Capped returns true if collection is capped.
func (c Collection) Capped() bool {
	return c.CappedSize > 0
}

// Value implements driver.Valuer interface.
func (c Collection) Value() (driver.Value, error) {
	b, err := sjson.Marshal(c.marshal())
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	return b, nil
}

// Scan implements sql.Scanner interface.
func (c *Collection) Scan(src any) error {
	var doc *types.Document
	var err error

	switch src := src.(type) {
	case nil:
		*c = Collection{}
		return nil
	case []byte:
		doc, err = sjson.Unmarshal(src)
	case string:
		doc, err = sjson.Unmarshal([]byte(src))
	default:
		panic("can't scan collection")
	}

	if err != nil {
		return lazyerrors.Error(err)
	}

	if err = c.unmarshal(doc); err != nil {
		return lazyerrors.Error(err)
	}

	return nil
}

// marshal returns the [*types.Document] for that collection.
func (c *Collection) marshal() *types.Document {
	doc := must.NotFail(types.NewDocument(
		"_id", c.Name,
		"uuid", c.UUID,
		"table", c.TableName,
		"indexes", c.Indexes.marshal(),
		"cappedSize", c.CappedSize,
		"cappedDocuments", c.CappedDocuments,
	))
	if c.Validation.Validator != "" {
		doc.Set("validator", c.Validation.Validator)
	}
	if c.Validation.Level != "" {
		doc.Set("validationLevel", c.Validation.Level)
	}
	if c.Validation.Action != "" {
		doc.Set("validationAction", c.Validation.Action)
	}
	return doc
}

// unmarshal sets collection metadata from [*types.Document].
func (c *Collection) unmarshal(doc *types.Document) error {
	c.Validation = backends.ValidationOptions{}
	for key, dst := range map[string]*string{"validator": &c.Validation.Validator, "validationLevel": &c.Validation.Level, "validationAction": &c.Validation.Action} {
		if doc.Has(key) {
			value, _ := doc.Get(key)
			var ok bool
			if *dst, ok = value.(string); !ok {
				return lazyerrors.Errorf("invalid collection metadata field %s", key)
			}
		}
	}
	v, _ := doc.Get("_id")
	c.Name, _ = v.(string)

	if c.Name == "" {
		return lazyerrors.New("collection name is empty")
	}

	v, _ = doc.Get("table")
	c.TableName, _ = v.(string)

	if c.TableName == "" {
		return lazyerrors.New("table name is empty")
	}

	v, _ = doc.Get("indexes")
	i, _ := v.(*types.Array)

	if i == nil {
		return lazyerrors.New("indexes are empty")
	}

	if err := c.Indexes.unmarshal(i); err != nil {
		return lazyerrors.Error(err)
	}

	if v, _ := doc.Get("uuid"); v != nil {
		c.UUID = v.(string)
	}

	if v, _ := doc.Get("cappedSize"); v != nil {
		c.CappedSize = v.(int64)
	}

	if v, _ := doc.Get("cappedDocuments"); v != nil {
		c.CappedDocuments = v.(int64)
	}

	return nil
}

// check interfaces
var (
	_ driver.Valuer = Collection{}
	_ sql.Scanner   = (*Collection)(nil)
)
