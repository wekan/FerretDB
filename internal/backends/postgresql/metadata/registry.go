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
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"golang.org/x/exp/maps"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/postgresql/metadata/pool"
	"github.com/FerretDB/FerretDB/internal/clientconn/conninfo"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"github.com/FerretDB/FerretDB/internal/util/must"
	"github.com/FerretDB/FerretDB/internal/util/state"
)

const (
	// PostgreSQL table name where FerretDB metadata is stored.
	metadataTableName = backends.ReservedPrefix + "database_metadata"

	// PostgreSQL max table name length.
	maxTableNameLength = 63

	// PostgreSQL max index name length.
	maxIndexNameLength = 63
)

// Parts of Prometheus metric names.
const (
	namespace = "ferretdb"
	subsystem = "postgresql_metadata"
)

// specialCharacters are unsupported characters of PostgreSQL table name that are replaced with `_`.
var specialCharacters = regexp.MustCompile("[^a-z][^a-z0-9_]*")

// Registry provides access to PostgreSQL databases and collections information.
//
// Exported methods and [getPool] are safe for concurrent use. Other unexported methods are not.
//
// All methods should call [getPool] to check authentication.
// There is no authorization yet – if username/password combination is correct,
// all databases and collections are visible as far as Registry is concerned.
//
// Registry metadata is loaded upon first call by client, using [conninfo] in the context of the client.
//
//nolint:vet // for readability
type Registry struct {
	p         *pool.Pool
	l         *slog.Logger
	BatchSize int

	// rw protects colls and scanHistory but also acts like a global lock for the whole registry.
	// The latter effectively replaces transactions (see the postgresql backend package description for more info).
	// One global lock should be replaced by more granular locks – one per database or even one per collection.
	// But that requires some redesign.
	// TODO https://github.com/FerretDB/FerretDB/issues/2755
	rw               sync.RWMutex
	scanHistory      map[string]map[string]scanSnapshot
	colls            map[string]map[string]*Collection // database name -> collection name -> collection
	yugabyteDB       bool
	nativePostgreSQL bool
	bytewiseJSONB    bool
}

// NewRegistry creates a registry for PostgreSQL databases with a given base URI.
func NewRegistry(u string, batchSize int, l *slog.Logger, sp *state.Provider) (*Registry, error) {
	p, err := pool.New(u, l, sp)
	if err != nil {
		return nil, err
	}

	r := &Registry{
		p:         p,
		l:         l,
		BatchSize: batchSize,
	}

	return r, nil
}

// Close closes the registry.
func (r *Registry) Close() {
	r.p.Close()
}

// getPool returns a pool of connections to PostgreSQL database
// for the username/password combination in the context using [conninfo]
// (or any pool if authentication is bypassed).
//
// It loads metadata if it hasn't been loaded from the database yet.
//
// It acquires read lock to check metadata, if metadata is empty it acquires write lock
// to load metadata, so it is safe for concurrent use.
//
// All methods should use this method to check authentication and load metadata.
func (r *Registry) getPool(ctx context.Context) (*pgxpool.Pool, error) {
	connInfo := conninfo.Get(ctx)

	var p *pgxpool.Pool

	if connInfo.BypassBackendAuth() {
		if p = r.p.GetAny(); p == nil {
			var err error
			// use credential from the base URI by passing empty values
			if p, err = r.p.Get("", ""); err != nil {
				return nil, lazyerrors.Error(err)
			}
		}
	} else {
		username, password, _, _ := connInfo.Auth()

		var err error
		if p, err = r.p.Get(username, password); err != nil {
			return nil, lazyerrors.Error(err)
		}
	}

	r.rw.RLock()
	if r.colls != nil {
		r.rw.RUnlock()
		return p, nil
	}
	r.rw.RUnlock()

	r.rw.Lock()
	defer r.rw.Unlock()

	if r.colls != nil {
		return p, nil
	}

	dbNames, err := r.initDBs(ctx, p)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	var version string
	if err = p.QueryRow(ctx, "SELECT version()").Scan(&version); err != nil {
		return nil, lazyerrors.Error(err)
	}
	r.yugabyteDB = strings.Contains(version, "-YB-")
	r.nativePostgreSQL = strings.HasPrefix(version, "PostgreSQL ") && !r.yugabyteDB
	if r.nativePostgreSQL {
		// PostgreSQL versions before 15 only have the libc provider.
		const q = `SELECT datcollate IN ('C', 'POSIX') AND coalesce(to_jsonb(d)->>'datlocprovider', 'c') = 'c'
			FROM pg_catalog.pg_database AS d WHERE datname = current_database()`
		if err = p.QueryRow(ctx, q).Scan(&r.bytewiseJSONB); err != nil {
			return nil, lazyerrors.Error(err)
		}
	}

	r.colls = make(map[string]map[string]*Collection, len(dbNames))
	for _, dbName := range dbNames {
		if err = r.initCollections(ctx, dbName, p); err != nil {
			r.colls = nil
			return nil, lazyerrors.Error(err)
		}
	}

	return p, nil
}

// YugabyteDB reports whether the connected PostgreSQL-compatible server is YugabyteDB.
func (r *Registry) YugabyteDB() bool {
	r.rw.RLock()
	defer r.rw.RUnlock()
	return r.yugabyteDB
}

// NativePostgreSQL reports whether the connected server identifies as PostgreSQL.
func (r *Registry) NativePostgreSQL() bool {
	r.rw.RLock()
	defer r.rw.RUnlock()
	return r.nativePostgreSQL
}

// BytewiseJSONB reports whether JSONB string comparisons use byte ordering.
func (r *Registry) BytewiseJSONB() bool {
	r.rw.RLock()
	defer r.rw.RUnlock()
	return r.bytewiseJSONB
}

// YugabyteIndexExpression retains the JSON representation, including string
// quotes, so a JSON string and a number with the same spelling are distinct.
func YugabyteIndexExpression(expr string) string {
	return fmt.Sprintf(`((%s)::text COLLATE "C")`, expr)
}

func (r *Registry) indexExpression(expr string) string {
	if r.yugabyteDB {
		return YugabyteIndexExpression(expr)
	}
	return "(" + expr + ")"
}

// initDBs returns a list of database names using schema information.
// It fetches existing schema (excluding ones reserved for PostgreSQL),
// then finds and returns schema that contains FerretDB metadata table.
func (r *Registry) initDBs(ctx context.Context, p *pgxpool.Pool) ([]string, error) {
	// schema names with pg_ prefix are reserved for postgresql hence excluded,
	// a collection cannot be created in a database with pg_ prefix
	q := strings.TrimSpace(`
		SELECT schema_name
		FROM information_schema.schemata
		WHERE schema_name NOT LIKE 'pg_%'
	`)

	rows, err := p.Query(ctx, q)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}
	defer rows.Close()

	if err = rows.Err(); err != nil {
		return nil, lazyerrors.Error(err)
	}

	var dbNames []string

	for rows.Next() {
		var dbName string
		if err = rows.Scan(&dbName); err != nil {
			return nil, lazyerrors.Error(err)
		}

		// schema created by PostgreSQL (such as `public`) can be used as
		// a FerretDB database, but if it does not contain FerretDB metadata table,
		// it is not used by FerretDB
		q := strings.TrimSpace(`
			SELECT EXISTS (
				SELECT 1
				FROM information_schema.columns
				WHERE table_schema = $1 AND table_name = $2
			)
		`)

		var exists bool
		if err = p.QueryRow(ctx, q, dbName, metadataTableName).Scan(&exists); err != nil {
			return nil, lazyerrors.Error(err)
		}

		if exists {
			dbNames = append(dbNames, dbName)
		}
	}

	return dbNames, nil
}

