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
	"database/sql"
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"golang.org/x/exp/maps"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/mysql/metadata/pool"
	"github.com/FerretDB/FerretDB/internal/clientconn/conninfo"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/util/fsql"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"github.com/FerretDB/FerretDB/internal/util/must"
	"github.com/FerretDB/FerretDB/internal/util/state"
)

const (
	// MySQL table name where FerretDB metadata is stored.
	metadataTableName = backends.ReservedPrefix + "database_metadata"

	// MySQL max table name length.
	maxTableNameLength = 64

	// MySQL max index name length.
	maxIndexNameLength = 64
)

// Parts of Prometheus metric names.
const (
	namespace = "ferretdb"
	subsystem = "mysql_metadata"
)

// specialCharacters are unsupported characters for MySQL table name that are replaced with `_`.
var specialCharacters = regexp.MustCompile("[^a-z][^a-z0-9_]*")

// Registry provides access to MySQL databases and collections information.
//
// Exported methods and [getPool] are safe for concurrent use. Other unexported methods are not.
//
// All methods should call [getPool] to check authentication.
// There is no authorization yet - if username/password is correct,
// all databases and collections are visible as far as Registry is concerned.
//
// Registry metadata is loaded upon first call by client, using [conninfo] in the context of the client.
//
//nolint:vet // for readability
type Registry struct {
	p *pool.Pool
	l *slog.Logger

	// rw protects colls but also acts like a global lock for the whole registry.
	// The latter effectively replaces transactions (see the mysql backend package description for more info).
	// One global lock should be replaced by more granular locks – one per database or even one per collection.
	// But that requires some redesign.
	// TODO https://github.com/FerretDB/FerretDB/issues/2755
	rw    sync.RWMutex
	colls map[string]map[string]*Collection // database name -> collection name -> collection

	// multikey holds the names of the complete multikey side tables (multikey.go).
	multikey map[string]struct{}

	// textJSON is set for a server that keeps JSON as text (MariaDB); see TextJSON.
	textJSON      bool
	explainFormat string
}

// NewRegistry creates a registry for the MySQL databases with a given base URI.
func NewRegistry(u string, l *slog.Logger, sp *state.Provider) (*Registry, error) {
	p, err := pool.New(u, l, sp)
	if err != nil {
		return nil, err
	}

	r := &Registry{
		p: p,
		l: l,
	}

	return r, nil
}

// Close closes the registry.
func (r *Registry) Close() {
	r.p.Close()
}

