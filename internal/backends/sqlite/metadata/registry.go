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
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"golang.org/x/exp/maps"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/sqlite/metadata/pool"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/fsql"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"github.com/FerretDB/FerretDB/internal/util/must"
	"github.com/FerretDB/FerretDB/internal/util/state"
)

const (
	// This prefix is reserved by SQLite for internal use,
	// see https://www.sqlite.org/lang_createtable.html.
	reservedTablePrefix = "sqlite_"

	// SQLite table name where FerretDB metadata is stored.
	metadataTableName = backends.ReservedPrefix + "collections"

	// CommitTable retains session outcomes across logical database drops.
	CommitTable = backends.ReservedPrefix + "transaction_commits"
)

// Parts of Prometheus metric names.
const (
	namespace = "ferretdb"
	subsystem = "sqlite_metadata"
)

// Registry provides access to SQLite databases and collections information.
//
// Exported methods are safe for concurrent use. Unexported methods are not.
type Registry struct {
	deployment    *fsql.DB
	memoryJournal atomic.Pointer[string]
	p             *pool.Pool
	l             *slog.Logger
	BatchSize     int

	// rw protects colls but also acts like a global lock for the whole registry.
	// The latter effectively replaces transactions (see the sqlite backend package description for more info).
	// One global lock should be replaced by more granular locks – one per database or even one per collection.
	// But that requires some redesign.
	// TODO https://github.com/FerretDB/FerretDB/issues/2755
	rw    sync.RWMutex
	colls map[string]map[string]*Collection // database name -> collection name -> collection

	usageMu sync.Mutex
	usage   map[string]*indexUsage
}

// MatchCollectionUUIDPredicate binds the namespace and table to the recorded UUID in the read snapshot.
const MatchCollectionUUIDPredicate = "EXISTS (SELECT 1 FROM " + metadataTableName +
	" WHERE name = ? AND table_name = ? AND settings->>'uuid' = ?)"

// MatchTTLIndexPredicate checks that a reaper still holds the committed TTL settings.
const MatchTTLIndexPredicate = "EXISTS (SELECT 1 FROM " + metadataTableName +
	" AS m, json_each(m.settings, '$.indexes') AS i WHERE m.table_name = ? AND m.settings->>'uuid' = ?" +
	" AND i.value->>'name' = ? AND i.value->>'expireAfterSeconds' = ? AND i.value->>'$.key[0].field' = ?" +
	" AND i.value->'partialFilterExpression' IS ?)"

// InMemory reports whether each database is pinned to one connection.
func (r *Registry) InMemory() bool { return r.p.DeploymentFile() == "" }

// NewRegistry creates a registry for SQLite databases in the directory specified by SQLite URI.
func NewRegistry(u string, batchSize int, l *slog.Logger, sp *state.Provider) (*Registry, error) {
	p, initDBs, err := pool.New(u, l, sp)
	if err != nil {
		return nil, err
	}

	r := &Registry{
		p:         p,
		l:         l,
		BatchSize: batchSize,
		colls:     map[string]map[string]*Collection{},
		usage:     make(map[string]*indexUsage),
	}

	p.ConfigureDatabases(r.configureDeployment)
	for name, db := range initDBs {
		if err = r.initCollections(context.Background(), name, db); err != nil {
			r.Close()
			return nil, lazyerrors.Error(err)
		}
	}
	if err = r.upgradeStorage(context.Background(), initDBs); err != nil {
		r.Close()
		return nil, lazyerrors.Error(err)
	}

	if err = r.upgradeIndexFormats(context.Background(), initDBs); err != nil {
		r.Close()
		return nil, lazyerrors.Error(err)
	}

	return r, nil
}

// Close closes the registry.
func (r *Registry) Close() {
	r.p.Close()
	if r.deployment != nil {
		_ = r.deployment.Close()
	}
}

// Logger returns the backend logger for bounded operational diagnostics.
// Callers must never attach document values or credentials to it.
func (r *Registry) Logger() *slog.Logger {
	return r.l
}

// initCollections loads collections metadata from the database during initialization.
func (r *Registry) initCollections(ctx context.Context, dbName string, db *fsql.DB) error {
	rows, err := db.QueryContext(ctx, fmt.Sprintf("SELECT name, table_name, settings FROM %q", metadataTableName))
	if err != nil {
		return lazyerrors.Error(err)
	}
	defer rows.Close()

	colls := map[string]*Collection{}

	for rows.Next() {
		var c Collection
		if err = rows.Scan(&c.Name, &c.TableName, &c.Settings); err != nil {
			return lazyerrors.Error(err)
		}

		colls[c.Name] = &c
	}

	if err = rows.Err(); err != nil {
		return lazyerrors.Error(err)
	}
	if err = rows.Close(); err != nil {
		return lazyerrors.Error(err)
	}

	if err := db.InTransaction(ctx, func(tx *fsql.Tx) error {
		id, err := databaseJournalID(ctx, tx)
		if err != nil {
			return err
		}
		for _, c := range colls {
			if err := refreshLegacyChangeTriggers(ctx, tx, c.TableName, c.Settings.changeJournalID(), false); err != nil {
				return err
			}
			if id != "" {
				if err := refreshLegacyChangeTriggers(ctx, tx, c.TableName, id, true); err != nil {
					return err
				}
			}
		}
		return nil
	}); err != nil {
		return lazyerrors.Error(err)
	}

	for _, c := range colls {
		r.registerIndexUsage(c.Settings.UUID)
	}
	r.colls[dbName] = colls

	return nil
}

// discoverCollections adds newly committed registrations from an external
// SQLite connection. Existing cached metadata continues to be owned by the
// registry. The caller holds the write lock.
func (r *Registry) discoverCollections(ctx context.Context, dbName string, db *fsql.DB, name string) error {
	discovered, err := readCollectionCatalog(ctx, db, name)
	if err != nil {
		return err
	}
	if r.colls[dbName] == nil {
		r.colls[dbName] = map[string]*Collection{}
	}
	// Profile writers on another server may still have the previous UUID
	// and cap cached. Retire that registration before publishing its replacement.
	if name == "" || name == backends.ProfileCollectionName {
		old := r.colls[dbName][backends.ProfileCollectionName]
		next := discovered[backends.ProfileCollectionName]
		if old != nil && (next == nil || old.Settings.UUID != next.Settings.UUID) {
			r.resetIndexUsage(old.Settings.UUID, nil)
			delete(r.colls[dbName], backends.ProfileCollectionName)
		}
	}
	for name, c := range discovered {
		cached := r.colls[dbName][name]
		if cached == nil || c.TimeSeries() || cached.TimeSeries() || cached.Settings.Validation != c.Settings.Validation {
			r.registerIndexUsage(c.Settings.UUID)
			r.colls[dbName][name] = c
		}
	}
	return nil
}

// readCollectionCatalog also serves transaction-local DDL. Never publish
// uncommitted registrations in the shared collection cache.
func readCollectionCatalog(ctx context.Context, db *fsql.DB, name string) (map[string]*Collection, error) {
	query := fmt.Sprintf(`SELECT m.name, m.table_name, m.settings FROM %q m
		JOIN sqlite_schema s ON s.type = 'table' AND s.name = m.table_name`, metadataTableName)
	var args []any
	if name != "" {
		query += " WHERE m.name = ?"
		args = append(args, name)
	}
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}
	defer rows.Close()
	discovered := map[string]*Collection{}
	for rows.Next() {
		c := new(Collection)
		if err = rows.Scan(&c.Name, &c.TableName, &c.Settings); err != nil {
			return nil, lazyerrors.Error(err)
		}
		discovered[c.Name] = c
	}
	if err = rows.Err(); err != nil {
		return nil, lazyerrors.Error(err)
	}
	return discovered, nil
}