// MatchCollectionUUIDPredicate binds a physical read to the requested collection registration.
func MatchCollectionUUIDPredicate(dbName string, placeholder *Placeholder) string {
	return fmt.Sprintf("EXISTS (SELECT 1 FROM %[1]s WHERE %[2]s->>'_id' = %[3]s AND %[2]s->>'table' = %[4]s AND %[2]s->>'uuid' = %[5]s)",
		pgx.Identifier{dbName, metadataTableName}.Sanitize(), DefaultColumn, placeholder.Next(), placeholder.Next(), placeholder.Next())
}

// initCollections loads collections metadata from the database during initialization.
func (r *Registry) initCollections(ctx context.Context, dbName string, p *pgxpool.Pool) error {
	q := fmt.Sprintf(
		`SELECT %s FROM %s`,
		DefaultColumn,
		pgx.Identifier{dbName, metadataTableName}.Sanitize(),
	)

	rows, err := p.Query(ctx, q)
	if err != nil {
		return lazyerrors.Error(err)
	}
	defer rows.Close()

	colls := map[string]*Collection{}

	for rows.Next() {
		var c Collection
		if err = rows.Scan(&c); err != nil {
			return lazyerrors.Error(err)
		}

		colls[c.Name] = &c
	}

	if err = rows.Err(); err != nil {
		return lazyerrors.Error(err)
	}

	rows.Close()

	// An index created by a version without multikey indexes gets its GIN index
	// once, here; for one that has it, CREATE INDEX IF NOT EXISTS does nothing.
	for _, c := range colls {
		if r.nativePostgreSQL && slices.ContainsFunc(c.Indexes, needsKeyUpgrade) {
			// Re-read under the DDL lock in case another instance upgraded first.
			if err = r.runIndexDDL(ctx, p, dbName, c, func(exec indexExecutor) error {
				return r.upgradeIndexKeys(ctx, exec.(pgx.Tx), dbName, c)
			}); err != nil {
				return fmt.Errorf("upgrading index keys on %s.%s: %w", dbName, c.Name, err)
			}
		}
		if err = ensureMultikey(ctx, p, dbName, c.TableName, c.Indexes); err != nil {
			return lazyerrors.Error(err)
		}
	}

	// Refresh index and journal functions before the first write after upgrade.
	hasHashedIndexes := false
	if r.nativePostgreSQL {
		for _, c := range colls {
			hasHashedIndexes = slices.ContainsFunc(c.Indexes, func(index IndexInfo) bool {
				return slices.ContainsFunc(index.Key, func(key IndexKeyPair) bool { return key.Hashed })
			})
			if hasHashedIndexes {
				break
			}
		}
	}
	// An empty schema can still have a database watch that needs a trigger upgrade.
	if len(colls) != 0 || r.nativePostgreSQL {
		if err := pool.InTransaction(ctx, p, func(tx pgx.Tx) error {
			if err := lockDatabaseJournalDDL(ctx, tx, dbName); err != nil {
				return err
			}
			if hasHashedIndexes {
				if err := refreshHashedKeyFunctions(ctx, tx, dbName); err != nil {
					return err
				}
			}
			for _, c := range colls {
				if r.nativePostgreSQL {
					if slices.ContainsFunc(c.Indexes, func(idx IndexInfo) bool { return idx.PrepareUnique }) {
						if err := ensureRecordIdentity(ctx, tx, pgx.Identifier{dbName, c.TableName}.Sanitize()); err != nil {
							return err
						}
					}
					if err := ensureGeoHistory(ctx, tx, dbName, c.TableName, c.Indexes); err != nil {
						return err
					}
				}
				journal := &changeJournal{dbName: dbName, table: changeJournalName(dbName, c.changeJournalID())}
				if err := journal.refreshJournalTriggerFunction(ctx, tx); err != nil {
					return err
				}
			}
			id, err := databaseJournalID(ctx, tx, dbName)
			if err != nil || id == "" {
				return err
			}
			journal := &changeJournal{dbName: dbName, table: changeJournalName(dbName, id), databaseWide: true}
			return journal.refreshJournalTriggerFunction(ctx, tx)
		}); err != nil {
			return lazyerrors.Error(err)
		}
	}

	r.colls[dbName] = colls

	return nil
}

// DatabaseList returns a sorted list of existing databases.
//
// If the user is not authenticated, it returns error.
func (r *Registry) DatabaseList(ctx context.Context) ([]string, error) {
	p, err := r.getPool(ctx)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	r.rw.RLock()
	defer r.rw.RUnlock()

	res := maps.Keys(r.colls)
	if !r.yugabyteDB && len(res) != 0 {
		rows, err := p.Query(ctx, `SELECT n.nspname::text FROM pg_catalog.pg_class c
			JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
			WHERE c.relname = $1 AND n.nspname::text = ANY($2)`, droppedDatabase, res)
		if err != nil {
			return nil, lazyerrors.Error(err)
		}
		dropped, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return nil, lazyerrors.Error(err)
		}
		invisible := make(map[string]bool, len(dropped))
		for _, name := range dropped {
			invisible[name] = true
		}
		res = slices.DeleteFunc(res, func(name string) bool { return invisible[name] })
	}
	sort.Strings(res)

	return res, nil
}

// DatabaseGetExisting returns a connection to existing database or nil if it doesn't exist.
//
// If the user is not authenticated, it returns error.
func (r *Registry) DatabaseGetExisting(ctx context.Context, dbName string) (*pgxpool.Pool, error) {
	p, err := r.getPool(ctx)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	r.rw.RLock()
	defer r.rw.RUnlock()

	if pending := r.pendingCatalog(ctx, dbName); pending != nil && len(pending.created) > 0 {
		return p, nil
	}
	db := r.colls[dbName]
	if db == nil {
		return nil, nil
	}

	return p, nil
}

// DatabaseGetOrCreate returns a connection to existing database or newly created database.
//
// The dbName must be a validated database name.
//
// If the user is not authenticated, it returns error.
func (r *Registry) DatabaseGetOrCreate(ctx context.Context, dbName string) (*pgxpool.Pool, error) {
	p, err := r.getPool(ctx)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	r.rw.Lock()
	defer r.rw.Unlock()

	return r.databaseGetOrCreate(ctx, p, dbName)
}

// databaseGetOrCreate returns a connection to existing database or newly created database.
//
// The dbName must be a validated database name.
//
// It does not hold the lock.
func (r *Registry) databaseGetOrCreate(ctx context.Context, p *pgxpool.Pool, dbName string) (*pgxpool.Pool, error) {
	db := r.colls[dbName]
	if db != nil {
		return p, nil
	}

	if err := r.createSchema(ctx, p, dbName); err != nil {
		return nil, err
	}
	r.colls[dbName] = map[string]*Collection{}

	return p, nil
}

