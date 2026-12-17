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

package metadata

import (
	"context"
	"fmt"
	"os"

	"github.com/google/uuid"

	"github.com/FerretDB/FerretDB/internal/util/fsql"
)

func deploymentDatabase(name string) bool {
	return name != "admin" && name != "config" && name != "local"
}

func (r *Registry) configureDeployment(name string, db *fsql.DB) {
	path := r.p.DeploymentFile()
	if !deploymentDatabase(name) {
		return
	}
	db.OnBegin = func(ctx context.Context, tx *fsql.Tx) (func() error, error) {
		if path == "" {
			uri := r.memoryJournal.Load()
			if uri == nil {
				return nil, nil
			}
			return enlistDeployment(ctx, tx, *uri, name)
		}
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("invalid deployment journal file")
		}
		return enlistDeployment(ctx, tx, path, name)
	}
}

// OpenDeploymentJournal initializes a durable journal outside the user
// database files. A write transaction checks for it even in another registry.
func (r *Registry) OpenDeploymentJournal(ctx context.Context) (*ChangeJournal, error) {
	r.rw.Lock()
	defer r.rw.Unlock()
	path := r.p.DeploymentFile()

	if r.deployment == nil {
		// Only the internal journal shares its cache. A random name keeps
		// independent registries isolated even when their source URIs match.
		var memoryURI string
		if path == "" {
			if prior := r.memoryJournal.Load(); prior != nil {
				// A canceled initialization may have attached some databases.
				memoryURI = *prior
			} else {
				memoryURI = "file:deployment-" + uuid.NewString() + "?mode=memory&cache=shared"
			}
		} else if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
			return nil, fmt.Errorf("invalid deployment journal file")
		} else if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		db, err := r.p.OpenDeployment(memoryURI)
		if err != nil {
			return nil, err
		}
		err = db.InTransaction(ctx, func(tx *fsql.Tx) error {
			for _, q := range []string{
				`CREATE TABLE IF NOT EXISTS deployment_state (slot INTEGER PRIMARY KEY CHECK(slot=1),id TEXT NOT NULL,seconds INTEGER NOT NULL,inc INTEGER NOT NULL) STRICT`,
				`CREATE TABLE IF NOT EXISTS deployment_events (seq INTEGER PRIMARY KEY AUTOINCREMENT,db_name TEXT NOT NULL,collection TEXT NOT NULL,wall_time INTEGER NOT NULL,operation TEXT NOT NULL,before_doc ANY,after_doc ANY,total_bytes INTEGER NOT NULL) STRICT`,
				`CREATE INDEX IF NOT EXISTS deployment_bytes ON deployment_events(total_bytes)`,
			} {
				if _, err := tx.ExecContext(ctx, q); err != nil {
					return err
				}
			}
			_, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO deployment_state VALUES(1,?,0,0)", uuid.NewString())
			return err
		})
		if err != nil {
			_ = db.Close()
			return nil, err
		}
		if path == "" {
			r.memoryJournal.Store(&memoryURI)
		}
		// Drain transactions started before the file appeared. Enlisting
		// existing files also seeds the clock from their retained high-water marks.
		for _, name := range r.p.List(ctx) {
			if !deploymentDatabase(name) {
				continue
			}
			source := r.p.GetExisting(ctx, name)
			if source == nil {
				continue
			}
			if err = source.InTransaction(ctx, func(*fsql.Tx) error { return nil }); err != nil {

				_ = db.Close()
				return nil, err
			}
		}
		r.deployment = db
	}
	j := &ChangeJournal{deployment: true, databaseWide: true, db: r.deployment}
	err := j.db.QueryRowContext(ctx, "SELECT id,COALESCE((SELECT max(seq) FROM deployment_events),0) FROM deployment_state WHERE slot=1").Scan(&j.CollectionID, &j.Position)
	if err != nil {
		return nil, err
	}
	return j, nil
}

// Enlist the deployment journal on the exact connection doing the write.
// Acquire its writer lock before sampling either clock. The local triggers
// assign increments in row order, including for multi-row statements.
func enlistDeployment(ctx context.Context, tx *fsql.Tx, path, name string) (func() error, error) {
	var registered, attached bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM main.sqlite_schema WHERE name=? AND type='table'),EXISTS(SELECT 1 FROM pragma_database_list WHERE name='deployment')`, metadataTableName).Scan(&registered, &attached); err != nil || !registered {
		return nil, err
	}
	if !attached {
		if _, err := tx.ExecContext(ctx, "ATTACH DATABASE ? AS deployment", path); err != nil {
			return nil, err
		}
	}
	if _, err := tx.ExecContext(ctx, "UPDATE deployment.deployment_state SET inc=inc WHERE slot=1"); err != nil {
		return nil, err
	}
	id, position, err := DatabaseJournalPosition(ctx, tx)
	if err != nil {
		return nil, err
	}
	if id == "" {
		j := new(ChangeJournal)
		if err := installDatabaseJournal(ctx, tx, j); err != nil {
			return nil, err
		}
		id, position = j.CollectionID, j.Position
	}
	if err := ensureChangeClock(ctx, tx); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE `+changeClock+` SET (seconds,inc)=(SELECT seconds,inc FROM deployment.deployment_state)
 WHERE (seconds,inc)<(SELECT seconds,inc FROM deployment.deployment_state)`); err != nil {
		return nil, err
	}
	// Capture the original journal identity. Dropping a database rotates its
	// journal before commit, but the drop records are in the previous one.
	return func() error {
		if _, err := tx.ExecContext(ctx, `UPDATE deployment.deployment_state SET (seconds,inc)=(SELECT seconds,inc FROM `+changeClock+`)`); err != nil {
			return err
		}
		// An oversized transaction may already have evicted its earliest
		// changes. Preserve that gap in the sequence and retire the preceding
		// prefix so the cursor's history check rejects stale checkpoints.
		var earliest, head int64
		if err := tx.QueryRowContext(ctx, "SELECT COALESCE(min(seq),0),(SELECT COALESCE(max(seq),0) FROM deployment.deployment_events) FROM main."+journalTable(id)+" WHERE seq>?", position).Scan(&earliest, &head); err != nil {
			return err
		}
		if earliest == 0 {
			return nil
		}
		if earliest > position+1 {
			if _, err := tx.ExecContext(ctx, "DELETE FROM deployment.deployment_events"); err != nil {
				return err
			}
		}
		q := `INSERT INTO deployment.deployment_events(seq,db_name,collection,wall_time,operation,before_doc,after_doc,total_bytes)
 SELECT ?1+(seq-?2),?3,collection,wall_time,operation,before_doc,after_doc,
 COALESCE((SELECT max(total_bytes) FROM deployment.deployment_events),0)+
 sum(COALESCE(length(CAST(before_doc AS BLOB)),0)+COALESCE(length(CAST(after_doc AS BLOB)),0)+32) OVER (ORDER BY seq)
 FROM main.` + journalTable(id) + ` WHERE seq>?2 AND substr(operation,instr(operation,':')+1)<>'invalidate' ORDER BY seq`
		if _, err := tx.ExecContext(ctx, q, head, position, name); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM deployment.deployment_events WHERE seq<(SELECT max(seq) FROM deployment.deployment_events)
 AND (seq<=(SELECT max(seq) FROM deployment.deployment_events)-? OR total_bytes<=(SELECT max(total_bytes) FROM deployment.deployment_events)-?)`, changeJournalMaxEvents, changeJournalMaxBytes)
		return err
	}, nil
}