type indexUpgradeProgress struct {
	Phase      string    `json:"phase"`
	Database   string    `json:"database,omitempty"`
	Collection string    `json:"collection,omitempty"`
	Index      string    `json:"index,omitempty"`
	Step       int       `json:"step"`
	Total      int       `json:"total"`
	StartedAt  time.Time `json:"startedAt"`
	UpdatedAt  time.Time `json:"updatedAt"`
}

func (r *Registry) writeIndexUpgradeProgress(progress indexUpgradeProgress) {
	path := os.Getenv("FERRETDB_INDEX_MIGRATION_STATUS_FILE")
	if path == "" {
		return
	}
	progress.UpdatedAt = time.Now()
	b, err := json.Marshal(progress)
	if err != nil {
		return
	}
	if err = os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	tmp := path + ".tmp"
	if err = os.WriteFile(tmp, append(b, '\n'), 0o600); err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		r.l.Warn("Failed to write index migration progress", slog.Any("error", err))
	}
}

func (r *Registry) upgradeIndexFormats(ctx context.Context, dbs map[string]*fsql.DB) error {
	total := 0
	for dbName, colls := range r.colls {
		if dbs[dbName] == nil {
			continue
		}
		for _, c := range colls {
			for _, index := range c.Settings.Indexes {
				if needsIndexRebuild(c.Settings.IndexFormat, index) || !c.TimeSeries() && legacySecondaryUnique(index) {
					total++
				}
			}
		}
	}
	progress := &indexUpgradeProgress{Phase: "running", Total: total, StartedAt: time.Now()}
	r.writeIndexUpgradeProgress(*progress)

	dbNames := maps.Keys(r.colls)
	slices.Sort(dbNames)
	for _, dbName := range dbNames {
		if dbs[dbName] == nil {
			continue
		}
		collNames := maps.Keys(r.colls[dbName])
		slices.Sort(collNames)
		for _, collName := range collNames {
			if err := r.upgradeIndexFormat(ctx, dbName, dbs[dbName], r.colls[dbName][collName], progress); err != nil {
				progress.Phase = "error"
				r.writeIndexUpgradeProgress(*progress)
				return lazyerrors.Error(err)
			}
		}
	}
	progress.Phase = "complete"
	progress.Database, progress.Collection, progress.Index = "", "", ""
	r.writeIndexUpgradeProgress(*progress)
	return nil
}

// upgradeIndexFormat rebuilds eligible indexes once so distinct can obtain a
// value and its BSON schema from the index alone. The schema is appended after
// the logical key, retaining the original value prefix for ordinary lookups.
func (r *Registry) upgradeIndexFormat(
	ctx context.Context,
	dbName string,
	db *fsql.DB,
	c *Collection,
	progress *indexUpgradeProgress,
) error {
	if c.Settings.IndexFormat >= CurrentIndexFormat && !slices.ContainsFunc(c.Settings.Indexes, func(index IndexInfo) bool {
		return staleCollationKeys(index) || !c.TimeSeries() && legacySecondaryUnique(index)
	}) {
		return nil
	}

	r.l.InfoContext(ctx, "Upgrading SQLite index formats",
		slog.String("collection", c.Name),
	)

	// Older catalogs discarded sparse. Only the caller knows which default
	// ascending indexes were declared sparse. Never infer this from duplicates.
	var sparseFields map[string][]string
	if raw := os.Getenv("FERRETDB_SQLITE_LEGACY_SPARSE_UNIQUE"); raw != "" {
		if err := json.Unmarshal([]byte(raw), &sparseFields); err != nil {
			return fmt.Errorf("invalid FERRETDB_SQLITE_LEGACY_SPARSE_UNIQUE: %w", err)
		}
	}

	// Publish the new catalog only after all replacement constraints commit.
	updated := c.deepCopy()
	err := db.InTransaction(ctx, func(tx *fsql.Tx) error {
		if c.Settings.IndexFormat >= CurrentIndexFormat {
			// Another opener may have completed the rebuild while we waited.
			if err := readIndexSettings(ctx, tx, updated); err != nil {
				return err
			}
		}
		// Format 3: the multikey side tables, built from the existing documents.
		// A collection already at format 2 gets only this step: its covering
		// indexes are not rebuilt again.
		if c.Settings.IndexFormat < multikeyIndexFormat {
			if err := ensureMultikey(ctx, tx, c.TableName, c.Settings.Indexes); err != nil {
				return lazyerrors.Error(err)
			}
		}

		for i, index := range updated.Settings.Indexes {
			historyFormat := geoHistoryFormat
			if len(index.PartialFilterExpression) != 0 {
				historyFormat = partialGeoHistoryFormat
			}
			if c.Settings.IndexFormat < historyFormat {
				if err := createGeoHistory(ctx, tx, c.TableName, index); err != nil {
					return err
				}
			}
			if c.Settings.IndexFormat < compoundIndexChecksFormat {
				// Existing invalid rows remain visible so they can be repaired.
				if err := ensureBtreeIndexChecks(ctx, tx, c.TableName, index, false); err != nil {
					return err
				}
			}
			migrate := !updated.TimeSeries() && legacySecondaryUnique(index)
			if !migrate && !needsIndexRebuild(c.Settings.IndexFormat, index) {
				continue
			}
			progress.Database = dbName
			progress.Collection = c.Name
			progress.Index = index.Name
			r.writeIndexUpgradeProgress(*progress)

			if migrate {
				build := prepareUniqueKeys
				if restoreLegacySparse(index, sparseFields[dbName+"."+c.Name]) {
					index.Sparse = true
					build = createUniqueSparseKeys
				} else {
					index.ConvertedUnique = true
				}
				if err := build(ctx, tx, c.TableName, index); err != nil {
					return fmt.Errorf("upgrading unique index %q on %s.%s: %w", index.Name, dbName, c.Name, err)
				}
				updated.Settings.Indexes[i] = index
			}
			if staleCollationKeys(index) {
				if index.PrepareUnique || index.ConvertedUnique {
					if err := dropUniqueSparseKeys(ctx, tx, c.TableName, []IndexInfo{index}); err != nil {
						return err
					}
					if err := prepareUniqueKeys(ctx, tx, c.TableName, index); err != nil {
						return fmt.Errorf("rebuilding collated index %q on %s.%s: %w", index.Name, dbName, c.Name, err)
					}
				}
				updated.Settings.Indexes[i].CollationKeyVersion = pool.CollationKeyVersion
			}
			name := c.TableName + "_" + index.Name
			if _, err := tx.ExecContext(ctx, "DROP INDEX IF EXISTS "+journalIdentifier(name)); err != nil {
				return lazyerrors.Error(err)
			}
			if _, err := tx.ExecContext(ctx, indexCreateSQL(c.TableName, index)); err != nil {
				return lazyerrors.Error(err)
			}
			progress.Step++
			r.writeIndexUpgradeProgress(*progress)
		}

		updated.Settings.IndexFormat = max(updated.Settings.IndexFormat, CurrentIndexFormat)
		q := fmt.Sprintf("UPDATE %q SET settings = ? WHERE table_name = ?", metadataTableName)
		if _, err := tx.ExecContext(ctx, q, updated.Settings, c.TableName); err != nil {
			return lazyerrors.Error(err)
		}
		return nil
	})

	if err != nil {
		return lazyerrors.Error(err)
	}
	c.Settings = updated.Settings
	return nil
}