// createSchema uses the same executor for the schema, catalog and indexes.
func (r *Registry) createSchema(ctx context.Context, p indexExecutor, dbName string) error {
	q := fmt.Sprintf(
		`CREATE SCHEMA IF NOT EXISTS %s`,
		pgx.Identifier{dbName}.Sanitize(),
	)

	var err error
	if _, err = p.Exec(ctx, q); err != nil {
		return lazyerrors.Error(err)
	}

	table := pgx.Identifier{dbName, metadataTableName}.Sanitize()
	q = fmt.Sprintf(`CREATE TABLE %s (%s jsonb)`, table, DefaultColumn)
	if _, err = p.Exec(ctx, q); err != nil {
		return lazyerrors.Error(err)
	}

	for _, index := range []struct{ suffix, expression string }{
		{"_id_idx", IDColumn}, {"_table_idx", DefaultColumn + "->'table'"},
	} {
		q = fmt.Sprintf(`CREATE UNIQUE INDEX %s ON %s ((%s))`,
			pgx.Identifier{metadataTableName + index.suffix}.Sanitize(),
			table, r.indexExpression(index.expression))
		if _, err = p.Exec(ctx, q); err != nil {
			// Only the table created above belongs to this attempt. Preserve
			// the schema in case it existed before this call.
			_, _ = p.Exec(ctx, "DROP TABLE "+table)
			return lazyerrors.Error(err)
		}
	}

	return nil
}

// DatabaseDrop drops the database.
//
// Returned boolean value indicates whether the database was dropped.
// If database does not exist, (false, nil) is returned.
//
// If the user is not authenticated, it returns error.
func (r *Registry) DatabaseDrop(ctx context.Context, dbName string) (bool, error) {
	p, err := r.getPool(ctx)
	if err != nil {
		return false, lazyerrors.Error(err)
	}

	r.rw.Lock()
	defer r.rw.Unlock()

	return r.databaseDrop(ctx, p, dbName)
}

// DatabaseDrop drops the database.
//
// Returned boolean value indicates whether the database was dropped.
// If database does not exist, (false, nil) is returned.
//
// It does not hold the lock.
func (r *Registry) databaseDrop(ctx context.Context, p *pgxpool.Pool, dbName string) (bool, error) {
	db := r.colls[dbName]
	if db == nil {
		return false, nil
	}

	drop := "DROP SCHEMA " + pgx.Identifier{dbName}.Sanitize() + " CASCADE"
	if r.yugabyteDB {
		if _, err := p.Exec(ctx, drop); err != nil {
			return false, lazyerrors.Error(err)
		}
	} else {
		var retained, dropped bool
		err := pool.InTransaction(ctx, p, func(tx pgx.Tx) error {
			if err := lockDatabaseJournalDDL(ctx, tx, dbName); err != nil {
				return err
			}
			state := pgx.Identifier{dbName, databaseJournalState}.Sanitize()
			archive := pgx.Identifier{dbName, retiredCollectionJournals}.Sanitize()
			marker := pgx.Identifier{dbName, droppedDatabase}.Sanitize()
			q := "SELECT to_regclass($1) IS NOT NULL OR to_regclass($2) IS NOT NULL, to_regclass($3) IS NOT NULL"
			if err := tx.QueryRow(ctx, q, state, archive, marker).Scan(&retained, &dropped); err != nil {
				return err
			}
			if dropped {
				return nil
			}
			if retained {
				var hasCollections bool
				metadata := pgx.Identifier{dbName, metadataTableName}.Sanitize()
				if err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM "+metadata+")").Scan(&hasCollections); err != nil {
					return err
				}
				if !hasCollections {
					dropped = true
					return nil
				}
				return dropDatabaseWithHistory(ctx, tx, dbName)
			}
			_, err := tx.Exec(ctx, drop)
			return err
		})
		if err != nil || dropped {
			return false, err
		}
		if retained {
			delete(r.scanHistory, dbName)
			clear(db)
			return true, nil
		}
	}

	delete(r.scanHistory, dbName)
	delete(r.colls, dbName)

	return true, nil
}