// getPool returns a pool of connections to MySQL database
// for the username/password combination in the context using [conninfo]
// (or any pool if authentication is bypassed)
//
// It loads metadata if it hasn't been loaded from the database yet.
//
// It acquires read lock to check metadata, if metadata is empty it acquires write lock
// to load metadata, so it is safe for concurrent use.
//
// All methods use this method to check authentication and load metadata.
func (r *Registry) getPool(ctx context.Context) (*fsql.DB, error) {
	connInfo := conninfo.Get(ctx)

	var p *fsql.DB

	if connInfo.BypassBackendAuth() {
		if p = r.p.GetAny(); p == nil {
			var err error
			// Use the configured backend credentials during startup.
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

	// MariaDB answers VERSION() with "...-MariaDB...": its JSON is LONGTEXT.
	var version string
	if err = p.QueryRowContext(ctx, `SELECT VERSION()`).Scan(&version); err == nil {
		r.textJSON = strings.Contains(strings.ToLower(version), "mariadb")
	}

	// The wire-compatible servers expose different server identifiers.
	// Dolt advertises a MySQL version number and identifies itself in the comment.
	var versionComment string
	if !strings.Contains(strings.ToLower(version), "tidb") {
		_ = p.QueryRowContext(ctx, `SELECT @@version_comment`).Scan(&versionComment)
	}
	r.explainFormat = serverExplainFormat(version, versionComment)

	if err := r.initDiscoveredCollections(ctx, p, dbNames); err != nil {
		return nil, lazyerrors.Error(err)
	}
	return p, nil
}

// initDiscoveredCollections loads the schemas reported by discovery. A schema
// can be removed between discovery and the read of its FerretDB catalog.
func (r *Registry) initDiscoveredCollections(ctx context.Context, p *fsql.DB, dbNames []string) error {
	r.colls = make(map[string]map[string]*Collection, len(dbNames))
	for _, dbName := range dbNames {
		if err := r.initCollections(ctx, dbName, p); err != nil {
			var mysqlErr *mysql.MySQLError
			if errors.As(err, &mysqlErr) && (mysqlErr.Number == 1049 || mysqlErr.Number == 1146) {
				continue
			}
			r.colls = nil
			return err
		}
	}
	for dbName := range r.colls {
		r.retryDetachedCollections(ctx, p, dbName)
	}
	return nil
}

// initDBs returns a list of database names using schema information.
// It fetches existing schema (excluding ones reserved for MySQL),
// then finds and returns the schema that contains FerretDB metadata table.
func (r *Registry) initDBs(ctx context.Context, p *fsql.DB) ([]string, error) {
	q := strings.TrimSpace(`
		SELECT schema_name
		FROM information_schema.schemata
	`)

	rows, err := p.QueryContext(ctx, q)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}
	defer rows.Close()

	var dbNames []string

	for rows.Next() {
		var dbName string
		if err = rows.Scan(&dbName); err != nil {
			return nil, lazyerrors.Error(err)
		}

		// schema created by MySQL can be used as a FerretDB database,
		// but if it does not contain FerretDB metadata table, it is not used by FerretDB
		q := strings.TrimSpace(`
			SELECT EXISTS (
				SELECT 1
				FROM information_schema.columns
				WHERE table_schema = ? AND table_name = ?
			)
		`)

		var exist bool
		if err = p.QueryRowContext(ctx, q, dbName, metadataTableName).Scan(&exist); err != nil {
			return nil, lazyerrors.Error(err)
		}

		if exist {
			dbNames = append(dbNames, dbName)
		}
	}

	return dbNames, rows.Err()
}

// initCollection loads collection metadata from the database during initialization.
func (r *Registry) initCollections(ctx context.Context, dbName string, p *fsql.DB) error {
	q := fmt.Sprintf(
		`SELECT %s FROM %s.%s`,
		DefaultColumn,
		QuoteIdent(dbName), metadataTableName,
	)

	rows, err := p.QueryContext(ctx, q)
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

	// Release the metadata cursor before schema changes on the same connection pool.
	rows.Close()
	r.colls[dbName] = colls

	for _, c := range colls {
		if !c.Capped() {
			r.ensureRecordOrder(ctx, p, dbName, c)
		}
		r.ensureSparseIndexes(ctx, p, dbName, c)
		if err := upgradeGeoHistory(ctx, p, dbName, c); err != nil {
			return err
		}
		r.ensureMultikey(ctx, p, dbName, c.TableName, c.Indexes)
	}

	return nil
}

// ensureRecordOrder upgrades legacy ordinary tables. If the current account
// cannot alter a legacy table, other queries can still use that collection.
func (r *Registry) ensureRecordOrder(ctx context.Context, p *fsql.DB, dbName string, c *Collection) {
	const discover = `SELECT column_name FROM information_schema.columns
		WHERE table_schema = ? AND table_name = ?
		AND column_name IN (?, 'my_row_id') AND extra LIKE '%auto_increment%'
		AND column_key IN ('PRI', 'UNI') ORDER BY column_name LIMIT 1`
	lookup := func() error {
		return p.QueryRowContext(ctx, discover, dbName, c.TableName, RecordIDColumn).Scan(&c.RecordOrderColumn)
	}
	err := lookup()
	if errors.Is(err, sql.ErrNoRows) {
		q := fmt.Sprintf("ALTER TABLE %s.%s ADD COLUMN %s BIGINT NOT NULL AUTO_INCREMENT UNIQUE",
			QuoteIdent(dbName), QuoteIdent(c.TableName), QuoteIdent(RecordIDColumn))
		if _, err = p.ExecContext(ctx, q); err == nil {
			c.RecordOrderColumn = RecordIDColumn
		} else if lookup() == nil {
			// A second FerretDB process upgraded this table concurrently.
			err = nil
		}
	}
	if err != nil {
		r.l.WarnContext(ctx, "MySQL collection has no usable record order", slog.String("collection", c.Name), slog.Any("error", err))
	}
}

// DatabaseList returns a sorted list of existing databases.
//
// If the user is not authenticated, it returns an error.
func (r *Registry) DatabaseList(ctx context.Context) ([]string, error) {
	_, err := r.getPool(ctx)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	r.rw.RLock()
	defer r.rw.RUnlock()

	res := maps.Keys(r.colls)
	sort.Strings(res)

	return res, nil
}

// DatabaseGetExisting returns a connection to existing database or nil if it doesn't exist.
//
// If the user is not authenticated, it returns error.
func (r *Registry) DatabaseGetExisting(ctx context.Context, dbName string) (*fsql.DB, error) {
	p, err := r.getPool(ctx)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	r.rw.RLock()
	defer r.rw.RUnlock()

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
func (r *Registry) DatabaseGetOrCreate(ctx context.Context, dbName string) (*fsql.DB, error) {
	p, err := r.getPool(ctx)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	r.rw.Lock()
	defer r.rw.Unlock()

	return r.databaseGetOrCreate(ctx, p, dbName)
}

// databaseGetOrCreate returns a connection to the existing database or newly created database.
//
// The dbName must be a validated database name.
//
// It does not hold the lock.
func (r *Registry) databaseGetOrCreate(ctx context.Context, p *fsql.DB, dbName string) (*fsql.DB, error) {
	db := r.colls[dbName]
	if db != nil {
		return p, nil
	}

	q := fmt.Sprintf(
		`CREATE SCHEMA IF NOT EXISTS %s`,
		QuoteIdent(dbName),
	)

	var err error
	if _, err = p.ExecContext(ctx, q); err != nil {
		return nil, lazyerrors.Error(err)
	}

	// The schema may already carry OUR metadata table while this registry has no
	// entry for it: the registry's view is built once, at startup, from the
	// schemata that had the table then, so a database created by an earlier
	// process - or one whose detection at startup did not see it - reaches here
	// with everything already in place. Creating it again answered
	// "Error 1050 (42S01): Table '_ferretdb_database_metadata' already exists",
	// and every insert into that database failed for as long as the process ran.
	// Adopt what is there instead: read the collections out of it.
	var exists bool

	q = strings.TrimSpace(`
		SELECT EXISTS (
			SELECT 1
			FROM information_schema.columns
			WHERE table_schema = ? AND table_name = ?
		)
	`)

	if err = p.QueryRowContext(ctx, q, dbName, metadataTableName).Scan(&exists); err != nil {
		return nil, lazyerrors.Error(err)
	}

	if exists {
		if err = r.initCollections(ctx, dbName, p); err != nil {
			return nil, lazyerrors.Error(err)
		}

		return p, nil
	}

	q = fmt.Sprintf(
		`CREATE TABLE %s.%s (%s json)`,
		QuoteIdent(dbName), metadataTableName,
		DefaultColumn,
	)

	if _, err = p.ExecContext(ctx, q); err != nil {
		_, _ = r.databaseDrop(ctx, p, dbName)
		return nil, lazyerrors.Error(err)
	}

	// json columns cannot be indexed directly in MySQL. A workaround for this is done by creating a
	// generated column that extracts information that should be indexed.
	//
	// https://dev.mysql.com/doc/refman/5.7/en/create-table-secondary-indexes.html#json-column-indirect-index
	q = fmt.Sprintf(
		`ALTER TABLE %s.%s
		 ADD COLUMN %s VARCHAR(255) GENERATED ALWAYS AS ((%s)) VIRTUAL,
    	 ADD COLUMN %s VARCHAR(255) GENERATED ALWAYS AS ((%s)) VIRTUAL
		`,
		QuoteIdent(dbName), metadataTableName,
		IDIndexColumn, IDColumn,
		TableIndexColumn, "JSON_EXTRACT("+DefaultColumn+", '$.table')",
	)

	if _, err = p.ExecContext(ctx, q); err != nil {
		_, _ = r.databaseDrop(ctx, p, dbName)
		return nil, lazyerrors.Error(err)
	}

	q = fmt.Sprintf(
		`CREATE UNIQUE INDEX %s ON %s.%s (%s)`,
		metadataTableName+"_id_idx",
		QuoteIdent(dbName), metadataTableName,
		IDIndexColumn,
	)

	if _, err = p.ExecContext(ctx, q); err != nil {
		_, _ = r.databaseDrop(ctx, p, dbName)
		return nil, lazyerrors.Error(err)
	}

	q = fmt.Sprintf(
		`CREATE UNIQUE INDEX %s ON %s.%s (%s)`,
		metadataTableName+"_table_idx",
		QuoteIdent(dbName), metadataTableName,
		TableIndexColumn,
	)

	if _, err = p.ExecContext(ctx, q); err != nil {
		_, _ = r.databaseDrop(ctx, p, dbName)
		return nil, lazyerrors.Error(err)
	}

	r.colls[dbName] = map[string]*Collection{}

	return p, nil
}

// DatabaseDrop drops the database.
//
// Returned boolean value indicates whether the database was dropped.
// If database does not exist, (false, nil) is returned.
//
// If user is not authenticated, it returns error.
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
func (r *Registry) databaseDrop(ctx context.Context, p *fsql.DB, dbName string) (bool, error) {
	db := r.colls[dbName]
	if db == nil {
		return false, nil
	}

	// fix cascade delete for mysql
	q := fmt.Sprintf(
		`DROP DATABASE %s`,
		QuoteIdent(dbName),
	)

	if _, err := p.ExecContext(ctx, q); err != nil {
		return false, lazyerrors.Error(err)
	}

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
	columns := make(map[string]string, len(r.colls[dbName]))
	for _, c := range r.colls[dbName] {
		columns[c.TableName] = c.RecordOrderColumn
	}
	r.rw.RUnlock()
	if len(columns) == 0 {
		return nil, nil
	}

	// Read committed validation patches from other instances in one query.
	// Record order is discovered from the physical table, not serialized.
	q := fmt.Sprintf("SELECT %s FROM %s.%s", DefaultColumn, QuoteIdent(dbName), QuoteIdent(metadataTableName))
	rows, err := p.QueryContext(ctx, q)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}
	defer rows.Close()
	res := make([]*Collection, 0, len(columns))
	for rows.Next() {
		var c Collection
		if err := rows.Scan(&c); err != nil {
			return nil, lazyerrors.Error(err)
		}
		if column, ok := columns[c.TableName]; ok {
			c.RecordOrderColumn = column
			res = append(res, &c)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, lazyerrors.Error(err)
	}
	sort.Slice(res, func(i, j int) bool { return res[i].Name < res[j].Name })

	return res, nil
}

// CollectionCreateParams contains parameters for CollectionCreate.
type CollectionCreateParams struct {
	Validation      backends.ValidationOptions
	DBName          string
	Name            string
	CappedSize      int64
	CappedDocuments int64
}

// Capped returns true if capped collection creation is requested.
func (cpp *CollectionCreateParams) Capped() bool {
	return cpp.CappedSize > 0 // TODO https://github.com/FerretDB/FerretDB/issues/3631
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
func (r *Registry) collectionCreate(ctx context.Context, p *fsql.DB, params *CollectionCreateParams) (bool, error) {
	dbName, collectionName := params.DBName, params.Name

	_, err := r.databaseGetOrCreate(ctx, p, dbName)
	if err != nil {
		return false, lazyerrors.Error(err)
	}

	colls := r.colls[dbName]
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
			// A rename can commit before physical cleanup completes.
			occupied, err := physicalTableExists(ctx, p, dbName, tableName)
			if err != nil {
				return false, lazyerrors.Error(err)
			}
			if !occupied {
				pending, err := physicalTableExists(ctx, p, dbName, detachedCollectionsTable)
				if err != nil {
					return false, lazyerrors.Error(err)
				}
				if !pending {
					break
				}
				q := fmt.Sprintf("SELECT EXISTS(SELECT 1 FROM %s.%s WHERE table_name = ?)",
					QuoteIdent(dbName), QuoteIdent(detachedCollectionsTable))
				if err := p.QueryRowContext(ctx, q, tableName).Scan(&occupied); err != nil {
					return false, lazyerrors.Error(err)
				}
			}
			if !occupied {
				break
			}
		}

		s++
	}

	c := &Collection{
		Name:            collectionName,
		UUID:            uuid.NewString(),
		TableName:       tableName,
		Validation:      params.Validation,
		CappedSize:      params.CappedSize,
		CappedDocuments: params.CappedDocuments,
	}

	q := fmt.Sprintf(`CREATE TABLE %s.%s (`, QuoteIdent(dbName), tableName)

	if params.Capped() {
		q += fmt.Sprintf(`%s bigint PRIMARY KEY, `, RecordIDColumn)
	} else {
		q += fmt.Sprintf(`%s bigint AUTO_INCREMENT PRIMARY KEY, `, RecordIDColumn)
		c.RecordOrderColumn = RecordIDColumn
	}

	q += fmt.Sprintf(`%s json)`, DefaultColumn)

	if _, err = p.ExecContext(ctx, q); err != nil {
		return false, lazyerrors.Error(err)
	}

	q = fmt.Sprintf(
		`INSERT INTO %s.%s (%s) VALUES (?)`,
		QuoteIdent(dbName), metadataTableName,
		DefaultColumn,
	)

	if _, err = p.ExecContext(ctx, q, c); err != nil {
		q = fmt.Sprintf(`DROP TABLE %s.%s`, QuoteIdent(dbName), tableName)
		_, _ = p.ExecContext(ctx, q)

		return false, lazyerrors.Error(err)
	}

	if r.colls[dbName] == nil {
		r.colls[dbName] = map[string]*Collection{}
	}
	r.colls[dbName][collectionName] = c

	err = r.indexesCreate(ctx, p, dbName, collectionName, []IndexInfo{{
		Name:   "_id_",
		Key:    []IndexKeyPair{{Field: "_id"}},
		Unique: true,
	}})
	if err != nil {
		_, _ = r.collectionDrop(ctx, p, dbName, collectionName)
		return false, lazyerrors.Error(err)
	}

	// The capped oplog (local.oplog.rs) is tailed with a {ts: {$gt: <last>}} cursor. A JSON
	// column/expression cannot be indexed directly here, so index the ts value CAST to
	// DECIMAL, letting an idle OpLog tail resume with an index range scan instead of
	// re-scanning the whole capped collection on every awaitData poll. Two portable forms are
	// tried so the same backend works on MySQL AND MariaDB:
	//   1. MySQL 8.0.13+ functional key part: CREATE INDEX ... ((CAST(col->>'$.ts' AS ...))).
	//   2. MariaDB (and pre-8.0.13 MySQL) have no functional key parts, so fall back to the
	//      SAME generated-STORED-column workaround the regular indexes use (see
	//      databaseGetOrCreate / indexesCreate): add a STORED column holding the CAST and
	//      index THAT column. MariaDB supports STORED generated columns and indexing them.
	// BEST-EFFORT: every step is non-fatal — on failure the tail still works via a sequential
	// scan, so it never blocks collection creation; each failed statement is logged with its
	// exact SQL and error (MySQL has no CREATE INDEX IF NOT EXISTS). NOTE: the engine only uses
	// the index when query.go's range pushdown expression matches the indexed expression, so a
	// live EXPLAIN on MySQL AND MariaDB must confirm the {ts:{$gt}} pushdown actually uses it
	// (the pushdown may need to emit the same CAST expression); until then this only ensures
	// the index EXISTS on both engines.
	if dbName == "local" && collectionName == "oplog.rs" {
		idxName := tableName + "_ts_idx"
		// JSON_UNQUOTE(JSON_EXTRACT(...)), not `->>`: MariaDB has neither operator.
		castExpr := fmt.Sprintf("CAST(JSON_UNQUOTE(JSON_EXTRACT(%s, '$.ts')) AS DECIMAL(65,10))", DefaultColumn)

		// 1. MySQL: a functional index directly on the CAST expression.
		funcIdxQ := fmt.Sprintf("CREATE INDEX %s ON %s.%s ((%s))", idxName, QuoteIdent(dbName), tableName, castExpr)
		if _, err = p.ExecContext(ctx, funcIdxQ); err != nil {
			// 2. MariaDB fallback: a STORED generated column on the CAST, then index the column.
			tsCol := tableName + "_ts"
			genColQ := fmt.Sprintf(
				"ALTER TABLE %s.%s ADD COLUMN %s DECIMAL(65,10) GENERATED ALWAYS AS (%s) STORED",
				QuoteIdent(dbName), tableName, tsCol, castExpr,
			)
			colIdxQ := fmt.Sprintf("CREATE INDEX %s ON %s.%s (%s)", idxName, QuoteIdent(dbName), tableName, tsCol)

			_, genErr := p.ExecContext(ctx, genColQ)
			var colErr error
			if genErr == nil {
				_, colErr = p.ExecContext(ctx, colIdxQ)
			}

			if genErr != nil || colErr != nil {
				r.l.WarnContext(
					ctx,
					"Failed to create the oplog ts index on the mysql/mariadb backend; "+
						"the OpLog tail will fall back to a sequential scan",
					slog.String("functional_index_sql", funcIdxQ),
					slog.Any("functional_index_error", err),
					slog.String("generated_column_sql", genColQ),
					slog.Any("generated_column_error", genErr),
					slog.String("column_index_sql", colIdxQ),
					slog.Any("column_index_error", colErr),
				)
			}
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

	return r.collectionGet(dbName, collectionName), nil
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
func LockSearchIndexOwner(ctx context.Context, tx *fsql.Tx, dbName, owner string) (bool, error) {
	q := fmt.Sprintf("SELECT 1 FROM %s.%s WHERE JSON_UNQUOTE(JSON_EXTRACT(%s, '$.uuid')) = ? LOCK IN SHARE MODE",
		QuoteIdent(dbName), QuoteIdent(metadataTableName), DefaultColumn)
	var found int
	err := tx.QueryRowContext(ctx, q, owner).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func deleteSearchIndexRecords(ctx context.Context, tx *fsql.Tx, dbName, owner string) error {
	q := fmt.Sprintf("SELECT JSON_UNQUOTE(JSON_EXTRACT(%s, '$.table')) FROM %s.%s WHERE %s IN (?)",
		DefaultColumn, QuoteIdent(dbName), QuoteIdent(metadataTableName), IDIndexColumn)
	var table string
	arg, err := sjson.MarshalSingleValue(backends.SearchIndexCatalogName)
	if err != nil {
		return err
	}
	err = tx.QueryRowContext(ctx, q, string(arg)).Scan(&table)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	q = fmt.Sprintf("DELETE FROM %s.%s WHERE JSON_UNQUOTE(JSON_EXTRACT(%s, '$.owner')) = ?",
		QuoteIdent(dbName), QuoteIdent(table), DefaultColumn)
	_, err = tx.ExecContext(ctx, q, owner)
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
func (r *Registry) collectionDrop(ctx context.Context, p *fsql.DB, dbName, collectionName string) (bool, error) {
	db := r.colls[dbName]
	if db == nil {
		return false, nil
	}

	c := r.collectionGet(dbName, collectionName)
	if c == nil {
		return false, nil
	}

	if err := r.dropCollectionTables(ctx, p, dbName, c); err != nil {
		return false, lazyerrors.Error(err)
	}

	// DDL commits implicitly. Keep both metadata deletions in the same
	// transaction, and allow a retry if the table has already been dropped.
	if err := p.InTransaction(ctx, func(tx *fsql.Tx) error {
		return deleteCollectionMetadata(ctx, tx, dbName, c)
	}); err != nil {
		return false, lazyerrors.Error(err)
	}

	delete(r.colls[dbName], collectionName)

	return true, nil
}

func (r *Registry) dropCollectionTables(ctx context.Context, p *fsql.DB, dbName string, c *Collection) error {
	q := fmt.Sprintf("DROP TABLE IF EXISTS %s.%s", QuoteIdent(dbName), QuoteIdent(c.TableName))
	if _, err := p.ExecContext(ctx, q); err != nil {
		return err
	}
	if r.textJSON && c.UUID != "" {
		if err := dropVectorTables(ctx, p, dbName, c.UUID); err != nil {
			return err
		}
	}
	return r.dropMultikey(ctx, p, dbName, c.TableName, c.Indexes, nil)
}

func deleteCollectionMetadata(ctx context.Context, tx *fsql.Tx, dbName string, c *Collection) error {
	arg, err := sjson.MarshalSingleValue(c.Name)
	if err != nil {
		return err
	}
	q := fmt.Sprintf("DELETE FROM %s.%s WHERE %s IN (?)", QuoteIdent(dbName), QuoteIdent(metadataTableName), IDIndexColumn)
	if _, err := tx.ExecContext(ctx, q, string(arg)); err != nil {
		return err
	}
	return deleteSearchIndexRecords(ctx, tx, dbName, c.UUID)
}

// CollectionRename renames a collection in the database.
//
// The collection name is updated, but the original table name is kept.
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

	target := r.collectionGet(dbName, newCollectionName)
	if target != nil && (!dropTarget || oldCollectionName == newCollectionName) {
		return false, backends.NewError(backends.ErrorCodeCollectionAlreadyExists, nil)
	}

	if target != nil {
		if err := ensureDetachedCollections(ctx, p, dbName); err != nil {
			return false, err
		}
	}

	q := fmt.Sprintf("UPDATE %s.%s SET %s = ? WHERE %s = ?",
		QuoteIdent(dbName), QuoteIdent(metadataTableName), DefaultColumn, IDIndexColumn)
	arg, err := sjson.MarshalSingleValue(oldCollectionName)
	if err != nil {
		return false, lazyerrors.Error(err)
	}
	err = p.InTransaction(ctx, func(tx *fsql.Tx) error {
		current, err := LockCollectionIndexes(ctx, tx, dbName, c.TableName, true)
		if errors.Is(err, sql.ErrNoRows) || err == nil && current.Name != oldCollectionName {
			return backends.NewError(backends.ErrorCodeCollectionDoesNotExist, nil)
		}
		if err != nil {
			return err
		}
		current.RecordOrderColumn = c.RecordOrderColumn
		c = current
		expected := params.ExpectedTarget
		if expected != nil && target == nil {
			return backends.ErrRenameTargetChanged
		}
		if target != nil {
			current, err = LockCollectionIndexes(ctx, tx, dbName, target.TableName, true)
			if err != nil {
				if expected != nil && errors.Is(err, sql.ErrNoRows) {
					return backends.ErrRenameTargetChanged
				}
				return err
			}
			if current.Name != newCollectionName {
				return backends.NewError(backends.ErrorCodeCollectionAlreadyExists, nil)
			}
			if expected != nil {
				info := backends.CollectionInfo{UUID: current.UUID, Validation: current.Validation, CappedSize: current.CappedSize, CappedDocuments: current.CappedDocuments}
				if !expected.Matches(info, current.Indexes.BackendIndexes()) {
					return backends.ErrRenameTargetChanged
				}
			}
			target = current
			if err := queueDetachedCollection(ctx, tx, dbName, target); err != nil {
				return err
			}
			if err := deleteCollectionMetadata(ctx, tx, dbName, target); err != nil {
				return err
			}
		}
		c.Name = newCollectionName
		data, err := sjson.Marshal(c.marshal())
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, q, string(data), arg)
		return err
	})
	if err != nil {
		return false, err
	}

	r.colls[dbName][newCollectionName] = c
	delete(r.colls[dbName], oldCollectionName)

	if target != nil {
		r.retryDetachedCollections(ctx, p, dbName)
	}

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

// indexesCreate creates indexes in the collection.
// Existing indexes with given names are ignored.
//
// It does not hold the lock.
func (r *Registry) indexesCreate(ctx context.Context, p *fsql.DB, dbName, collectionName string, indexes []IndexInfo) error {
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

	allIndexes := make(map[string]string, len(db))      // to check if the index already exists
	allMySQLIndexes := make(map[string]string, len(db)) // to ensure there are no indexes with the same name in the MySQL schema

	for _, coll := range db {
		for _, index := range coll.Indexes {
			allIndexes[index.Name] = coll.Name
			allMySQLIndexes[index.Index] = coll.Name
		}
	}

	var createdIndexes, hashedIndexes []IndexInfo
	var published bool
	defer func() {
		if published || len(createdIndexes) == 0 {
			return
		}
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		// If COMMIT returned a connection error, check the durable catalog
		// before dropping a physical index that might have been published.
		var current *Collection
		if err := p.InTransaction(cleanup, func(tx *fsql.Tx) error {
			var err error
			current, err = LockCollectionIndexes(cleanup, tx, dbName, c.TableName, true)
			return err
		}); err != nil {
			return
		}
		for _, index := range createdIndexes {
			if slices.ContainsFunc(current.Indexes, func(existing IndexInfo) bool { return existing.Index == index.Index }) {
				continue
			}
			if index.Sparse {
				_ = dropSparseIndex(cleanup, p, dbName, c.TableName, index)
			} else if index.hashed() {
				_ = dropHashedIndex(cleanup, p, dbName, c.TableName, index)
			} else {
				q := fmt.Sprintf("DROP INDEX %s ON %s.%s", QuoteIdent(index.Index), QuoteIdent(dbName), QuoteIdent(c.TableName))
				_, _ = p.ExecContext(cleanup, q)
			}
		}
	}()

	for _, index := range indexes {
		if coll, ok := allIndexes[index.Name]; ok && coll == collectionName {
			continue
		}

		tableNamePart := c.TableName
		tableNamePartMax := maxIndexNameLength/2 - 1 // 1 for the separator between table name and index name

		if len(tableNamePart) > tableNamePartMax {
			tableNamePart = tableNamePart[:tableNamePartMax]
		}

		indexNamePart := specialCharacters.ReplaceAllString(strings.ToLower(index.Name), "_")

		h := fnv.New32a()
		must.NotFail(h.Write([]byte(index.Name)))
		if index.hashed() {
			// A replacement index with a different key pattern must use a
			// different hash column, even while a reader has the old catalog.
			for _, key := range index.Key {
				_, _ = fmt.Fprintf(h, "[%q,%t,%t]", key.Field, key.Hashed, key.Descending)
			}
		}
		s := h.Sum32()

		var mysqlIndexName string

		for {
			suffixHash := fmt.Sprintf("_%08x_idx", s)
			if l := maxIndexNameLength/2 - len(suffixHash); len(indexNamePart) > l {
				indexNamePart = indexNamePart[:l]
			}

			mysqlIndexName = fmt.Sprintf("%s_%s%s", tableNamePart, indexNamePart, suffixHash)

			// indexes must be unique across the whole database, so we check for duplicates for all other collections.
			_, duplicate := allMySQLIndexes[mysqlIndexName]

			if !duplicate {
				break
			}

			s++
		}

		index.Index = mysqlIndexName
		if index.Name == backends.DefaultIndexName {
			if err := installIDIndex(ctx, p, dbName, c, index.Index, false); err != nil {
				return err
			}
			createdIndexes = append(createdIndexes, index)
			allIndexes[index.Name] = collectionName
			allMySQLIndexes[index.Index] = collectionName
			continue
		}
		if index.ordinaryBTree() && index.PartialFilterExpression != nil {
			if err := common.ValidatePartialFilter(nil, index.PartialFilterExpression); err != nil {
				return err
			}
		}
		// A prefix cannot establish uniqueness. Check complete BSON tuples
		// under the catalog lock, as for a converted index.
		if index.Unique && index.ordinaryBTree() && (!index.Sparse || index.Collation != nil || index.PartialFilterExpression != nil) {
			if _, err := makeUniqueKeys(index); err != nil {
				return err
			}
			index.ConvertedUnique = true
		}
		if index.Sparse {
			if err := createSparseIndex(ctx, p, dbName, c.TableName, &index); err != nil {
				return err
			}
			if index.sparseDigest() {
				hashedIndexes = append(hashedIndexes, index)
			}
			createdIndexes = append(createdIndexes, index)
			allIndexes[index.Name] = collectionName
			allMySQLIndexes[index.Index] = collectionName
			continue
		}

		q := `
			SELECT c.column_name, c.data_type='varchar' AND c.extra LIKE '%GENERATED%' AND NOT EXISTS (
				SELECT 1 FROM information_schema.statistics s WHERE s.table_schema=c.table_schema
				AND s.table_name=c.table_name AND s.column_name=c.column_name
			) FROM information_schema.columns c WHERE c.table_schema = ? AND c.table_name = ?
		`

		var allColumns []string
		unusedLegacy := map[string]bool{}

		var rows *fsql.Rows

		rows, err = p.QueryContext(ctx, q, dbName, c.TableName)
		if err != nil {
			return lazyerrors.Error(err)
		}
		defer rows.Close()

		for rows.Next() {
			var c string
			var unused bool
			if err = rows.Scan(&c, &unused); err != nil {
				return lazyerrors.Error(err)
			}
			unusedLegacy[c] = unused
			allColumns = append(allColumns, c)
		}

		if err = rows.Err(); err != nil {
			return lazyerrors.Error(err)
		}

		// An index KEY is a field path the client chose, and it used to be spliced
		// into both statements below unescaped - so `createIndex({"a')) STORED,
		// ADD COLUMN pwned VARCHAR(1) GENERATED ALWAYS AS (('x": 1})` wrote the
		// client's DDL. The PostgreSQL backend already sanitized here ("It's
		// important to sanitize field.Field data here, as it's a user-provided
		// value"); this one did not. Two things follow from that:
		//   * the COLUMN is named by SafeColumnName - the same replace-and-hash
		//     treatment table and index names get, so it can only be a name;
		//   * the JSON path is a quoted string LITERAL, because MySQL wants a
		//     literal there and a quote in the field would otherwise end it.
		// The generated name is also what the index is built on, which fixes a
		// second bug: `columns[i] = key.Field` indexed `a.b`, a column that does
		// not exist, so any dotted index key failed outright.
		// The ADD COLUMN clauses are collected and only then joined, because a key
		// whose column already exists adds NONE - and the old code appended the
		// separating comma by position anyway. So a second index on a field that
		// already had one produced either a trailing comma or, when every key was
		// already extracted, the bare statement `ALTER TABLE db.t`: MySQL answered
		// "Error 1064 (42000): You have an error in your SQL syntax", and creating
		// any index on an already-indexed field failed.
		adds := make([]string, 0, len(index.Key))
		columns := make([]string, len(index.Key))

		for i, key := range index.Key {
			if key.Hashed {
				column := index.HashedColumn()
				if !slices.Contains(allColumns, column) {
					adds = append(adds, "ADD COLUMN "+QuoteIdent(column)+" BIGINT")
				}
				columns[i] = QuoteIdent(column)
				continue
			}
			columnName := SafeColumnName(key.Field)

			// Older releases retained VARCHAR columns after DROP INDEX.
			// Widen an unused one when the field is indexed again.
			widen := key.Field != "_id" && unusedLegacy[columnName]
			if !slices.Contains(allColumns, columnName) || widen {
				action := "ADD"
				if widen {
					action = "MODIFY"
					delete(unusedLegacy, columnName)
				}
				adds = append(adds, fmt.Sprintf(
					`%s COLUMN %s LONGTEXT CHARACTER SET utf8mb4 COLLATE utf8mb4_bin GENERATED ALWAYS AS ((JSON_EXTRACT(%s, %s))) VIRTUAL`,
					action, QuoteIdent(columnName), DefaultColumn, QuoteString(IndexJSONPath(key.Field))))
				// Within one createIndexes call the same field may appear twice; the
				// column is added once.
				allColumns = append(allColumns, columnName)
			}

			columns[i] = QuoteIdent(columnName)

			if key.Descending {
				columns[i] += " DESC"
			}
		}

		if len(adds) > 0 && !index.hashed() {
			q = fmt.Sprintf(
				`ALTER TABLE %s.%s %s`,
				QuoteIdent(dbName), QuoteIdent(c.TableName),
				strings.Join(adds, ", "),
			)

			if _, err = p.ExecContext(ctx, q); err != nil {
				return lazyerrors.Error(err)
			}
		}

		// Reserve eight bytes per BIGINT hash and share the remaining
		// InnoDB key budget among the utf8mb4 text prefixes.
		var textColumns []string
		for i, key := range index.Key {
			if !key.Hashed {
				textColumns = append(textColumns, columns[i])
			}
		}
		textColumns = prefixedKeyColumns(textColumns, len(columns)-len(textColumns))
		for i, key := range index.Key {
			if !key.Hashed {
				columns[i], textColumns = textColumns[0], textColumns[1:]
			}
		}
		q = "CREATE "

		if index.Unique && !index.ConvertedUnique {
			q += "UNIQUE "
		}

		q += "INDEX %s ON %s.%s (%s)"

		q = fmt.Sprintf(
			q,
			QuoteIdent(index.Index),
			QuoteIdent(dbName), QuoteIdent(c.TableName),
			strings.Join(columns, ", "),
		)

		if index.hashed() {
			adds = append(adds, fmt.Sprintf("ADD INDEX %s (%s)", QuoteIdent(index.Index), strings.Join(columns, ", ")))
			q = fmt.Sprintf("ALTER TABLE %s.%s %s", QuoteIdent(dbName), QuoteIdent(c.TableName), strings.Join(adds, ", "))
		}

		if _, err = p.ExecContext(ctx, q); err != nil {
			return lazyerrors.Error(err)
		}

		createdIndexes = append(createdIndexes, index)
		if index.hashed() {
			hashedIndexes = append(hashedIndexes, index)
		}
		c.Indexes = append(c.Indexes, index)
		allIndexes[index.Name] = collectionName
		allMySQLIndexes[index.Index] = collectionName
	}

	if len(createdIndexes) == 0 {
		return nil
	}

	var updated *Collection
	err = p.InTransaction(ctx, func(tx *fsql.Tx) error {
		var err error
		updated, err = LockCollectionIndexes(ctx, tx, dbName, c.TableName, true)
		if err != nil {
			return err
		}
		if updated.Name != collectionName {
			return backends.NewError(backends.ErrorCodeCollectionDoesNotExist, nil)
		}
		// Recheck sparse catalog entries while holding the publication lock.
		pending := make(Indexes, 0, len(createdIndexes))
		for _, index := range createdIndexes {
			if index.Sparse {
				i := slices.IndexFunc(updated.Indexes, func(existing IndexInfo) bool { return existing.Name == index.Name })
				if i >= 0 {
					prior := updated.Indexes[i]
					if !slices.Equal(prior.Key, index.Key) {
						return handlererrors.NewCommandErrorMsg(handlererrors.ErrIndexKeySpecsConflict, "Index name already exists with different keys")
					}
					if !prior.Sparse || prior.Unique != index.Unique || prior.Hidden != index.Hidden {
						return handlererrors.NewCommandErrorMsg(handlererrors.ErrIndexOptionsConflict, "Index name already exists with different options")
					}
					continue
				}
			}
			pending = append(pending, index)
		}
		if len(pending) == 0 {
			return nil
		}
		if err := validateExistingIndexKeys(ctx, tx, dbName, c.TableName, pending); err != nil {
			return err
		}
		if err := ValidateManagedUniqueKeys(ctx, tx, dbName, c.TableName, pending, nil, nil); err != nil {
			if backends.ErrorCodeIs(err, backends.ErrorCodeInsertDuplicateID) {
				return handlererrors.NewCommandErrorMsg(handlererrors.ErrDuplicateKeyInsert, err.Error())
			}
			return err
		}
		if len(hashedIndexes) != 0 {
			if err := backfillHashedIndexes(ctx, tx, dbName, c.TableName, hashedIndexes); err != nil {
				return err
			}
		}
		if err := initializeGeoHistory(ctx, tx, dbName, c.TableName, pending); err != nil {
			return err
		}
		updated.Indexes = append(updated.Indexes, pending...)
		return storeCollectionIndexes(ctx, tx, dbName, updated)
	})
	if err != nil {
		return err
	}
	published = true
	updated.RecordOrderColumn = c.RecordOrderColumn
	r.colls[dbName][collectionName] = updated
	r.ensureMultikey(ctx, p, dbName, c.TableName, updated.Indexes)
	for _, idx := range createdIndexes {
		if idx.ConvertedUnique {
			r.ensureUniqueDigest(ctx, p, dbName, updated, idx.Index)
		}
	}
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
func (r *Registry) indexesDrop(ctx context.Context, p *fsql.DB, dbName, collectionName string, indexNames []string) error {
	// check if the collection exists
	c := r.collectionGet(dbName, collectionName)
	if c == nil {
		return nil
	}

	var dropped, droppedHashed []IndexInfo

	// find the collection in the list of collections
	for _, name := range indexNames {
		i := slices.IndexFunc(c.Indexes, func(i IndexInfo) bool { return name == i.Name })
		if i < 0 {
			continue
		}

		if c.Indexes[i].hashed() {
			droppedHashed = append(droppedHashed, c.Indexes[i])
			continue
		}

		if c.Indexes[i].Sparse {
			dropped = append(dropped, c.Indexes[i])
			continue
		}

		// MySQL drops an index FROM A TABLE: `DROP INDEX <index> ON <db>.<table>`.
		// This was PostgreSQL's `DROP INDEX <schema>.<index>`, unquoted, so dropping
		// an index always failed - which is why the conformance run's index/drop
		// answered a different list of indexes here than everywhere else.
		q := fmt.Sprintf(
			"DROP INDEX %s ON %s.%s",
			QuoteIdent(c.Indexes[i].Index),
			QuoteIdent(dbName), QuoteIdent(c.TableName),
		)
		if _, err := p.ExecContext(ctx, q); err != nil {
			return lazyerrors.Error(err)
		}

		dropped = append(dropped, c.Indexes[i])
		c.Indexes = slices.Delete(c.Indexes, i, i+1)
	}

	if len(dropped) == 0 && len(droppedHashed) == 0 {
		return nil
	}

	removed := append(slices.Clone(dropped), droppedHashed...)
	var updated *Collection
	err := p.InTransaction(ctx, func(tx *fsql.Tx) error {
		var err error
		updated, err = LockCollectionIndexes(ctx, tx, dbName, c.TableName, true)
		if err != nil {
			return err
		}
		if updated.Name != collectionName {
			return backends.NewError(backends.ErrorCodeCollectionDoesNotExist, nil)
		}
		updated.Indexes = slices.DeleteFunc(updated.Indexes, func(index IndexInfo) bool {
			return slices.ContainsFunc(removed, func(old IndexInfo) bool { return index.Index == old.Index })
		})
		return storeCollectionIndexes(ctx, tx, dbName, updated)
	})
	if err != nil {
		return err
	}
	updated.RecordOrderColumn = c.RecordOrderColumn
	r.colls[dbName][collectionName] = updated
	for _, index := range droppedHashed {
		if err := dropHashedIndex(ctx, p, dbName, c.TableName, index); err != nil {
			return err
		}
	}
	for _, index := range dropped {
		if index.UniqueDigest != "" {
			if err := dropUniqueDigest(ctx, p, dbName, c.TableName, index.UniqueDigest); err != nil {
				return err
			}
		}
		if index.Sparse {
			if err := dropSparseIndex(ctx, p, dbName, c.TableName, index); err != nil {
				return err
			}
		}
	}
	return r.dropMultikey(ctx, p, dbName, c.TableName, dropped, updated.Indexes)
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

// PrefixedKeyColumns limits LONGTEXT key parts to the InnoDB index budget.
func PrefixedKeyColumns(columns []string) []string {
	return prefixedKeyColumns(columns, 0)
}

func prefixedKeyColumns(columns []string, hashes int) []string {
	if len(columns) == 0 {
		return columns
	}
	const maxKeyBytes = 3072
	chars := min(255, (maxKeyBytes-8*hashes)/4/len(columns))
	res := make([]string, len(columns))

	for i, c := range columns {
		name, desc, _ := strings.Cut(c, " ")
		res[i] = fmt.Sprintf("%s(%d)", name, chars)

		if desc != "" {
			res[i] += " " + desc
		}
	}

	return res
}

// IndexJSONPath returns the MySQL JSON path of an index key's field path, every
// member quoted. `$.` followed by the dotted path itself was refused for any
// member that is not a plain identifier - "Invalid JSON path expression" for
// `services.accounts-lockout.unlockTime` (a dash) and `profile.emailBuffer.0`
// (a digit) - so those indexes were never created at all. A quote or a
// backslash inside a member is escaped, so it cannot end the member early.
func IndexJSONPath(field string) string {
	escape := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	parts := strings.Split(field, ".")

	for i, part := range parts {
		parts[i] = `"` + escape.Replace(part) + `"`
	}

	return "$." + strings.Join(parts, ".")
}

// TextJSON reports whether the server keeps JSON as text (MariaDB), so that
// every JSON function call parses a document again; queries then push down
// only what an index answers (query.go, whereOptions).
func (r *Registry) TextJSON() bool {
	r.rw.RLock()
	defer r.rw.RUnlock()

	return r.textJSON
}

// ExplainFormat returns the native execution-plan format for the server.
func (r *Registry) ExplainFormat() string {
	r.rw.RLock()
	defer r.rw.RUnlock()

	return r.explainFormat
}

func serverExplainFormat(version, comment string) string {
	switch {
	case strings.Contains(strings.ToLower(version), "tidb"):
		return "row"
	case strings.HasPrefix(strings.ToLower(comment), "dolt"):
		return "TREE"
	default:
		return "JSON"
	}
}