// Legacy binary-only indexes have no locale keys to migrate. Partial
// expression indexes also depend on collation even without uniqueness.
func staleCollationKeys(index IndexInfo) bool {
	return len(index.Collation) != 0 && index.CollationKeyVersion != pool.CollationKeyVersion &&
		(index.PrepareUnique || index.ConvertedUnique || !index.Unique && PartialBTreePredicate(index) != "")
}

func ordinarySecondary(index IndexInfo) bool {
	return !index.Sparse && index.Name != backends.DefaultIndexName &&
		!slices.ContainsFunc(index.Key, func(k IndexKeyPair) bool { return k.Text || k.Plane2D || k.Sphere2D || k.Hashed })
}

// Exclude indexes with existing key tables or specialized predicates.
func legacySecondaryUnique(index IndexInfo) bool {
	return index.Unique && !index.PrepareUnique && !index.ConvertedUnique &&
		len(index.Collation) == 0 && len(index.PartialFilterExpression) == 0 && ordinarySecondary(index)
}

// Only called for legacySecondaryUnique indexes. Require the exact default
// single-field definition so customized constraints keep their semantics.
func restoreLegacySparse(index IndexInfo, fields []string) bool {
	if len(index.Key) != 1 || index.Hidden || index.ExpireAfterSeconds != nil {
		return false
	}
	field := index.Key[0].Field
	return index.Key[0] == (IndexKeyPair{Field: field}) && index.Name == field+"_1" && slices.Contains(fields, field)
}

func needsIndexRebuild(format int, index IndexInfo) bool {
	return staleCollationKeys(index) || format < coveringIndexFormat && coveringDistinctIndex(index) ||
		format < wildcardTextIndexFormat && slices.ContainsFunc(index.Key, func(key IndexKeyPair) bool {
			return key.Text && key.Field == "$**"
		})
}

func coveringDistinctIndex(index IndexInfo) bool {
	if index.Unique || len(index.Key) == 0 {
		return false
	}
	for _, key := range index.Key {
		if key.Text || key.Hashed || key.DateScalar || strings.Contains(key.Field, ".") {
			return false
		}
	}
	return true
}

// HashedKeyExpr builds the same SQLite expression for indexes and lookups.
func HashedKeyExpr(field string, keys []IndexKeyPair) string {
	quote := func(field string) string { return "'" + strings.ReplaceAll(field, "'", "''") + "'" }
	args := []string{"json(" + DefaultColumn + ")", quote(field)}
	for _, key := range keys {
		if !key.Hashed {
			args = append(args, quote(key.Field))
		}
	}
	return pool.HashedKeyFunction + "(" + strings.Join(args, ", ") + ")"
}

// SparsePredicate returns the partial index predicate for both DDL and hinted scans.
func SparsePredicate(index IndexInfo) string {
	if !index.Sparse {
		return ""
	}
	return indexKeyExpression(pool.SparseKeyFunction, DefaultColumn, index.Key, nil)
}

func indexKeyExpression(function, column string, keys []IndexKeyPair, collation []byte) string {
	var args []string
	if len(collation) != 0 {
		args = append(args, LabelLiteral(string(collation)))
	}
	args = append(args, "json("+column+")")
	for _, key := range keys {
		args = append(args, "'"+strings.ReplaceAll(key.Field, "'", "''")+"'")
	}
	return function + "(" + strings.Join(args, ", ") + ")"
}

// PartialBTreePredicate must be identical in CREATE INDEX and INDEXED BY scans.
// Older databases can still have a full physical index, so always filter reads.
func PartialBTreePredicate(index IndexInfo) string {
	if len(index.PartialFilterExpression) == 0 || index.TimeSeriesTTL || index.TextOptions != nil {
		return ""
	}
	for _, key := range index.Key {
		if key.Hashed || key.Plane2D || key.Sphere2D || key.Text {
			return ""
		}
	}
	return partialIndexExpression(DefaultColumn, index) + " = 1"
}

func partialIndexExpression(value string, index IndexInfo) string {
	args := "json(" + value + "), " + LabelLiteral(string(index.PartialFilterExpression))
	if len(index.Collation) != 0 {
		return pool.CollatedPartialIndexFilter + "(" + args + ", " + LabelLiteral(string(index.Collation)) + ")"
	}
	return pool.PartialIndexFilter + "(" + args + ")"
}

func indexCreateSQL(table string, index IndexInfo) string {
	q := "CREATE "
	if index.Unique && !index.Sparse && !index.ConvertedUnique {
		q += "UNIQUE "
	}
	q += "INDEX IF NOT EXISTS %s ON %s (%s)"

	columns := make([]string, len(index.Key))
	for i, key := range index.Key {
		if key.Hashed {
			columns[i] = HashedKeyExpr(key.Field, index.Key)
			continue
		}
		if key.Text && key.Field == "$**" {
			// The catalog represents the wildcard. The matcher scans string
			// values from the document, so there is no JSON path to index.
			columns[i] = "(NULL)"
			continue
		}
		fields := strings.Split(key.Field, ".")
		for j, f := range fields {
			fields[j] = JSONLabel(f)
		}

		accessor := "->"
		if key.DateScalar {
			accessor = "->>"
		}
		columns[i] = DefaultColumn + accessor + strings.Join(fields, "->")
		if key.Descending {
			columns[i] += " DESC"
		}
	}
	if coveringDistinctIndex(index) {
		for _, key := range index.Key {
			columns = append(columns, SchemaPathExpr(key.Field))
		}
	}

	statement := fmt.Sprintf(q, journalIdentifier(table+"_"+index.Name), journalIdentifier(table), strings.Join(columns, ", "))
	if index.TimeSeriesTTL {
		statement += " WHERE " + timeSeriesTTLPredicate(index.PartialFilterExpression)
	} else if partial := PartialBTreePredicate(index); partial != "" {
		statement += " WHERE " + partial
	} else if sparse := SparsePredicate(index); sparse != "" {
		statement += " WHERE " + sparse
	}
	return statement
}

// CommitDatabases includes retired files that are hidden from listDatabases.
// An incomplete scan cannot establish the latest transaction number.
func (r *Registry) CommitDatabases(ctx context.Context) ([]*fsql.DB, error) {
	names, err := r.p.CommitFiles()
	if err != nil {
		return nil, err
	}
	dbs := make([]*fsql.DB, 0, len(names))
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		db := r.DatabaseGetExisting(ctx, name)
		if db == nil {
			return nil, fmt.Errorf("cannot verify SQLite transaction history for database %q", name)
		}
		dbs = append(dbs, db)
	}
	return dbs, nil
}

// DatabaseList returns a sorted list of existing databases.
func (r *Registry) DatabaseList(ctx context.Context) []string {
	for _, name := range r.p.FileNames() {
		r.DatabaseGetExisting(ctx, name)
	}
	names := r.p.List(ctx)
	return slices.DeleteFunc(names, func(name string) bool {
		db := r.p.GetExisting(ctx, name)
		if db == nil {
			return false
		}
		var dropped bool
		err := db.QueryRowContext(ctx, sqliteTableExists, droppedDatabase).Scan(&dropped)
		return err == nil && dropped
	})
}

// EmptyTransaction pins the absence of a database without opening a file.
// It does not advertise transactional DDL. Writes cannot create a database.
type EmptyTransaction struct{}
type emptyTransactionKey struct{}

func (EmptyTransaction) Context(ctx context.Context) context.Context {
	return context.WithValue(ctx, emptyTransactionKey{}, true)
}
func (EmptyTransaction) Commit() error   { return nil }
func (EmptyTransaction) Rollback() error { return nil }