// CollectionList returns a sorted copy of collections in the database.
//
// If database does not exist, no error is returned.
//
// If the user is not authenticated, it returns error.
func (r *Registry) CollectionList(ctx context.Context, dbName string) ([]*Collection, error) {
	p, err := r.getPool(ctx)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	r.rw.RLock()
	pending := r.pendingCatalog(ctx, dbName)

	db := r.colls[dbName]
	if pending != nil && len(pending.created) > 0 {
		merged := make(map[string]*Collection, len(db)+len(pending.created))
		maps.Copy(merged, db)
		maps.Copy(merged, pending.created)
		db = merged
	}
	if db == nil {
		r.rw.RUnlock()
		return nil, nil
	}
	res := make([]*Collection, 0, len(db))
	for _, c := range db {
		res = append(res, c.deepCopy())
	}

	previousProfile := db[backends.ProfileCollectionName]
	// Even an empty catalog can acquire a replacement after a drop.
	refresh := r.nativePostgreSQL && pending == nil
	r.rw.RUnlock()

	// Refresh validation options for all listed collections in one query.
	// Match by UUID so a replacement never contributes its rules to a stale
	// collection identity. Transaction-local DDL stays in its own snapshot.
	if refresh {
		q := fmt.Sprintf(`SELECT %[1]s->>'uuid', COALESCE(%[1]s->>'validator',''),
 COALESCE(%[1]s->>'validationLevel',''), COALESCE(%[1]s->>'validationAction',''),
 CASE WHEN %[1]s->>'_id' = $1 THEN %[1]s END
 FROM %[2]s WHERE %[1]s->>'uuid' IS NOT NULL`, DefaultColumn, pgx.Identifier{dbName, metadataTableName}.Sanitize())
		rows, err := p.Query(ctx, q, backends.ProfileCollectionName)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var profile *Collection
		current := make(map[string]backends.ValidationOptions, len(res))
		for rows.Next() {
			var id string
			var options backends.ValidationOptions
			var candidate []byte
			if err := rows.Scan(&id, &options.Validator, &options.Level, &options.Action, &candidate); err != nil {
				return nil, err
			}
			if candidate != nil {
				profile = new(Collection)
				if err := profile.Scan(candidate); err != nil {
					return nil, err
				}
			}
			current[id] = options
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		// A different server may have replaced the capped collection. Use the
		// same catalog snapshot for the profiler limits and its write guard.
		// Avoid overwriting a concurrent local registration.
		if (profile == nil) != (previousProfile == nil) || profile != nil && profile.UUID != previousProfile.UUID {
			res = slices.DeleteFunc(res, func(c *Collection) bool { return c.Name == backends.ProfileCollectionName })
			if profile != nil {
				res = append(res, profile)
			}
			r.rw.Lock()
			if live := r.colls[dbName]; live != nil && live[backends.ProfileCollectionName] == previousProfile {
				if profile == nil {
					delete(live, backends.ProfileCollectionName)
				} else {
					live[backends.ProfileCollectionName] = profile.deepCopy()
				}
			}
			r.rw.Unlock()
		}
		for _, c := range res {
			if options, ok := current[c.UUID]; ok {
				c.Validation = options
			}
		}
	}
	sort.Slice(res, func(i, j int) bool { return res[i].Name < res[j].Name })

	return res, nil
}

// CollectionCreateParams contains parameters for CollectionCreate.
type CollectionCreateParams struct {
	Validation         backends.ValidationOptions
	ChangeStreamImages *bool
	DBName             string
	Name               string
	CappedSize         int64
	CappedDocuments    int64
	_                  struct{} // prevent unkeyed literals
}

// Capped returns true if capped collection creation is requested.
func (ccp *CollectionCreateParams) Capped() bool {
	return ccp.CappedSize > 0 // TODO https://github.com/FerretDB/FerretDB/issues/3631
}

// CollectionCreate creates a collection in the database.
// Database will be created automatically if needed.
//
// Returned boolean value indicates whether the collection was created.
// If collection already exists, (false, nil) is returned.
//
// If the user is not authenticated, it returns error.
func (r *Registry) CollectionCreate(ctx context.Context, params *CollectionCreateParams) (bool, error) {
	p, err := r.getPool(ctx)
	if err != nil {
		return false, lazyerrors.Error(err)
	}

	if pending, _ := ctx.Value(catalogKey{}).(*TransactionCatalog); pending != nil {
		if pending.registry != r || pending.pool != p || pending.db != params.DBName || params.Capped() {
			return false, backends.ErrTransactionsUnsupported
		}
		pending.mu.Lock()
		defer pending.mu.Unlock()
	}
	r.rw.Lock()
	defer r.rw.Unlock()

	return r.collectionCreate(ctx, p, params)
}

// collectionCreate creates a collection in the database.
// Database will be created automatically if needed.
//
// Returned boolean value indicates whether the collection was created.
// If collection already exists, (false, nil) is returned.
//
// It does not hold the lock.
func (r *Registry) collectionCreate(ctx context.Context, p *pgxpool.Pool, params *CollectionCreateParams) (bool, error) {
	dbName, collectionName := params.DBName, params.Name

	pending := r.pendingCatalog(ctx, dbName)
	var err error
	colls := r.colls[dbName]
	if pending != nil {
		if colls == nil {
			if len(pending.created) == 0 {
				if err := r.createSchema(ctx, pending.tx, dbName); err != nil {
					return false, err
				}
			}
			colls = make(map[string]*Collection)
		}
		if colls[collectionName] != nil || pending.created[collectionName] != nil {
			return false, nil
		}
		colls = maps.Clone(colls)
		maps.Copy(colls, pending.created)
	} else {
		if _, err = r.databaseGetOrCreate(ctx, p, dbName); err != nil {
			return false, lazyerrors.Error(err)
		}
		colls = r.colls[dbName]
	}
	if colls != nil && colls[collectionName] != nil {
		return false, nil
	}

	h := fnv.New32a()
	must.NotFail(h.Write([]byte(collectionName)))
	s := h.Sum32()

	var tableName string
	list := maps.Values(colls)

	for {
		tableName = specialCharacters.ReplaceAllString(strings.ToLower(collectionName), "_")

		suffixHash := fmt.Sprintf("_%08x", s)
		if l := maxTableNameLength - len(suffixHash); len(tableName) > l {
			tableName = tableName[:l]
		}

		tableName = fmt.Sprintf("%s%s", tableName, suffixHash)

		if !slices.ContainsFunc(list, func(c *Collection) bool { return c.TableName == tableName }) {
			break
		}

		// table already exists, generate a new table name by incrementing the hash
		s++
	}

	c := &Collection{
		Name:               collectionName,
		UUID:               uuid.NewString(),
		TableName:          tableName,
		CappedSize:         params.CappedSize,
		CappedDocuments:    params.CappedDocuments,
		Validation:         params.Validation,
		ChangeStreamImages: params.ChangeStreamImages,
	}

	q := fmt.Sprintf(`CREATE TABLE %s (`, pgx.Identifier{dbName, tableName}.Sanitize())

	if params.Capped() {
		q += fmt.Sprintf(`%s bigint PRIMARY KEY, `, RecordIDColumn)
	}

	q += DefaultColumn + " jsonb"
	if r.nativePostgreSQL && !params.Capped() {
		q += ", " + recordIdentity
	}
	q += ")"

	register := fmt.Sprintf(
		`INSERT INTO %s (%s) VALUES ($1)`,
		pgx.Identifier{dbName, metadataTableName}.Sanitize(),
		DefaultColumn,
	)
	primaryIndex := IndexInfo{
		Name: backends.DefaultIndexName, Key: []IndexKeyPair{{Field: "_id"}}, Unique: true,
	}
	if r.yugabyteDB {
		if _, err = p.Exec(ctx, q); err != nil {
			return false, lazyerrors.Error(err)
		}
		if _, err = p.Exec(ctx, register, c); err != nil {
			_, _ = p.Exec(ctx, "DROP TABLE "+pgx.Identifier{dbName, tableName}.Sanitize())
			return false, lazyerrors.Error(err)
		}
	} else {
		create := func(tx pgx.Tx) error {
			if err := lockDatabaseJournalDDL(ctx, tx, dbName); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, q); err != nil {
				return err
			}
			id, err := takeCollectionJournal(ctx, tx, dbName, collectionName)
			if err != nil {
				return err
			}
			if id != "" {
				c.UUID = id
				journal := &changeJournal{dbName: dbName, table: changeJournalName(dbName, id)}
				if err := journal.installTriggers(ctx, tx, pgx.Identifier{dbName, tableName}.Sanitize()); err != nil {
					return err
				}
			}
			allPgIndexes := make(map[string]string)
			for _, collection := range colls {
				for _, index := range collection.Indexes {
					allPgIndexes[index.PgIndex] = collection.Name
				}
			}
			primaryIndex.PgIndex = pgIndexName(tableName, primaryIndex.Name, allPgIndexes)
			if _, err := tx.Exec(ctx, r.indexCreateSQL(dbName, tableName, primaryIndex)); err != nil {
				return err
			}
			c.Indexes = Indexes{primaryIndex}
			if _, err := tx.Exec(ctx, register, c); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, "DROP TABLE IF EXISTS "+pgx.Identifier{dbName, droppedDatabase}.Sanitize()); err != nil {
				return err
			}
			if err := installDatabaseJournalTriggers(ctx, tx, dbName, tableName); err != nil {
				return err
			}
			change := &lifecycleEvent{CollectionChange: backends.CollectionChange{
				Operation: "create", Name: collectionName, UUID: c.UUID,
				CappedSize: params.CappedSize, CappedDocuments: params.CappedDocuments,
				Validation:    params.Validation,
				ImagesEnabled: params.ChangeStreamImages != nil && *params.ChangeStreamImages,
			}}
			if id != "" {
				if err := appendLifecycleEvent(ctx, tx, id, dbName, change, false); err != nil {
					return err
				}
			}
			return recordCollectionChange(ctx, tx, dbName, change)
		}
		if pending != nil {
			if err = create(pending.tx); err != nil {
				return false, lazyerrors.Error(err)
			}
			pending.created[collectionName] = c
			return true, nil
		}
		err = pool.InTransaction(ctx, p, create)
		if err != nil {
			return false, lazyerrors.Error(err)
		}
	}

	if r.colls[dbName] == nil {
		r.colls[dbName] = map[string]*Collection{}
	}
	r.colls[dbName][collectionName] = c

	if r.yugabyteDB {
		if err := r.indexesCreate(ctx, p, dbName, collectionName, []IndexInfo{primaryIndex}); err != nil {
			_, _ = r.collectionDrop(ctx, p, dbName, collectionName)
			return false, lazyerrors.Error(err)
		}
	}

	// The capped oplog (local.oplog.rs) is tailed with a {ts: {$gt: <last>}} cursor — a
	// BSON Timestamp range that query.go pushes down as (_jsonb->>'ts')::numeric <op>.
	// Add a matching btree expression index on exactly that value, so an idle OpLog tail
	// resumes with an index range scan instead of re-scanning the whole capped collection
	// on every awaitData poll. The index expression MUST match query.go's range expression
	// for PostgreSQL to use it (verified against the searched PostgreSQL docs for a jsonb
	// ->> ::numeric expression index). Internal optimization (not a client-visible index)
	// and BEST-EFFORT: on failure the tail still works via a sequential scan, so a failed
	// CREATE INDEX never blocks collection creation — it is logged with the exact SQL and
	// error so a live-engine problem is visible. Verify usage with EXPLAIN on the engine.
	if dbName == "local" && collectionName == "oplog.rs" {
		idxQ := fmt.Sprintf(
			`CREATE INDEX IF NOT EXISTS %s ON %s (((%s->>'ts')::numeric))`,
			pgx.Identifier{tableName + "_ts_idx"}.Sanitize(),
			pgx.Identifier{dbName, tableName}.Sanitize(),
			DefaultColumn,
		)
		if _, err = p.Exec(ctx, idxQ); err != nil {
			r.l.WarnContext(
				ctx,
				"Failed to create the oplog ts index on the postgresql backend; "+
					"the OpLog tail will fall back to a sequential scan",
				slog.String("sql", idxQ),
				slog.Any("error", err),
			)
		}
	}

	return true, nil
}

