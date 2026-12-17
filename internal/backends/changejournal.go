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
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/FerretDB/FerretDB/internal/types"
)

// ErrChangeJournalUnsupported indicates that a storage backend cannot record changes.
var ErrChangeJournalUnsupported = errors.New("storage backend does not support a change journal")

// ErrChangeJournalInvalidated indicates the collection identity no longer matches the open journal.
var ErrChangeJournalInvalidated = errors.New("change journal collection was dropped or renamed")

// ChangeJournalCollection is implemented by collections with transactional change recording.
type ChangeJournalCollection interface {
	// OpenChangeJournal enables recording and obtains the current position in
	// the same transaction. A nil journal represents a missing collection.
	OpenChangeJournal(context.Context) (ChangeJournal, error)
}

// DatabaseChangeJournalNamespace identifies the database-wide command cursor and archive.
const DatabaseChangeJournalNamespace = "$cmd.aggregate"

// ChangeJournalArchive opens a retained namespace journal by its token identity.
// next is the reserved journal for the next incarnation of the same namespace.
type ChangeJournalArchive interface {
	OpenArchivedChangeJournal(ctx context.Context, id string) (journal ChangeJournal, next string, err error)
}

// RetiredChangeJournalLimit bounds archived histories per database.
const RetiredChangeJournalLimit = 8

// OpenArchivedChangeJournal delegates access to retained journals.
func (cc *collectionContract) OpenArchivedChangeJournal(ctx context.Context, id string) (ChangeJournal, string, error) {
	c, ok := cc.c.(ChangeJournalArchive)
	if !ok {
		return nil, "", nil
	}
	return c.OpenArchivedChangeJournal(ctx, id)
}

// ChangeJournalDatabase is implemented by databases with a shared transaction journal.
type ChangeJournalDatabase interface {
	OpenDatabaseChangeJournal(context.Context) (ChangeJournal, error)
}

// DeploymentChangeJournal records changes across non-system databases.
type DeploymentChangeJournal interface {
	OpenDeploymentChangeJournal(context.Context) (ChangeJournal, error)
}

// OpenDeploymentChangeJournal delegates deployment recording when available.
func (dc *databaseContract) OpenDeploymentChangeJournal(ctx context.Context) (ChangeJournal, error) {
	db, ok := dc.db.(DeploymentChangeJournal)
	if !ok {
		return nil, ErrChangeJournalUnsupported
	}
	return db.OpenDeploymentChangeJournal(ctx)
}

// ChangeStreamImageDatabase updates the image policy and any accompanying validation patch atomically.
type ChangeStreamImageDatabase interface {
	SetChangeStreamImages(ctx context.Context, name string, enabled bool, validation ValidationOptions) error
}

// SetChangeStreamImages delegates image policy changes when supported.
func (dc *databaseContract) SetChangeStreamImages(ctx context.Context, name string, enabled bool, validation ValidationOptions) error {
	if err := validateCollectionName(name); err != nil {
		return err
	}
	db, ok := dc.db.(ChangeStreamImageDatabase)
	if !ok {
		return ErrChangeJournalUnsupported
	}
	return db.SetChangeStreamImages(ctx, name, enabled, validation)
}

// OpenDatabaseChangeJournal delegates database-wide recording when supported.
func (dc *databaseContract) OpenDatabaseChangeJournal(ctx context.Context) (ChangeJournal, error) {
	db, ok := dc.db.(ChangeJournalDatabase)
	if !ok {
		return nil, ErrChangeJournalUnsupported
	}
	return db.OpenDatabaseChangeJournal(ctx)
}

// ChangeJournal reads persisted changes for a single namespace incarnation.
type ChangeJournal interface {
	CollectionID() string
	Position() int64
	Read(context.Context, int64, int) (ChangeBatch, error)
}

// ChangeBatch is a page of events and the retained sequence bounds from the same snapshot.
type ChangeBatch struct {
	Earliest int64
	Latest   int64
	Retired  bool
	Records  []ChangeRecord
}