// DatabaseGetExisting returns a connection to existing database or nil if it doesn't exist.
func (r *Registry) DatabaseGetExisting(ctx context.Context, dbName string) *fsql.DB {
	if ctx.Value(emptyTransactionKey{}) == true {
		return nil
	}
	if db := r.p.GetExisting(ctx, dbName); db != nil {
		return db
	}
	return r.p.Discover(ctx, dbName, func(db *fsql.DB) bool {
		var kind string
		return db.QueryRowContext(ctx, "SELECT type FROM sqlite_schema WHERE name = ?", metadataTableName).Scan(&kind) == nil &&
			kind == "table"
	})
}

// DatabaseGetOrCreate returns a connection to existing database or newly created database.
func (r *Registry) DatabaseGetOrCreate(ctx context.Context, dbName string) (*fsql.DB, error) {
	r.rw.Lock()
	defer r.rw.Unlock()

	return r.databaseGetOrCreate(ctx, dbName)
}

// databaseGetOrCreate returns a connection to existing database or newly created database.
//
// It does not hold the lock.
func (r *Registry) databaseGetOrCreate(ctx context.Context, dbName string) (*fsql.DB, error) {
	if ctx.Value(emptyTransactionKey{}) == true {
		return nil, backends.ErrTransactionsUnsupported
	}
	if db := r.DatabaseGetExisting(ctx, dbName); db != nil {
		return db, nil
	}
	return r.openDatabase(ctx, dbName, false)
}

// PrepareTransactionDatabase reserves an invisible catalog for an empty snapshot.
func (r *Registry) PrepareTransactionDatabase(ctx context.Context, dbName string) (*fsql.DB, error) {
	r.rw.Lock()
	defer r.rw.Unlock()
	return r.openDatabase(ctx, dbName, true)
}

func (r *Registry) openDatabase(ctx context.Context, dbName string, hidden bool) (*fsql.DB, error) {
	q := fmt.Sprintf(
		"CREATE TABLE %q ("+
			"name TEXT NOT NULL UNIQUE CHECK(name != ''), "+
			"table_name TEXT NOT NULL UNIQUE CHECK(table_name != ''), "+
			"settings TEXT NOT NULL CHECK(settings != '')"+
			") STRICT",
		metadataTableName,
	)
	db, created, err := r.p.GetOrCreate(ctx, dbName, func(db *fsql.DB) error {
		return db.InTransaction(ctx, func(tx *fsql.Tx) error {
			var registered, occupied bool
			if queryErr := tx.QueryRowContext(ctx, `SELECT EXISTS (
			SELECT 1 FROM sqlite_schema WHERE type = 'table' AND name = ?
		), EXISTS (SELECT 1 FROM sqlite_schema)`, metadataTableName).Scan(&registered, &occupied); queryErr != nil {
				return queryErr
			}
			if registered {
				if hidden {
					return backends.ErrTransactionsUnsupported
				}
				return nil
			}
			if occupied {
				return fmt.Errorf("SQLite database %q is not a registered database", dbName)
			}
			_, createErr := tx.ExecContext(ctx, q)
			if createErr == nil && hidden {
				_, createErr = tx.ExecContext(ctx, "CREATE TABLE "+droppedDatabase+" (marker INTEGER) STRICT")
			}
			return createErr
		})
	})
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	if hidden && !created {
		return nil, backends.ErrTransactionsUnsupported
	}
	return db, nil
}

// DatabaseDrop drops the database.
//
// Returned boolean value indicates whether the database was dropped.
func (r *Registry) DatabaseDrop(ctx context.Context, dbName string) (bool, error) {
	r.rw.Lock()
	defer r.rw.Unlock()

	db := r.DatabaseGetExisting(ctx, dbName)
	if db == nil {
		return false, nil
	}
	var retained, dropped bool
	err := db.InTransaction(ctx, func(tx *fsql.Tx) error {
		q := "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name IN (?, ?, ?) AND type = 'table'), " +
			"EXISTS(SELECT 1 FROM sqlite_schema WHERE name = ? AND type = 'table')"
		if err := tx.QueryRowContext(ctx, q, databaseJournalState, retiredCollectionJournals, CommitTable, droppedDatabase).Scan(&retained, &dropped); err != nil {
			return err
		}
		if !retained || dropped {
			return nil
		}
		var hasCollections bool
		q = fmt.Sprintf("SELECT EXISTS(SELECT 1 FROM %q)", metadataTableName)
		if err := tx.QueryRowContext(ctx, q).Scan(&hasCollections); err != nil {
			return err
		}
		if !hasCollections {
			dropped = true
			return nil
		}
		return dropDatabaseWithHistory(ctx, tx, dbName)
	})
	if err != nil || dropped {
		return false, err
	}
	for _, c := range r.colls[dbName] {
		r.resetIndexUsage(c.Settings.UUID, nil)
	}
	delete(r.colls, dbName)
	if retained {
		return true, nil
	}
	return r.p.Drop(ctx, dbName), nil
}