// CollectionGet returns a copy of collection metadata.
// It can be safely modified by a caller.
//
// If database or collection does not exist, nil is returned.
//
// If the user is not authenticated, it returns error.
func (r *Registry) CollectionGet(ctx context.Context, dbName, collectionName string) (*Collection, error) {
	if _, err := r.getPool(ctx); err != nil {
		return nil, lazyerrors.Error(err)
	}

	r.rw.RLock()
	defer r.rw.RUnlock()

	return r.visibleCollection(ctx, dbName, collectionName), nil
}

// collectionGet returns a copy of collection metadata.
// It can be safely modified by a caller.
//
// If database or collection does not exist, nil is returned.
//
// It does not hold the lock.
func (r *Registry) collectionGet(dbName, collectionName string) *Collection {
	colls := r.colls[dbName]
	if colls == nil {
		return nil
	}

	return colls[collectionName].deepCopy()
}

// LockSearchIndexOwner keeps the collection metadata row alive for the
// duration of a search index catalog write.
func LockSearchIndexOwner(ctx context.Context, tx pgx.Tx, dbName, owner string) (bool, error) {
	q := fmt.Sprintf("SELECT 1 FROM %s WHERE %s->>'uuid' = $1 FOR KEY SHARE",
		pgx.Identifier{dbName, metadataTableName}.Sanitize(), DefaultColumn)
	var found int
	err := tx.QueryRow(ctx, q, owner).Scan(&found)
	if err == pgx.ErrNoRows {
		return false, nil
	}
	return err == nil, err
}

func deleteSearchIndexRecords(ctx context.Context, tx pgx.Tx, dbName, owner string) error {
	q := fmt.Sprintf("SELECT %s->>'table' FROM %s WHERE %s->>'_id' = $1",
		DefaultColumn, pgx.Identifier{dbName, metadataTableName}.Sanitize(), DefaultColumn)
	var table string
	err := tx.QueryRow(ctx, q, backends.SearchIndexCatalogName).Scan(&table)
	if err == pgx.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	q = fmt.Sprintf("DELETE FROM %s WHERE %s->>'owner' = $1",
		pgx.Identifier{dbName, table}.Sanitize(), DefaultColumn)
	_, err = tx.Exec(ctx, q, owner)
	return err
}

// CollectionDrop drops a collection in the database.
//
// Returned boolean value indicates whether the collection was dropped.
// If database or collection did not exist, (false, nil) is returned.
//
// If the user is not authenticated, it returns error.
func (r *Registry) CollectionDrop(ctx context.Context, dbName, collectionName string) (bool, error) {
	p, err := r.getPool(ctx)
	if err != nil {
		return false, lazyerrors.Error(err)
	}

	r.rw.Lock()
	defer r.rw.Unlock()

	return r.collectionDrop(ctx, p, dbName, collectionName)
}

// collectionDrop drops a collection in the database.
//
// Returned boolean value indicates whether the collection was dropped.
// If database or collection did not exist, (false, nil) is returned.
//
// It does not hold the lock.
func (r *Registry) collectionDrop(ctx context.Context, p *pgxpool.Pool, dbName, collectionName string) (bool, error) {
	db := r.colls[dbName]
	if db == nil {
		return false, nil
	}

	c := r.collectionGet(dbName, collectionName)
	if c == nil {
		return false, nil
	}

	err := pool.InTransaction(ctx, p, func(tx pgx.Tx) error {
		if !r.yugabyteDB {
			if err := lockDatabaseJournalDDL(ctx, tx, dbName); err != nil {
				return err
			}
			if err := readCollectionMetadata(ctx, tx, dbName, c); err != nil {
				return err
			}
		}
		return r.dropCollectionInTransaction(ctx, tx, dbName, c, nil)
	})
	if err != nil {
		return false, lazyerrors.Error(err)
	}

	delete(r.scanHistory[dbName], collectionName)
	delete(r.colls[dbName], collectionName)

	return true, nil
}

func (r *Registry) dropCollectionInTransaction(ctx context.Context, tx pgx.Tx, dbName string, c *Collection, replacement *lifecycleEvent) error {
	arg, err := sjson.MarshalJSONBValue(c.Name)
	if err != nil {
		return err
	}
	source := pgx.Identifier{dbName, c.TableName}.Sanitize()
	if _, err := tx.Exec(ctx, "DROP TABLE "+source+" CASCADE"); err != nil {
		return err
	}
	q := fmt.Sprintf("DELETE FROM %s WHERE %s IN ($1)",
		pgx.Identifier{dbName, metadataTableName}.Sanitize(), IDColumn)
	if _, err := tx.Exec(ctx, q, arg); err != nil {
		return err
	}
	if err := deleteSearchIndexRecords(ctx, tx, dbName, c.UUID); err != nil {
		return err
	}
	if r.yugabyteDB {
		return nil
	}
	if r.nativePostgreSQL {
		if err := dropGeoHistory(ctx, tx, dbName, c.Indexes); err != nil {
			return err
		}
	}
	if err := dropUniqueSparseKeys(ctx, tx, dbName, c.Indexes); err != nil {
		return err
	}
	change := &lifecycleEvent{CollectionChange: backends.CollectionChange{Operation: "drop", Name: c.Name, UUID: c.UUID}}
	if replacement != nil {
		change = replacement
	}
	retired, err := retireCollectionJournal(ctx, tx, dbName, c, change)
	if err != nil {
		return err
	}
	if retired {
		if _, err := tx.Exec(ctx, "DROP FUNCTION "+changeJournalName(dbName, c.changeJournalID())+"()"); err != nil {
			return err
		}
	}
	if replacement != nil {
		return nil
	}
	return recordCollectionChange(ctx, tx, dbName, change)
}

