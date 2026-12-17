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

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/postgresql/metadata/pool"
)

const deploymentTable = deploymentSchema + ".changes"

func deploymentDatabase(name string) bool {
	return name != "admin" && name != "config" && name != "local"
}

func deploymentActive(ctx context.Context, tx pgx.Tx) (bool, error) {
	var active bool
	err := tx.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", deploymentTable).Scan(&active)
	return active, err
}

// Copy committed database events in their original transaction. Later
// modifier classification updates the matching copy, including multi-updates.
// Database invalidations end only that database's cursor.
const deploymentTriggerSQL = `CREATE FUNCTION ` + deploymentSchema + `.record_change() RETURNS trigger
 LANGUAGE plpgsql SET search_path = pg_catalog AS $body$
 DECLARE event_seq bigint; cumulative bigint;
 BEGIN
 IF NEW.seq=0 OR split_part(NEW.operation, ':', 2)='invalidate' THEN RETURN NULL; END IF;
 IF TG_OP='UPDATE' THEN
   UPDATE ` + deploymentTable + ` SET operation=NEW.operation
    WHERE source_id=TG_ARGV[0] AND source_seq=NEW.seq;
   RETURN NULL;
 END IF;
 UPDATE ` + deploymentTable + ` SET total=total+1,
   bytes=bytes+coalesce(octet_length(NEW.before_image::text),0)+coalesce(octet_length(NEW.after_image::text),0)+32
   WHERE seq=0 RETURNING total,bytes INTO STRICT event_seq,cumulative;
 INSERT INTO ` + deploymentTable + ` (seq,bytes,wall_time,operation,before_image,after_image,db_name,collection,source_id,source_seq)
 VALUES(event_seq,cumulative,NEW.wall_time,NEW.operation,NEW.before_image,NEW.after_image,TG_TABLE_SCHEMA,NEW.collection,TG_ARGV[0],NEW.seq);
 DELETE FROM ` + deploymentTable + ` WHERE seq>0 AND seq<event_seq AND
 (seq<=event_seq-10000 OR bytes<=cumulative-67108864);
 RETURN NULL;
 END;
 $body$`

func (j *changeJournal) attachDeployment(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, "CREATE TRIGGER _ferretdb_deployment AFTER INSERT OR UPDATE OF operation ON "+j.table+
		" FOR EACH ROW EXECUTE FUNCTION "+deploymentSchema+".record_change("+quoteString(j.id)+")")
	return err
}

func enableDeploymentDatabase(ctx context.Context, tx pgx.Tx, name string) error {
	if err := ensureRetiredJournals(ctx, tx, name); err != nil {
		return err
	}
	id, err := databaseJournalID(ctx, tx, name)
	if err != nil {
		return err
	}
	existing := id != ""
	if !existing {
		id = uuid.NewString()
	}
	j := &changeJournal{dbName: name, id: id, table: changeJournalName(name, id), databaseWide: true}
	if existing {
		return j.attachDeployment(ctx, tx)
	}
	return j.installDatabase(ctx, tx)
}

// OpenDeploymentJournal atomically enables recording on existing databases.
// Collection creation takes a shared advisory lock and checks for this table
// so concurrent and future databases join the journal without a polling gap.
func (r *Registry) OpenDeploymentJournal(ctx context.Context) (backends.ChangeJournal, error) {
	p, err := r.getPool(ctx)
	if err != nil {
		return nil, err
	}
	if !r.NativePostgreSQL() {
		return nil, backends.ErrChangeJournalUnsupported
	}
	j := &changeJournal{pool: p, table: deploymentTable, deployment: true, databaseWide: true}
	err = pool.InTransaction(ctx, p, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtext('ferretdb deployment journal'))"); err != nil {
			return err
		}
		active, err := deploymentActive(ctx, tx)
		if err != nil {
			return err
		}
		if !active {
			if err := ensureChangeClock(ctx, tx); err != nil {
				return err
			}
			for _, stmt := range []string{
				"CREATE TABLE " + deploymentTable + ` (seq bigint PRIMARY KEY,total bigint, bytes bigint NOT NULL, wall_time timestamptz, operation text NOT NULL,
 before_image jsonb,after_image jsonb,db_name text,collection text,source_id text,source_seq bigint, UNIQUE(source_id,source_seq))`,
				"CREATE INDEX ON " + deploymentTable + "(bytes) WHERE seq>0", deploymentTriggerSQL,
			} {
				if _, err := tx.Exec(ctx, stmt); err != nil {
					return err
				}
			}
			if _, err := tx.Exec(ctx, "INSERT INTO "+deploymentTable+"(seq,total,bytes,operation) VALUES(0,0,0,$1)", uuid.NewString()); err != nil {
				return err
			}
			rows, err := tx.Query(ctx, `SELECT n.nspname::text FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
 WHERE c.relname=$1 AND c.relkind='r' ORDER BY n.nspname`, metadataTableName)
			if err != nil {
				return err
			}
			names, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if err != nil {
				return err
			}
			for _, name := range names {
				if deploymentDatabase(name) {
					if err := enableDeploymentDatabase(ctx, tx, name); err != nil {
						return err
					}
				}
			}
		}
		return tx.QueryRow(ctx, "SELECT operation,total FROM "+deploymentTable+" WHERE seq=0").Scan(&j.id, &j.position)
	})
	if err != nil {
		return nil, err
	}
	return j, nil
}