// CollectionList returns a sorted copy of collections in the database.
//
// If database does not exist, no error is returned.
func (r *Registry) CollectionList(ctx context.Context, dbName string) ([]*Collection, error) {
	// The connection is taken while holding the lock: DatabaseDrop closes it
	// under the same lock, so one fetched before would be closed underneath
	// discoverCollections ("sql: database is closed").
	r.rw.Lock()
	defer r.rw.Unlock()

	db := r.DatabaseGetExisting(ctx, dbName)
	if db == nil {
		return nil, nil
	}

	var colls map[string]*Collection
	if fsql.HasTransaction(ctx) {
		var err error
		colls, err = readCollectionCatalog(ctx, db, "")
		if err != nil {
			return nil, err
		}
	} else {
		if err := r.discoverCollections(ctx, dbName, db, ""); err != nil {
			return nil, err
		}
		colls = r.colls[dbName]
	}
	res := make([]*Collection, 0, len(colls))
	for _, c := range colls {
		res = append(res, c.deepCopy())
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
	TimeSeries         backends.TimeSeriesOptions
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
func (r *Registry) CollectionCreate(ctx context.Context, params *CollectionCreateParams) (bool, error) {
	r.rw.Lock()
	defer r.rw.Unlock()

	return r.collectionCreate(ctx, params)
}

// collectionCreate creates a collection in the database.
// Database will be created automatically if needed.
//
// Returned boolean value indicates whether the collection was created.
// If collection already exists, (false, nil) is returned.
//
// It does not hold the lock.
func (r *Registry) collectionCreate(ctx context.Context, params *CollectionCreateParams) (bool, error) {
	dbName, collectionName := params.DBName, params.Name

	transactional := fsql.HasTransaction(ctx)
	var db *fsql.DB
	var err error
	if transactional {
		db = r.DatabaseGetExisting(ctx, dbName)
		if db == nil || !db.OwnsTransaction(ctx) || params.Capped() || params.TimeSeries != (backends.TimeSeriesOptions{}) {
			return false, backends.ErrTransactionsUnsupported
		}
	} else {
		db, err = r.databaseGetOrCreate(ctx, dbName)
		if err != nil {
			return false, lazyerrors.Error(err)
		}
	}
	var colls map[string]*Collection
	if transactional {
		colls, err = readCollectionCatalog(ctx, db, "")
		if err != nil {
			return false, err
		}
	} else {
		if r.colls[dbName][collectionName] != nil {
			return false, nil
		}
		if err = r.discoverCollections(ctx, dbName, db, ""); err != nil {
			return false, err
		}
		colls = r.colls[dbName]
	}
	if colls[collectionName] != nil {
		return false, nil
	}

	if params.TimeSeries != (backends.TimeSeriesOptions{}) && colls["system.buckets."+collectionName] != nil {
		return false, handlererrors.NewCommandErrorMsg(handlererrors.ErrNamespaceExists, "time-series bucket namespace already exists")
	}

	if logical, ok := strings.CutPrefix(collectionName, "system.buckets."); ok {
		if collection := colls[logical]; collection != nil && collection.TimeSeries() {
			return false, handlererrors.NewCommandErrorMsg(handlererrors.ErrIllegalOperation, "time-series bucket namespaces are read-only")
		}
	}

	h := fnv.New32a()
	must.NotFail(h.Write([]byte(collectionName)))
	s := h.Sum32()

	var tableName string
	list := maps.Values(colls)

	for {
		tableName = fmt.Sprintf("%s_%08x", strings.ToLower(collectionName), s)
		if strings.HasPrefix(tableName, reservedTablePrefix) {
			tableName = "_" + tableName
		}

		if !slices.ContainsFunc(list, func(c *Collection) bool { return c.TableName == tableName }) {
			break
		}

		// table already exists, generate a new table name by incrementing the hash
		s++
	}

	// Adopt an existing physical table instead of failing on it.
	// The collision loop above only checks the IN-MEMORY metadata, and the table
	// name is a deterministic hash of the collection name, so a table can exist on
	// disk while its metadata row is absent — an ORPHAN left by an interrupted
	// migration or a crash. A plain "CREATE TABLE" then failed with
	// `table "<db>.<coll>_<hash>" already exists`, and because this runs from an
	// upsert (msg_update.go updateDocument -> CreateCollection) the error surfaced
	// as an unhandled rejection in the client's scheduler, which crash-looped the whole
	// server so its web port never stayed open. IF NOT EXISTS re-adopts the orphan
	// (same collection, same deterministic table) and the metadata INSERT below
	// re-registers it, so startup self-heals instead of crashing.
	timeSeries := params.TimeSeries != (backends.TimeSeriesOptions{})
	createTable := "CREATE TABLE "
	if !timeSeries && !transactional {
		createTable += "IF NOT EXISTS "
	}
	createTable += journalIdentifier(tableName) + " ("
	if params.Capped() || timeSeries {
		createTable += fmt.Sprintf("%s INTEGER PRIMARY KEY, ", RecordIDColumn)
	}

	// SQLite JSONB (storage.go). A STRICT BLOB column refuses text, so nothing
	// can write the old form into it.
	createTable += fmt.Sprintf("%s BLOB NOT NULL) STRICT", DefaultColumn)

	storage := StorageJSONB
	if !timeSeries {
		if _, err = db.ExecContext(ctx, createTable); err != nil {
			return false, lazyerrors.Error(err)
		}

		// An adopted orphan keeps the form its column has.
		if storage, err = tableStorage(ctx, db, tableName); err != nil {
			return false, lazyerrors.Error(err)
		}
	}

	var initialIndexes []IndexInfo
	switch {
	case !timeSeries:
		initialIndexes = []IndexInfo{{
			Name: backends.DefaultIndexName, Key: []IndexKeyPair{{Field: "_id"}}, Unique: true,
		}}
	case params.TimeSeries.HasMetaField:
		metaField, timeField := params.TimeSeries.MetaField, params.TimeSeries.TimeField
		initialIndexes = []IndexInfo{{
			Name: metaField + "_1_" + timeField + "_1",
			Key:  []IndexKeyPair{{Field: metaField}, {Field: timeField, DateScalar: true}},
		}}
	}
	settings := Settings{
		UUID:               uuid.NewString(),
		CappedSize:         params.CappedSize,
		CappedDocuments:    params.CappedDocuments,
		Validation:         params.Validation,
		ChangeStreamImages: params.ChangeStreamImages,
		TimeSeries:         params.TimeSeries,
		Indexes:            initialIndexes,
		IndexFormat:        CurrentIndexFormat,
		Storage:            storage,
	}
	q := fmt.Sprintf("INSERT INTO %q (name, table_name, settings) VALUES (?, ?, ?)", metadataTableName)
	if err = db.InTransaction(ctx, func(tx *fsql.Tx) error {
		if timeSeries {
			if _, err := tx.ExecContext(ctx, createTable); err != nil {
				return err
			}
			if params.TimeSeries.BucketRoundingSeconds == params.TimeSeries.BucketMaxSpanSeconds {
				if err := createTimeSeriesBucketIndex(ctx, tx, tableName, newTimeSeriesBucketKeys(params.TimeSeries)); err != nil {
					return err
				}
			}
			if err := EnsureTimeSeriesBucketAssignment(ctx, tx, tableName, params.TimeSeries); err != nil {
				return err
			}
		}
		id, err := takeCollectionJournal(ctx, tx, collectionName)
		if err != nil {
			return err
		}
		if id != "" {
			settings.UUID = id
		}
		for _, index := range initialIndexes {
			if _, err := tx.ExecContext(ctx, indexCreateSQL(tableName, index)); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, q, collectionName, tableName, &settings); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DROP TABLE IF EXISTS "+droppedDatabase); err != nil {
			return err
		}
		if id != "" {
			if err := installChangeTriggers(ctx, tx, tableName, id, changeJournalMaxEvents, changeJournalMaxBytes, false); err != nil {
				return err
			}
		}
		if err := installDatabaseJournalTriggers(ctx, tx, tableName); err != nil {
			return err
		}
		change := &lifecycleEvent{CollectionChange: backends.CollectionChange{
			Operation: "create", Name: collectionName, UUID: settings.UUID,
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
	}); err != nil {
		if transactional {
			return false, lazyerrors.Error(err)
		}
		// The conflicting registration may have committed after discovery.
		// Never drop a physical table that another connection may now own.
		if discoverErr := r.discoverCollections(ctx, dbName, db, collectionName); discoverErr == nil &&
			r.colls[dbName][collectionName] != nil {
			return false, nil
		}
		return false, lazyerrors.Error(err)
	}

	if transactional {
		return true, nil
	}
	if r.colls[dbName] == nil {
		r.colls[dbName] = map[string]*Collection{}
	}
	r.registerIndexUsage(settings.UUID)
	r.colls[dbName][collectionName] = &Collection{
		Name:      collectionName,
		TableName: tableName,
		Settings:  settings,
	}

	// The capped oplog (local.oplog.rs) is tailed with a {ts: {$gt: <last>}} cursor
	// — a Timestamp range that query.go pushes down as a numeric ->> comparison.
	// Add a matching expression index on exactly that value, so an idle tail
	// resumes with an index range scan instead of re-scanning the whole capped
	// collection on every awaitData poll. Internal optimization (not a
	// client-visible index) and best-effort: on failure the tail still works via a
	// scan, so it never blocks collection creation. The expression must match
	// query.go's range expression byte-for-byte for SQLite to use the index.
	if dbName == "local" && collectionName == "oplog.rs" {
		idxQ := fmt.Sprintf(
			`CREATE INDEX IF NOT EXISTS %q ON %q (%s->>"ts")`,
			tableName+"_ts", tableName, DefaultColumn,
		)
		if _, err = db.ExecContext(ctx, idxQ); err != nil {
			r.l.WarnContext(ctx, "Failed to create oplog ts index", slog.Any("error", err))
		}
	}

	return true, nil
}

// ReadIndexCatalog reads indexes and validation rules from the same
// catalog row. A different process may have changed either since discovery.
// The query uses a bound transaction when present and never publishes
// transaction-private settings to the shared cache.
func (r *Registry) ReadIndexCatalog(ctx context.Context, dbName, name string) (*Collection, error) {
	if ctx.Value(emptyTransactionKey{}) == true {
		return nil, nil
	}
	r.rw.RLock()
	defer r.rw.RUnlock()
	db := r.DatabaseGetExisting(ctx, dbName)
	if db == nil {
		return nil, nil
	}
	colls, err := readCollectionCatalog(ctx, db, name)
	return colls[name], err
}

// CollectionGet returns a copy of collection metadata, or nil for an absent
// database or collection. Discovery errors are returned separately.
func (r *Registry) CollectionGet(ctx context.Context, dbName, collectionName string) (*Collection, error) {
	if ctx.Value(emptyTransactionKey{}) == true {
		return nil, nil
	}
	if fsql.HasTransaction(ctx) {
		return r.ReadIndexCatalog(ctx, dbName, collectionName)
	}
	r.rw.RLock()
	c := r.collectionGet(dbName, collectionName)
	r.rw.RUnlock()
	if c != nil {
		return c, nil
	}

	r.rw.Lock()
	defer r.rw.Unlock()
	return r.lookupCollection(ctx, dbName, collectionName)
}

// lookupCollection may add a registration to the cache. The caller holds the write lock.
func (r *Registry) lookupCollection(ctx context.Context, dbName, collectionName string) (*Collection, error) {
	if c := r.collectionGet(dbName, collectionName); c != nil {
		return c, nil
	}
	db := r.DatabaseGetExisting(ctx, dbName)
	if db == nil {
		return nil, nil
	}
	if err := r.discoverCollections(ctx, dbName, db, collectionName); err != nil {
		return nil, err
	}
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

// SearchIndexOwnerExists checks the collection incarnation in the catalog
// write transaction, so dropping a collection cannot leave a late index record.
func SearchIndexOwnerExists(ctx context.Context, tx *fsql.Tx, owner string) (bool, error) {
	q := fmt.Sprintf("SELECT EXISTS(SELECT 1 FROM %q WHERE settings->>'uuid' = ?)", metadataTableName)
	var exists bool
	err := tx.QueryRowContext(ctx, q, owner).Scan(&exists)
	return exists, err
}

// CollectionDrop drops a collection in the database.
//
// Returned boolean value indicates whether the collection was dropped.
// If database or collection did not exist, (false, nil) is returned.
func (r *Registry) CollectionDrop(ctx context.Context, dbName, collectionName string) (bool, error) {
	r.rw.Lock()
	defer r.rw.Unlock()

	return r.collectionDrop(ctx, dbName, collectionName)
}

// collectionDrop drops a collection in the database.
//
// Returned boolean value indicates whether the collection was dropped.
// If database or collection did not exist, (false, nil) is returned.
//
// It does not hold the lock.
func (r *Registry) collectionDrop(ctx context.Context, dbName, collectionName string) (bool, error) {
	db := r.DatabaseGetExisting(ctx, dbName)
	if db == nil {
		return false, nil
	}

	c, err := r.lookupCollection(ctx, dbName, collectionName)
	if err != nil {
		return false, err
	}
	if c == nil {
		return false, nil
	}

	catalog, err := r.lookupCollection(ctx, dbName, backends.SearchIndexCatalogName)
	if err != nil {
		return false, err
	}

	if err := db.InTransaction(ctx, func(tx *fsql.Tx) error {
		return dropCollectionInTransaction(ctx, tx, dbName, c, catalog, nil)
	}); err != nil {
		return false, lazyerrors.Error(err)
	}

	r.resetIndexUsage(c.Settings.UUID, nil)
	delete(r.colls[dbName], collectionName)

	return true, nil
}

func dropCollectionInTransaction(ctx context.Context, tx *fsql.Tx, dbName string, c, catalog *Collection, replacement *lifecycleEvent) error {
	if err := readIndexSettings(ctx, tx, c); err != nil {
		return err
	}
	q := fmt.Sprintf("DELETE FROM %q WHERE name = ?", metadataTableName)
	if _, err := tx.ExecContext(ctx, q, c.Name); err != nil {
		return err
	}
	for _, index := range c.Settings.Indexes {
		if err := dropGeoHistory(ctx, tx, c.TableName, index); err != nil {
			return err
		}
	}
	q = fmt.Sprintf("DROP TABLE %s", journalIdentifier(c.TableName))
	if _, err := tx.ExecContext(ctx, q); err != nil {
		return err
	}
	if c.TimeSeries() {
		if _, err := tx.ExecContext(ctx, "DROP TABLE IF EXISTS "+timeSeriesBucketCatalog(c.TableName)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DROP TABLE IF EXISTS "+timeSeriesBucketCounters(c.TableName)); err != nil {
			return err
		}
	}
	if catalog != nil && c.Name != backends.SearchIndexCatalogName {
		q = fmt.Sprintf("DELETE FROM %s WHERE %s->>'owner' = ?", journalIdentifier(catalog.TableName), DefaultColumn)
		if _, err := tx.ExecContext(ctx, q, c.Settings.UUID); err != nil {
			return err
		}
	}
	change := &lifecycleEvent{CollectionChange: backends.CollectionChange{Operation: "drop", Name: c.Name, UUID: c.Settings.UUID}}
	if replacement != nil {
		change = replacement
	}
	if _, err := retireCollectionJournal(ctx, tx, dbName, c, change); err != nil {
		return err
	}
	if replacement == nil {
		if err := recordCollectionChange(ctx, tx, dbName, change); err != nil {
			return err
		}
	}
	if err := dropUniqueSparseKeys(ctx, tx, c.TableName, c.Settings.Indexes); err != nil {
		return err
	}
	return dropUnusedMultikey(ctx, tx, c.TableName, c.Settings.Indexes, nil)
}

// CollectionRename renames a collection in the database.
//
// The collection name is updated, but original table name is kept.
//
// Returned boolean value indicates whether the collection was renamed.
// If database or collection did not exist, (false, nil) is returned.
func (r *Registry) CollectionRename(ctx context.Context, dbName string, params *backends.RenameCollectionParams) (bool, error) {
	oldCollectionName, newCollectionName := params.OldName, params.NewName
	// As CollectionList: the connection is taken while holding the lock.
	r.rw.Lock()
	defer r.rw.Unlock()

	db := r.DatabaseGetExisting(ctx, dbName)
	if db == nil {
		return false, nil
	}

	c, err := r.lookupCollection(ctx, dbName, oldCollectionName)
	if err != nil {
		return false, err
	}
	if c != nil && c.TimeSeries() && !params.PublishTimeSeries {
		return false, handlererrors.NewCommandErrorMsg(handlererrors.ErrCommandNotSupportedOnView,
			fmt.Sprintf("cannot rename view: %s.%s", dbName, oldCollectionName))
	}

	oldBucket := strings.HasPrefix(oldCollectionName, "system.buckets.")
	newBucket := strings.HasPrefix(newCollectionName, "system.buckets.")
	if oldBucket != newBucket {
		return false, handlererrors.NewCommandErrorMsg(handlererrors.ErrIllegalOperation,
			fmt.Sprintf("cannot rename between a time-series bucket namespace and an ordinary namespace: %s.%s to %s.%s",
				dbName, oldCollectionName, dbName, newCollectionName))
	}
	if oldBucket {
		if err := r.rejectBucketRename(ctx, dbName, oldCollectionName); err != nil {
			return false, err
		}
	}
	if c == nil {
		return false, nil
	}
	if newBucket {
		if err := r.rejectBucketRename(ctx, dbName, newCollectionName); err != nil {
			return false, err
		}
	}
	target, err := r.lookupCollection(ctx, dbName, newCollectionName)
	if err != nil {
		return false, err
	}
	var catalog *Collection
	if target != nil {
		if !params.DropTarget {
			return false, backends.NewError(backends.ErrorCodeCollectionAlreadyExists, nil)
		}
		if target.TimeSeries() && !params.PublishTimeSeries {
			return false, handlererrors.NewCommandErrorMsg(handlererrors.ErrCommandNotSupportedOnView,
				fmt.Sprintf("cannot replace view: %s.%s", dbName, newCollectionName))
		}
		catalog, err = r.lookupCollection(ctx, dbName, backends.SearchIndexCatalogName)
		if err != nil {
			return false, err
		}
	}

	q := fmt.Sprintf(`UPDATE %q SET name = ?, settings = ? WHERE table_name = ?`, metadataTableName)
	if err := db.InTransaction(ctx, func(tx *fsql.Tx) error {
		if err := readIndexSettings(ctx, tx, c); err != nil {
			return err
		}
		if params.PublishTimeSeries {
			if !c.TimeSeries() || oldBucket || newBucket || params.DropTarget && params.ExpectedTarget == nil {
				return handlererrors.NewCommandErrorMsg(handlererrors.ErrIllegalOperation, "Invalid time-series output publication")
			}
			q := fmt.Sprintf("SELECT EXISTS (SELECT 1 FROM %q WHERE name = ?)", metadataTableName)
			var occupied bool
			if err := tx.QueryRowContext(ctx, q, "system.buckets."+newCollectionName).Scan(&occupied); err != nil {
				return err
			}
			if occupied {
				return handlererrors.NewCommandErrorMsg(handlererrors.ErrNamespaceExists, "time-series bucket namespace already exists")
			}
		}
		if expected := params.ExpectedTarget; expected != nil {
			if target == nil {
				return backends.ErrRenameTargetChanged
			}
			if err := readIndexSettings(ctx, tx, target); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return backends.ErrRenameTargetChanged
				}
				return err
			}
			settings := target.Settings
			indexes, err := settings.BackendIndexes()
			if err != nil {
				return err
			}
			info := backends.CollectionInfo{
				UUID: settings.UUID, CappedSize: settings.CappedSize,
				CappedDocuments: settings.CappedDocuments, Validation: settings.Validation,
				ChangeStreamImages: settings.ChangeStreamImages,
			}
			if target.TimeSeries() {
				info.TimeSeries = &settings.TimeSeries
			}
			if !expected.Matches(info, indexes) {
				return backends.ErrRenameTargetChanged
			}
			if params.PublishTimeSeries {
				staged := c.Settings.TimeSeries
				staged.ExpireAfterSeconds = settings.TimeSeries.ExpireAfterSeconds
				if info.TimeSeries == nil || staged != *info.TimeSeries {
					return backends.ErrRenameTargetChanged
				}
				c.Settings.TimeSeries = staged
			}
		}
		change := &lifecycleEvent{CollectionChange: backends.CollectionChange{Operation: "rename", Name: oldCollectionName, UUID: c.Settings.UUID, Target: newCollectionName}}
		if target != nil {
			change.DropTargetUUID = target.Settings.UUID
			if err := dropCollectionInTransaction(ctx, tx, dbName, target, catalog, change); err != nil {
				return err
			}
		}
		id, err := takeCollectionJournal(ctx, tx, newCollectionName)
		if err != nil {
			return err
		}
		if id != "" && target == nil {
			pending := &Collection{Name: newCollectionName, Settings: Settings{JournalID: id}}
			if _, err := retireCollectionJournal(ctx, tx, dbName, pending, change); err != nil {
				return err
			}
			id, err = takeCollectionJournal(ctx, tx, newCollectionName)
			if err != nil {
				return err
			}
		}
		retired, err := retireCollectionJournal(ctx, tx, dbName, c, change)
		if err != nil {
			return err
		}
		if retired {
			for _, operation := range []string{"insert", "update", "delete"} {
				trigger := journalIdentifier(backends.ReservedPrefix + "change_" + operation + "_" + c.Settings.changeJournalID())
				if _, err := tx.ExecContext(ctx, "DROP TRIGGER "+trigger); err != nil {
					return err
				}
			}
			c.Settings.JournalID = uuid.NewString()
		}
		if id != "" {
			c.Settings.JournalID = id
			if err := installChangeTriggers(ctx, tx, c.TableName, id, changeJournalMaxEvents, changeJournalMaxBytes, false); err != nil {
				return err
			}
		}

		if _, err := tx.ExecContext(ctx, q, newCollectionName, &c.Settings, c.TableName); err != nil {
			return err
		}
		return recordCollectionChange(ctx, tx, dbName, change)
	}); err != nil {
		return false, lazyerrors.Error(err)
	}

	if target != nil {
		r.resetIndexUsage(target.Settings.UUID, nil)
	}

	c.Name = newCollectionName
	r.colls[dbName][newCollectionName] = c
	delete(r.colls[dbName], oldCollectionName)

	return true, nil
}

// rejectBucketRename checks whether a namespace is derived from a logical collection.
// The caller holds the registry lock.
func (r *Registry) rejectBucketRename(ctx context.Context, dbName, name string) error {
	logical := strings.TrimPrefix(name, "system.buckets.")
	collection, err := r.lookupCollection(ctx, dbName, logical)
	if err != nil {
		return err
	}
	if collection != nil && collection.TimeSeries() {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrIllegalOperation,
			"time-series bucket namespaces are read-only")
	}
	return nil
}

// IndexesCreate creates indexes in the collection.
//
// Existing indexes with given names are ignored.
func (r *Registry) IndexesCreate(ctx context.Context, dbName, collectionName string, indexes []IndexInfo) error {
	r.rw.Lock()
	defer r.rw.Unlock()

	return r.indexesCreate(ctx, dbName, collectionName, indexes)
}

// indexesCreate creates indexes in the collection.
//
// Existing indexes with given names are ignored.
//
// It does not hold the lock.
func (r *Registry) indexesCreate(ctx context.Context, dbName, collectionName string, indexes []IndexInfo) error {
	_, err := r.collectionCreate(ctx, &CollectionCreateParams{DBName: dbName, Name: collectionName})
	if err != nil {
		return lazyerrors.Error(err)
	}

	db := r.DatabaseGetExisting(ctx, dbName)
	if db == nil {
		panic("database does not exist")
	}

	c := r.collectionGet(dbName, collectionName)
	if c == nil {
		panic("collection does not exist")
	}

	var added []IndexInfo
	if err := db.InTransaction(ctx, func(tx *fsql.Tx) error {
		if err := readIndexSettings(ctx, tx, c); err != nil {
			return err
		}
		existing := c.Settings.Indexes
		var multikey []IndexInfo
		for _, index := range indexes {
			if slices.ContainsFunc(c.Settings.Indexes, func(i IndexInfo) bool { return index.Name == i.Name }) {
				continue
			}
			if c.TimeSeries() {
				if err := prepareTimeSeriesIndex(c.Settings.TimeSeries, &index); err != nil {
					return err
				}
			}
			if err := createGeoHistory(ctx, tx, c.TableName, index); err != nil {
				return err
			}
			if err := ensureBtreeIndexChecks(ctx, tx, c.TableName, index, true); err != nil {
				return err
			}
			if !index.Unique && PartialBTreePredicate(index) != "" {
				if len(index.Collation) != 0 {
					if _, err := pool.IndexCollator(string(index.Collation)); err != nil {
						return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, err.Error())
					}
				}
				if err := validatePartialBTree(index); err != nil {
					return err
				}
			}
			// Enforce ordinary secondary uniqueness on BSON keys so
			// missing values and array elements participate in the constraint.
			if index.Unique && (ordinarySecondary(index) || len(index.PartialFilterExpression) != 0 || len(index.Collation) != 0) && !c.TimeSeries() {
				index.ConvertedUnique = true
				if err := prepareUniqueKeys(ctx, tx, c.TableName, index); err != nil {
					return err
				}
			}
			if _, err := tx.ExecContext(ctx, indexCreateSQL(c.TableName, index)); err != nil {
				if pool.IsUniqueConstraint(err) {
					return handlererrors.NewCommandErrorMsg(handlererrors.ErrDuplicateKeyInsert,
						fmt.Sprintf("E11000 duplicate key error while building index %s", index.Name))
				}
				return pool.MapIndexKeyError(err)
			}
			if index.Sparse && index.Unique && !index.ConvertedUnique {
				if err := createUniqueSparseKeys(ctx, tx, c.TableName, index); err != nil {
					return err
				}
			}
			if a, f, ok := MultikeyPath(index); ok && !slices.Contains(multikeyPaths(existing), [2]string{a, f}) {
				multikey = append(multikey, index)
			}
			if staleCollationKeys(index) {
				index.CollationKeyVersion = pool.CollationKeyVersion
			}
			added = append(added, index)
			c.Settings.Indexes = append(c.Settings.Indexes, index)
		}
		if err := ensureMultikey(ctx, tx, c.TableName, multikey); err != nil {
			return err
		}
		return finishIndexChange(ctx, tx, dbName, c, "createIndexes", added)
	}); err != nil {
		return lazyerrors.Error(err)
	}

	if len(added) != 0 {
		names := make([]string, len(added))
		for i, index := range added {
			names[i] = index.Name
		}
		r.indexUsageCreated(c.Settings.UUID, names)
	}
	r.colls[dbName][collectionName] = c

	return nil
}