// CollectionRename renames a collection in the database.
//
// The collection name is updated, but original table name is kept.
//
// Returned boolean value indicates whether the collection was renamed.
// If database or collection did not exist, (false, nil) is returned.
//
// If the user is not authenticated, it returns error.
func (r *Registry) CollectionRename(ctx context.Context, dbName string, params *backends.RenameCollectionParams) (bool, error) {
	oldCollectionName, newCollectionName, dropTarget := params.OldName, params.NewName, params.DropTarget
	p, err := r.getPool(ctx)
	if err != nil {
		return false, lazyerrors.Error(err)
	}

	r.rw.Lock()
	defer r.rw.Unlock()

	db := r.colls[dbName]
	if db == nil {
		return false, nil
	}

	c := r.collectionGet(dbName, oldCollectionName)
	if c == nil {
		return false, nil
	}

	if dropTarget && r.yugabyteDB {
		return false, backends.ErrRenameDropTargetUnsupported
	}
	target := r.collectionGet(dbName, newCollectionName)
	if target != nil && !dropTarget {
		return false, backends.NewError(backends.ErrorCodeCollectionAlreadyExists, nil)
	}

	arg, err := sjson.MarshalJSONBValue(oldCollectionName)
	if err != nil {
		return false, lazyerrors.Error(err)
	}

	q := fmt.Sprintf(
		`UPDATE %s SET %s = $1 WHERE %s = $2`,
		pgx.Identifier{dbName, metadataTableName}.Sanitize(),
		DefaultColumn,
		IDColumn,
	)

	update := func(exec indexExecutor) error {
		c.Name = newCollectionName
		b, err := sjson.MarshalJSONB(c.marshal())
		if err != nil {
			return err
		}
		_, err = exec.Exec(ctx, q, string(b), arg)
		return err
	}
	if r.yugabyteDB {
		err = update(p)
	} else {
		err = pool.InTransaction(ctx, p, func(tx pgx.Tx) error {
			if err := lockDatabaseJournalDDL(ctx, tx, dbName); err != nil {
				return err
			}
			if err := readCollectionMetadata(ctx, tx, dbName, c); err != nil {
				return err
			}
			source := pgx.Identifier{dbName, c.TableName}.Sanitize()
			if _, err := tx.Exec(ctx, "LOCK TABLE "+source+" IN SHARE ROW EXCLUSIVE MODE"); err != nil {
				return err
			}
			expected := params.ExpectedTarget
			if expected != nil && target == nil {
				return backends.ErrRenameTargetChanged
			}
			change := &lifecycleEvent{CollectionChange: backends.CollectionChange{Operation: "rename", Name: oldCollectionName, UUID: c.UUID, Target: newCollectionName}}
			if target != nil {
				if err := readCollectionMetadata(ctx, tx, dbName, target); err != nil {
					if expected != nil && errors.Is(err, pgx.ErrNoRows) {
						return backends.ErrRenameTargetChanged
					}
					return err
				}
				if expected != nil {
					info := backends.CollectionInfo{
						UUID: target.UUID, CappedSize: target.CappedSize,
						CappedDocuments: target.CappedDocuments, Validation: target.Validation,
						ChangeStreamImages: target.ChangeStreamImages,
					}
					if !expected.Matches(info, target.Indexes.BackendIndexes()) {
						return backends.ErrRenameTargetChanged
					}
				}
				change.DropTargetUUID = target.UUID
				if err := r.dropCollectionInTransaction(ctx, tx, dbName, target, change); err != nil {
					return err
				}
			}
			id, err := takeCollectionJournal(ctx, tx, dbName, newCollectionName)
			if err != nil {
				return err
			}
			if id != "" && target == nil {
				pending := &Collection{Name: newCollectionName, JournalID: id}
				if _, err := retireCollectionJournal(ctx, tx, dbName, pending, change); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, "DROP FUNCTION "+changeJournalName(dbName, id)+"()"); err != nil {
					return err
				}
				id, err = takeCollectionJournal(ctx, tx, dbName, newCollectionName)
				if err != nil {
					return err
				}
			}
			retired, err := retireCollectionJournal(ctx, tx, dbName, c, change)
			if err != nil {
				return err
			}
			if retired {
				for _, trigger := range []string{"_ferretdb_changes_lock", "_ferretdb_changes"} {
					if _, err := tx.Exec(ctx, "DROP TRIGGER "+trigger+" ON "+source); err != nil {
						return err
					}
				}
				if _, err := tx.Exec(ctx, "DROP FUNCTION "+changeJournalName(dbName, c.changeJournalID())+"()"); err != nil {
					return err
				}
				c.JournalID = uuid.NewString()
			}
			if id != "" {
				c.JournalID = id
				journal := &changeJournal{dbName: dbName, table: changeJournalName(dbName, id)}
				if err := journal.installTriggers(ctx, tx, source); err != nil {
					return err
				}
			}

			if err := update(tx); err != nil {
				return err
			}
			return recordCollectionChange(ctx, tx, dbName, change)
		})
	}
	if err != nil {
		return false, lazyerrors.Error(err)
	}

	if history := r.scanHistory[dbName]; history != nil {
		delete(history, newCollectionName)
		if previous, ok := history[oldCollectionName]; ok {
			history[newCollectionName] = previous
		}
		delete(history, oldCollectionName)
	}
	r.colls[dbName][newCollectionName] = c
	delete(r.colls[dbName], oldCollectionName)

	return true, nil
}

// IndexesCreate creates indexes in the collection.
//
// Existing indexes with given names are ignored.
//
// If the user is not authenticated, it returns error.
func (r *Registry) IndexesCreate(ctx context.Context, dbName, collectionName string, indexes []IndexInfo) error {
	p, err := r.getPool(ctx)
	if err != nil {
		return lazyerrors.Error(err)
	}

	r.rw.Lock()
	defer r.rw.Unlock()

	return r.indexesCreate(ctx, p, dbName, collectionName, indexes)
}

func pgIndexName(tableName, indexName string, allPgIndexes map[string]string) string {
	tableNamePart := tableName
	tableNamePartMax := maxIndexNameLength/2 - 1 // 1 for the separator between table name and index name

	if len(tableNamePart) > tableNamePartMax {
		tableNamePart = tableNamePart[:tableNamePartMax]
	}

	indexNamePart := specialCharacters.ReplaceAllString(strings.ToLower(indexName), "_")

	h := fnv.New32a()
	must.NotFail(h.Write([]byte(indexName)))
	s := h.Sum32()

	var pgIndexName string

	for {
		suffixHash := fmt.Sprintf("_%08x_idx", s)
		if l := maxIndexNameLength/2 - len(suffixHash); len(indexNamePart) > l {
			indexNamePart = indexNamePart[:l]
		}

		pgIndexName = fmt.Sprintf("%s_%s%s", tableNamePart, indexNamePart, suffixHash)

		// indexes must be unique across the whole database, so we check for duplicates for all collections
		_, duplicate := allPgIndexes[pgIndexName]

		if !duplicate {
			break
		}

		s++
	}

	return pgIndexName
}

