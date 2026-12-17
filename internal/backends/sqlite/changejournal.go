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

package sqlite

import (
	"context"
	"time"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/sqlite/metadata"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
)

// OpenChangeJournal implements backends.ChangeJournalCollection.
func (c *collection) OpenChangeJournal(ctx context.Context) (backends.ChangeJournal, error) {
	journal, err := c.r.OpenChangeJournal(ctx, c.dbName, c.name)
	if err != nil || journal == nil {
		return nil, err
	}
	return &changeJournal{journal}, nil
}

// OpenArchivedChangeJournal implements backends.ChangeJournalArchive.
func (c *collection) OpenArchivedChangeJournal(ctx context.Context, id string) (backends.ChangeJournal, string, error) {
	journal, next, err := c.r.OpenArchivedJournal(ctx, c.dbName, c.name, id)
	if err != nil || journal == nil {
		return nil, "", err
	}
	return &changeJournal{journal}, next, nil
}

// OpenDatabaseChangeJournal implements backends.ChangeJournalDatabase.
func (db *database) OpenDatabaseChangeJournal(ctx context.Context) (backends.ChangeJournal, error) {
	journal, err := db.r.OpenDatabaseJournal(ctx, db.name)
	if err != nil {
		return nil, err
	}
	return &changeJournal{journal}, nil
}

// OpenArchivedChangeJournal implements backends.ChangeJournalArchive.
func (db *database) OpenArchivedChangeJournal(ctx context.Context, id string) (backends.ChangeJournal, string, error) {
	journal, next, err := db.r.OpenArchivedJournal(ctx, db.name, backends.DatabaseChangeJournalNamespace, id)
	if err != nil || journal == nil {
		return nil, "", err
	}
	return &changeJournal{journal}, next, nil
}

type changeJournal struct {
	journal *metadata.ChangeJournal
}

func (j *changeJournal) CollectionID() string { return j.journal.CollectionID }
func (j *changeJournal) Position() int64      { return j.journal.Position }

func (j *changeJournal) Read(ctx context.Context, sequence int64, limit int) (backends.ChangeBatch, error) {
	batch, err := j.journal.Read(ctx, sequence, limit)
	if err != nil {
		return backends.ChangeBatch{}, err
	}
	result := backends.ChangeBatch{Earliest: batch.Earliest, Latest: batch.Latest, Retired: batch.Retired}
	for _, event := range batch.Records {
		before, err := decodeChangeDocument(event.Before)
		if err != nil {
			return backends.ChangeBatch{}, err
		}
		after, err := decodeChangeDocument(event.After)
		if err != nil {
			return backends.ChangeBatch{}, err
		}
		record := backends.ChangeRecord{
			Sequence: event.Sequence, WallTime: time.UnixMilli(event.WallTimeMillis).UTC(),
			Database: event.Database, Collection: event.Collection, Before: before, After: after,
		}
		if err := record.DecodeJournalOperation(event.Operation); err != nil {
			return backends.ChangeBatch{}, err
		}
		result.Records = append(result.Records, record)
	}
	return result, nil
}

func decodeChangeDocument(raw []byte) (*types.Document, error) {
	if raw == nil {
		return nil, nil
	}
	text, err := storedJSON(raw)
	if err != nil {
		return nil, err
	}
	return sjson.Unmarshal(text)
}

var (
	_ backends.ChangeJournal           = (*changeJournal)(nil)
	_ backends.ChangeJournalCollection = (*collection)(nil)
	_ backends.ChangeJournalDatabase   = (*database)(nil)
)

// OpenDeploymentChangeJournal opens a deployment watch through admin.
func (db *database) OpenDeploymentChangeJournal(ctx context.Context) (backends.ChangeJournal, error) {
	if db.name != "admin" {
		return nil, backends.ErrChangeJournalUnsupported
	}
	j, err := db.r.OpenDeploymentJournal(ctx)
	if err != nil {
		return nil, err
	}
	return &changeJournal{j}, nil
}