// IndexesDrop removes given connection's indexes.
//
// Non-existing indexes are ignored.
//
// If database or collection does not exist, nil is returned.
func (r *Registry) IndexesDrop(ctx context.Context, dbName, collectionName string, indexNames []string) error {
	r.rw.Lock()
	defer r.rw.Unlock()

	return r.indexesDrop(ctx, dbName, collectionName, indexNames)
}

// indexesDrop removes given connection's indexes.
//
// Non-existing indexes are ignored.
//
// If database or collection does not exist, nil is returned.
//
// It does not hold the lock.
func (r *Registry) indexesDrop(ctx context.Context, dbName, collectionName string, indexNames []string) error {
	c, err := r.lookupCollection(ctx, dbName, collectionName)
	if err != nil {
		return err
	}
	if c == nil {
		return nil
	}

	db := r.DatabaseGetExisting(ctx, dbName)
	if db == nil {
		return nil
	}

	if err := db.InTransaction(ctx, func(tx *fsql.Tx) error {
		if err := readIndexSettings(ctx, tx, c); err != nil {
			return err
		}
		var dropped []IndexInfo
		for _, name := range indexNames {
			i := slices.IndexFunc(c.Settings.Indexes, func(i IndexInfo) bool { return name == i.Name })
			if i < 0 {
				continue
			}
			q := "DROP INDEX " + journalIdentifier(c.TableName+"_"+name)
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return err
			}
			if err := dropGeoHistory(ctx, tx, c.TableName, c.Settings.Indexes[i]); err != nil {
				return err
			}
			insert, update := numericIndexTriggerNames(c.TableName, name)
			for _, trigger := range []string{insert, update} {
				if _, err := tx.ExecContext(ctx, "DROP TRIGGER IF EXISTS "+trigger); err != nil {
					return err
				}
			}
			if err := dropUniqueSparseKeys(ctx, tx, c.TableName, []IndexInfo{c.Settings.Indexes[i]}); err != nil {
				return err
			}
			dropped = append(dropped, c.Settings.Indexes[i])
			c.Settings.Indexes = slices.Delete(c.Settings.Indexes, i, i+1)
		}
		if err := dropUnusedMultikey(ctx, tx, c.TableName, dropped, c.Settings.Indexes); err != nil {
			return err
		}
		return finishIndexChange(ctx, tx, dbName, c, "dropIndexes", dropped)
	}); err != nil {
		return lazyerrors.Error(err)
	}

	if len(indexNames) != 0 {
		r.resetIndexUsage(c.Settings.UUID, indexNames)
	}
	r.colls[dbName][collectionName] = c

	return nil
}