// IndexFieldExpr constructs the JSONB expression used by ordinary index keys.
func IndexFieldExpr(field string) string {
	parts := strings.Split(field, ".")
	for i, part := range parts {
		parts[i] = quoteString(part)
	}
	return DefaultColumn + "->" + strings.Join(parts, " -> ")
}

// IndexFieldTypeExpr reads the SJSON type of a dotted field without inspecting its payload.
func IndexFieldTypeExpr(field string) string {
	expr := DefaultColumn
	for _, part := range strings.Split(field, ".") {
		expr += "->'$s'->'p'->" + quoteString(part)
	}
	return expr + "->>'t'"
}

func (r *Registry) indexCreateSQL(dbName, tableName string, index IndexInfo) string {
	q := "CREATE "

	if index.Unique && !index.Sparse && !index.ConvertedUnique {
		q += "UNIQUE "
	}

	q += "INDEX %s ON %s (%s)"

	columns := make([]string, len(index.Key))

	for i, key := range index.Key {
		if key.Hashed {
			columns[i] = HashedIndexExpr(dbName, key.Field, index.Key)
			continue
		}
		// if the field is nested (e.g. foo.bar), it needs to be translated to the correct json path (foo -> bar)
		columns[i] = "(" + r.indexExpression(IndexFieldExpr(key.Field)) + ")"
		if key.Descending {
			columns[i] += " DESC"
		}
	}

	statement := fmt.Sprintf(
		q,
		pgx.Identifier{index.PgIndex}.Sanitize(),
		pgx.Identifier{dbName, tableName}.Sanitize(),
		strings.Join(columns, ", "),
	)
	if index.Sparse {
		statement += " WHERE " + SparsePredicate(dbName, index)
	}
	return statement
}

// indexesCreate creates indexes in the collection.
//
// Existing indexes with given names are ignored.
//
// It does not hold the lock.
func (r *Registry) indexesCreate(ctx context.Context, p *pgxpool.Pool, dbName, collectionName string, indexes []IndexInfo) error {
	_, err := r.collectionCreate(ctx, p, &CollectionCreateParams{DBName: dbName, Name: collectionName})
	if err != nil {
		return lazyerrors.Error(err)
	}

	db := r.colls[dbName]
	if db == nil {
		panic("database does not exist")
	}

	c := r.collectionGet(dbName, collectionName)
	if c == nil {
		panic("collection does not exist")
	}

	allPgIndexes := make(map[string]string, len(db))
	for _, coll := range db {
		for _, index := range coll.Indexes {
			allPgIndexes[index.PgIndex] = coll.Name
		}
	}

	var created []IndexInfo
	err = r.runIndexDDL(ctx, p, dbName, c, func(exec indexExecutor) error {
		if tx, ok := exec.(pgx.Tx); ok && r.nativePostgreSQL {
			if err := validateExistingIndexKeys(ctx, tx, dbName, c, indexes); err != nil {
				return err
			}
		}
		var hashFunctionsReady, sparseFunctionReady bool
		for _, index := range indexes {
			if slices.ContainsFunc(c.Indexes, func(i IndexInfo) bool { return index.Name == i.Name }) {
				continue
			}
			if !hashFunctionsReady && slices.ContainsFunc(index.Key, func(key IndexKeyPair) bool { return key.Hashed }) {
				for _, statement := range hashedKeyFunctions(dbName) {
					if _, err := exec.Exec(ctx, statement); err != nil {
						return err
					}
				}
				hashFunctionsReady = true
			}
			if index.Sparse && !sparseFunctionReady {
				if _, err := exec.Exec(ctx, sparseKeyFunctionSQL(dbName)); err != nil {
					return err
				}
				sparseFunctionReady = true
			}
			// SQL UNIQUE permits repeated missing fields (SQL NULL) and
			// compares arrays as a whole. Use BSON keys for secondary
			// uniqueness, including indexes created without options.
			secondaryUnique := index.Unique && !index.Sparse && index.Name != backends.DefaultIndexName
			if r.nativePostgreSQL && (secondaryUnique || index.PartialFilterExpression != nil || index.Collation != nil) && index.ordinaryBTree() {
				if err := index.validatePartialIndex(); err != nil {
					return err
				}
				// Keep the PostgreSQL expression index available to ordinary reads.
				// Enforce uniqueness in the BSON key table using the index collation.
				if index.Unique {
					if err := index.initializeCollation(); err != nil {
						return err
					}
				}
				index.ConvertedUnique = index.Unique
			}
			index.PgIndex = pgIndexName(c.TableName, index.Name, allPgIndexes)
			if _, err := exec.Exec(ctx, r.indexCreateSQL(dbName, c.TableName, index)); err != nil {
				return MapHashedIndexError(err)
			}
			if index.hasUniqueKeys() {
				if err := createUniqueSparseKeys(ctx, exec.(pgx.Tx), dbName, c.TableName, index); err != nil {
					return err
				}
			}
			created = append(created, index)
			if err := ensureMultikey(ctx, exec, dbName, c.TableName, []IndexInfo{index}); err != nil {
				return err
			}
			c.Indexes = append(c.Indexes, index)
			allPgIndexes[index.PgIndex] = collectionName
		}
		if r.nativePostgreSQL {
			if err := ensureGeoHistory(ctx, exec.(pgx.Tx), dbName, c.TableName, created); err != nil {
				return err
			}
		}
		return finishIndexChange(ctx, exec, dbName, c, "createIndexes", created)
	})
	if err != nil {
		if r.yugabyteDB {
			var names []string
			for _, index := range created {
				names = append(names, index.Name)
			}
			_ = r.indexesDrop(ctx, p, dbName, collectionName, names)
		}
		return lazyerrors.Error(err)
	}

	// PostgreSQL gathers statistics for an expression index (`_jsonb->'field'`) only
	// when the table is ANALYZEd, and autovacuum does that a minute or more after a
	// bulk load. Until then the planner has no estimate for any of these conditions,
	// guesses one row, and picks a plan with no parallelism and no use of the best
	// index: WeKan's due cards query took 400 ms with it and 80 ms after the
	// analyze, on 15,000 cards. So the table is analyzed once its indexes exist.
	// It is only a better plan, so a failure is not the caller's.
	if len(created) > 0 {
		q := fmt.Sprintf(`ANALYZE %s`, pgx.Identifier{dbName, c.TableName}.Sanitize())
		if _, err = p.Exec(ctx, q); err != nil {
			r.l.WarnContext(
				ctx,
				"ANALYZE after creating indexes failed; the planner keeps its default estimates until autovacuum analyzes the table",
				slog.String("sql", q),
				slog.Any("error", err),
			)
		}
	}

	r.colls[dbName][collectionName] = c

	return nil
}

// IndexesDrop removes given connection's indexes.
//
// Non-existing indexes are ignored.
//
// If database or collection does not exist, nil is returned.
//
// If the user is not authenticated, it returns error.
func (r *Registry) IndexesDrop(ctx context.Context, dbName, collectionName string, indexNames []string) error {
	p, err := r.getPool(ctx)
	if err != nil {
		return lazyerrors.Error(err)
	}

	r.rw.Lock()
	defer r.rw.Unlock()

	return r.indexesDrop(ctx, p, dbName, collectionName, indexNames)
}