// ChangeRecord holds the images committed by one mutation.
type ChangeRecord struct {
	Database       string          // Source database for a deployment event.
	ClusterTime    types.Timestamp // Shared logical time, zero for legacy journal entries.
	Sequence       int64
	WallTime       time.Time
	Operation      string
	Collection     string
	CollectionUUID types.Binary
	Before, After  *types.Document
	UpdatePaths    UpdateJournalPaths
	ImagesDisabled bool
}

// UpdateJournalPaths preserves modifier intent that cannot be inferred from images.
type UpdateJournalPaths struct {
	Pipeline    bool     `json:"pipeline,omitempty"`    // The update was computed by an aggregation pipeline.
	Assigned    []string `json:"assigned,omitempty"`    // Complete values written by a modifier.
	Indexed     []string `json:"indexed,omitempty"`     // Arrays whose added elements use indexed paths.
	ArrayWrites []string `json:"arrayWrites,omitempty"` // Explicit indexes written beyond an existing array.
}

// Empty reports whether image comparison needs any modifier-specific overrides.
func (p UpdateJournalPaths) Empty() bool {
	return !p.Pipeline && len(p.Assigned) == 0 && len(p.Indexed) == 0 && len(p.ArrayWrites) == 0
}

// JournalOperation encodes update paths without changing the journal schema.
func (p UpdateJournalPaths) JournalOperation() (string, error) {
	var payload any = p
	if !p.Pipeline && len(p.Indexed) == 0 && len(p.ArrayWrites) == 0 {
		// Keep the original payload format for updates that only assign values.
		payload = p.Assigned
	}
	data, err := json.Marshal(payload)
	return "update:" + string(data), err
}

// DecodeJournalOperation reads the collection identity and update provenance from the journal operation.
func (r *ChangeRecord) DecodeJournalOperation(operation string) error {
	// Older journals have no timestamp prefix. Operation suffixes remain
	// available to the transaction's update classification queries.
	if raw, ok := strings.CutPrefix(operation, "@"); ok {
		stamp, op, found := strings.Cut(raw, ":")
		value, err := strconv.ParseInt(stamp, 10, 64)
		if !found || err != nil {
			return errors.New("invalid change journal timestamp")
		}
		r.ClusterTime = types.Timestamp(value)
		operation = op
	}

	if id, rest, ok := strings.Cut(operation, "|"); ok && len(id) == 36 {
		if parsed, err := uuid.Parse(id); err == nil {
			r.CollectionUUID = types.Binary{B: parsed[:], Subtype: types.BinaryUUID}
			operation = rest
		}
	}
	// Keep the stored before and after documents for update deltas even when
	// the collection setting makes them unavailable as change-stream images.
	operation, r.ImagesDisabled = strings.CutPrefix(operation, "!")
	if paths, ok := strings.CutPrefix(operation, "update:"); ok {
		r.Operation = "update"
		if strings.HasPrefix(paths, "{") {
			return json.Unmarshal([]byte(paths), &r.UpdatePaths)
		}
		return json.Unmarshal([]byte(paths), &r.UpdatePaths.Assigned)
	}
	r.Operation = operation
	return nil
}

// OpenChangeJournal delegates the optional capability without claiming support
// for every implementation behind a collection contract.
func (cc *collectionContract) OpenChangeJournal(ctx context.Context) (ChangeJournal, error) {
	c, ok := cc.c.(ChangeJournalCollection)
	if !ok {
		return nil, ErrChangeJournalUnsupported
	}
	return c.OpenChangeJournal(ctx)
}

// OpenArchivedChangeJournal delegates access to retained database journals.
func (dc *databaseContract) OpenArchivedChangeJournal(ctx context.Context, id string) (ChangeJournal, string, error) {
	source, ok := dc.db.(ChangeJournalArchive)
	if !ok {
		return nil, "", nil
	}
	return source.OpenArchivedChangeJournal(ctx, id)
}