// withCollectionSettings reloads the committed options and holds the SQLite
// writer lock while a retention operation acts on that collection.
func (r *Registry) withCollectionSettings(
	ctx context.Context, dbName, name string, apply func(*fsql.Tx, *Collection) error,
) error {
	r.rw.Lock()
	defer r.rw.Unlock()

	db := r.DatabaseGetExisting(ctx, dbName)
	if db == nil {
		return backends.NewError(backends.ErrorCodeCollectionDoesNotExist, nil)
	}
	c := &Collection{Name: name}
	err := db.InTransaction(ctx, func(tx *fsql.Tx) error {
		q := fmt.Sprintf("SELECT table_name, settings FROM %q WHERE name = ?", metadataTableName)
		if err := tx.QueryRowContext(ctx, q, name).Scan(&c.TableName, &c.Settings); err != nil {
			return err
		}
		return apply(tx, c)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return backends.NewError(backends.ErrorCodeCollectionDoesNotExist, nil)
	}
	if err != nil {
		return err
	}
	if r.colls[dbName] == nil {
		r.colls[dbName] = map[string]*Collection{}
	}
	r.colls[dbName][name] = c
	return nil
}

// RecheckValidation reads the rule in the same SQLite snapshot as the write.
func (c *Collection) RecheckValidation(ctx context.Context, tx *fsql.Tx, check backends.ValidationRecheck, docs []*types.Document) error {
	if check == nil {
		return nil
	}
	current := *c
	if err := readIndexSettings(ctx, tx, &current); err != nil {
		return err
	}
	return check(ctx, current.Settings.Validation, docs)
}

// readIndexSettings reloads the committed metadata while holding the SQLite
// writer lock, so another process cannot leave index changes undiscovered.
func readIndexSettings(ctx context.Context, tx *fsql.Tx, c *Collection) error {
	q := fmt.Sprintf("SELECT settings FROM %q WHERE name = ? AND table_name = ?", metadataTableName)
	return tx.QueryRowContext(ctx, q, c.Name, c.TableName).Scan(&c.Settings)
}

func finishIndexChange(ctx context.Context, tx *fsql.Tx, dbName string, c *Collection, operation string, indexes []IndexInfo) error {
	if len(indexes) == 0 {
		return nil
	}
	q := fmt.Sprintf("UPDATE %q SET settings = ? WHERE table_name = ?", metadataTableName)
	if _, err := tx.ExecContext(ctx, q, &c.Settings, c.TableName); err != nil {
		return err
	}
	public := make([]backends.IndexInfo, 0, len(indexes))
	for _, index := range indexes {
		info, err := index.BackendInfo()
		if err != nil {
			return err
		}
		public = append(public, info)
	}
	return recordWatchedCollectionChanges(ctx, tx, dbName, c.Settings.changeJournalID(), backends.CollectionIndexChanges(operation, c.Name, c.Settings.UUID, public)...)
}

// recordWatchedCollectionChanges saves events for both collection and database watches.
func recordWatchedCollectionChanges(ctx context.Context, tx *fsql.Tx, dbName, journalID string, changes ...backends.CollectionChange) error {
	var recording bool
	if journalID != "" {
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name = ? AND type = 'table')",
			backends.ReservedPrefix+"changes_"+journalID).Scan(&recording); err != nil {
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

// LockCommit coordinates file-backed session commits across registries.
func (r *Registry) LockCommit(ctx context.Context) (func(), error) { return r.p.LockCommit(ctx) }