// indexesDrop removes given connection's indexes.
//
// Non-existing indexes are ignored.
//
// If database or collection does not exist, nil is returned.
//
// It does not hold the lock.
func (r *Registry) indexesDrop(ctx context.Context, p *pgxpool.Pool, dbName, collectionName string, indexNames []string) error {
	c := r.collectionGet(dbName, collectionName)
	if c == nil {
		return nil
	}

	err := r.runIndexDDL(ctx, p, dbName, c, func(exec indexExecutor) error {
		var dropped []IndexInfo
		for _, name := range indexNames {
			i := slices.IndexFunc(c.Indexes, func(i IndexInfo) bool { return i.Name == name })
			if i < 0 {
				continue
			}
			q := "DROP INDEX " + pgx.Identifier{dbName, c.Indexes[i].PgIndex}.Sanitize()
			if _, err := exec.Exec(ctx, q); err != nil {
				return err
			}
			if err := dropUniqueSparseKeys(ctx, exec, dbName, []IndexInfo{c.Indexes[i]}); err != nil {
				return err
			}
			dropped = append(dropped, c.Indexes[i])
			c.Indexes = slices.Delete(c.Indexes, i, i+1)
		}

		if r.nativePostgreSQL {
			if err := dropGeoHistory(ctx, exec, dbName, dropped); err != nil {
				return err
			}
		}
		// An array no remaining index leads with keeps no GIN index.
		if err := dropUnusedMultikey(ctx, exec, dbName, c.TableName, dropped, c.Indexes); err != nil {
			return err
		}
		return finishIndexChange(ctx, exec, dbName, c, "dropIndexes", dropped)
	})
	if err != nil {
		return lazyerrors.Error(err)
	}

	r.colls[dbName][collectionName] = c

	return nil
}

// runIndexDDL uses a PostgreSQL transaction to commit physical indexes, their
// metadata, and the change journal together. YugabyteDB keeps its DDL path.
func (r *Registry) runIndexDDL(ctx context.Context, p *pgxpool.Pool, dbName string, c *Collection, run func(indexExecutor) error) error {
	if r.yugabyteDB {
		return run(p)
	}
	return pool.InTransaction(ctx, p, func(tx pgx.Tx) error {
		if err := lockDatabaseJournalDDL(ctx, tx, dbName); err != nil {
			return err
		}
		if err := readCollectionMetadata(ctx, tx, dbName, c); err != nil {
			return err
		}
		return run(tx)
	})
}

type collectionMetadataReader interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func readCollectionMetadata(ctx context.Context, source collectionMetadataReader, dbName string, c *Collection) error {
	return readCatalogRow(ctx, source, dbName, c, false)
}

func readCatalogRow(ctx context.Context, source collectionMetadataReader, dbName string, c *Collection, lockForWrite bool) error {
	arg, err := sjson.MarshalJSONBValue(c.Name)
	if err != nil {
		return err
	}
	q := fmt.Sprintf("SELECT %s FROM %s WHERE %s = $1 AND %s->>'table' = $2",
		DefaultColumn, pgx.Identifier{dbName, metadataTableName}.Sanitize(), IDColumn, DefaultColumn)
	if lockForWrite {
		// At REPEATABLE READ a plain SELECT can still see the validator
		// from an earlier statement. A locking read raises SQLSTATE 40001
		// if another transaction has since replaced the catalog row.
		q += " FOR SHARE"
	}
	return source.QueryRow(ctx, q, arg, c.TableName).Scan(c)
}

func finishIndexChange(ctx context.Context, exec indexExecutor, dbName string, c *Collection, operation string, indexes []IndexInfo) error {
	if len(indexes) == 0 {
		return nil
	}
	if err := writeCollectionIndexMetadata(ctx, exec, dbName, c); err != nil {
		return err
	}

	tx, ok := exec.(pgx.Tx)
	if !ok {
		return nil
	}
	public := make([]backends.IndexInfo, 0, len(indexes))
	for _, index := range indexes {
		public = append(public, index.BackendInfo())
	}
	return recordWatchedCollectionChanges(ctx, tx, dbName, c.changeJournalID(), backends.CollectionIndexChanges(operation, c.Name, c.UUID, public)...)
}

func writeCollectionIndexMetadata(ctx context.Context, exec indexExecutor, dbName string, c *Collection) error {
	b, err := sjson.MarshalJSONB(c.marshal())
	if err != nil {
		return err
	}
	arg, err := sjson.MarshalJSONBValue(c.Name)
	if err != nil {
		return err
	}
	q := fmt.Sprintf("UPDATE %s SET %s = $1 WHERE %s = $2",
		pgx.Identifier{dbName, metadataTableName}.Sanitize(), DefaultColumn, IDColumn)
	if _, err := exec.Exec(ctx, q, string(b), arg); err != nil {
		return err
	}
	return nil
}

// recordWatchedCollectionChanges saves events for both collection and database watches.
func recordWatchedCollectionChanges(ctx context.Context, tx pgx.Tx, dbName, journalID string, changes ...backends.CollectionChange) error {
	var recording bool
	if journalID != "" {
		if err := tx.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", changeJournalName(dbName, journalID)).Scan(&recording); err != nil {
			return err
		}
	}
	for _, entry := range changes {
		change := &lifecycleEvent{CollectionChange: entry}
		if recording {
			if err := appendLifecycleEvent(ctx, tx, journalID, dbName, change, false); err != nil {
				return err
			}
		}
		if err := recordCollectionChange(ctx, tx, dbName, change); err != nil {
			return err
		}
	}
	return nil
}

// quoteString returns a string that is safe to use in SQL queries.
//
// Deprecated: Warning! Avoid using this function unless there is no other way.
// Ideally, use a placeholder and pass the value as a parameter instead of calling this function.
//
// See https://github.com/jackc/pgx/blob/v5.5.0/internal/sanitize/sanitize.go#L90-L92
func quoteString(str string) string {
	// We need "standard_conforming_strings=on" and "client_encoding=UTF8" (checked in checkConnection),
	// otherwise we can't sanitize safely: https://github.com/jackc/pgx/issues/868#issuecomment-725544647
	return "'" + strings.ReplaceAll(str, "'", "''") + "'"
}

// Describe implements prometheus.Collector.
func (r *Registry) Describe(ch chan<- *prometheus.Desc) {
	prometheus.DescribeByCollect(r, ch)
}

// Collect implements prometheus.Collector.
func (r *Registry) Collect(ch chan<- prometheus.Metric) {
	r.p.Collect(ch)

	r.rw.RLock()
	defer r.rw.RUnlock()

	ch <- prometheus.MustNewConstMetric(
		prometheus.NewDesc(
			prometheus.BuildFQName(namespace, subsystem, "databases"),
			"The current number of database in the registry.",
			nil, nil,
		),
		prometheus.GaugeValue,
		float64(len(r.colls)),
	)

	for db, colls := range r.colls {
		ch <- prometheus.MustNewConstMetric(
			prometheus.NewDesc(
				prometheus.BuildFQName(namespace, subsystem, "collections"),
				"The current number of collections in the registry.",
				[]string{"db"}, nil,
			),
			prometheus.GaugeValue,
			float64(len(colls)),
			db,
		)
	}
}

// check interfaces
var (
	_ prometheus.Collector = (*Registry)(nil)
)
