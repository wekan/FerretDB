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

// Package sqlstore provides BSON document storage for relational databases.
package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"

	_ "github.com/microsoft/go-mssqldb"
	goora "github.com/sijms/go-ora/v2"
	"github.com/tursodatabase/libsql-client-go/libsql"
)

// Dialect identifies the SQL syntax used by the storage engine.
type Dialect uint8

const (
	Oracle Dialect = iota + 1
	SQLServer
	Firebird
	HANA
	Turso
	LibSQL
	TursoCloud
	DuckDB
)

// Open connects using the dialect's native driver and initializes storage.
func (d Dialect) Open(ctx context.Context, uri string) (*sql.DB, error) {
	var driver string
	switch d {
	case Oracle:
		driver = "oracle"
	case SQLServer:
		driver = "sqlserver"
	case Firebird:
		driver = "firebirdsql"
	case HANA:
		driver = "hdb"
	case Turso:
		driver = "turso"
	case LibSQL, TursoCloud:
		driver = "libsql"
	case DuckDB:
		driver = "duckdb"
	default:
		return nil, errors.New("unsupported SQL dialect")
	}

	var db *sql.DB
	var err error
	if driver == "libsql" {
		parsed, parseErr := url.Parse(uri)
		if parseErr != nil || parsed.Host == "" || parsed.User != nil {
			return nil, errors.New("expected a remote libSQL URL without credentials")
		}
		token := os.Getenv("FERRETDB_LIBSQL_AUTH_TOKEN")
		if d == TursoCloud {
			if parsed.Scheme != "libsql" && parsed.Scheme != "https" && parsed.Scheme != "wss" {
				return nil, errors.New("Turso Cloud requires a TLS URL")
			}
			token = os.Getenv("FERRETDB_TURSO_CLOUD_AUTH_TOKEN")
			if token == "" {
				return nil, errors.New("FERRETDB_TURSO_CLOUD_AUTH_TOKEN is required")
			}
		}
		var options []libsql.Option
		if token != "" {
			options = append(options, libsql.WithAuthToken(token))
		}
		connector, connectorErr := libsql.NewConnector(uri, options...)
		if connectorErr != nil {
			return nil, connectorErr
		}
		db = sql.OpenDB(connector)
	} else {
		db, err = sql.Open(driver, uri)
	}
	if err != nil {
		return nil, err
	}
	if err = d.Initialize(ctx, db); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// binaryValue binds an arbitrary BSON payload as a large binary object.
func (d Dialect) binaryValue(payload []byte) any {
	if d == Oracle {
		return goora.Blob{Data: payload, Valid: true}
	}
	return payload
}

// bind returns a database/sql parameter marker.
func (d Dialect) bind(position int) string {
	switch d {
	case Oracle:
		return fmt.Sprintf(":%d", position)
	case SQLServer:
		return fmt.Sprintf("@p%d", position)
	case Firebird, HANA, Turso, LibSQL, TursoCloud, DuckDB:
		return "?"
	default:
		panic("unsupported SQL dialect")
	}
}

// limitRows limits a query whose order is already specified.
func (d Dialect) limitRows(count string) string {
	switch d {
	case HANA, Turso, LibSQL, TursoCloud, DuckDB:
		return " LIMIT " + count
	case SQLServer:
		return " OFFSET 0 ROWS FETCH NEXT " + count + " ROWS ONLY"
	default:
		return " FETCH FIRST " + count + " ROWS ONLY"
	}
}

// schemaStatements returns idempotent DDL in foreign-key dependency order.
// Names are stored as bytes to preserve case and trailing spaces regardless
// of the database collation. A collection ID keeps document and index
// references stable during rename. Document IDs provide natural order.
type schemaStatement struct {
	name string
	kind string
	sql  string
}

func (d Dialect) schemaStatements() ([]schemaStatement, error) {
	switch d {
	case Turso, LibSQL, TursoCloud, DuckDB:
		return d.portableSchema(), nil
	case Oracle:
		return []schemaStatement{
			{name: "ferret_databases", kind: "TABLE", sql: `CREATE TABLE IF NOT EXISTS ferret_databases (
				database_name RAW(63) PRIMARY KEY
			)`},
			{name: "ferret_collections", kind: "TABLE", sql: `CREATE TABLE IF NOT EXISTS ferret_collections (
				collection_id NUMBER(19) GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
				database_name RAW(63) NOT NULL REFERENCES ferret_databases(database_name) ON DELETE CASCADE,
				collection_name RAW(940) NOT NULL,
				options RAW(256) NOT NULL,
				UNIQUE (database_name, collection_name)
			)`},
			{name: "ferret_documents", kind: "TABLE", sql: `CREATE TABLE IF NOT EXISTS ferret_documents (
				record_id NUMBER(19) GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
				collection_id NUMBER(19) NOT NULL REFERENCES ferret_collections(collection_id) ON DELETE CASCADE,
				document_key RAW(32) NOT NULL,
				document BLOB NOT NULL,
				UNIQUE (collection_id, document_key)
			)`},
			{name: "ferret_indexes", kind: "TABLE", sql: `CREATE TABLE IF NOT EXISTS ferret_indexes (
				collection_id NUMBER(19) NOT NULL REFERENCES ferret_collections(collection_id) ON DELETE CASCADE,
				index_key RAW(32) NOT NULL,
				equality_field RAW(940),
				definition BLOB NOT NULL,
				PRIMARY KEY (collection_id, index_key)
			)`},
			{name: "ferret_unique_keys", kind: "TABLE", sql: `CREATE TABLE IF NOT EXISTS ferret_unique_keys (
				collection_id NUMBER(19) NOT NULL,
				index_key RAW(32) NOT NULL,
				value_key RAW(32) NOT NULL,
				document_key RAW(32) NOT NULL,
				PRIMARY KEY (collection_id, index_key, value_key),
				FOREIGN KEY (collection_id, index_key)
					REFERENCES ferret_indexes(collection_id, index_key) ON DELETE CASCADE
			)`},
			{name: "ferret_equality_keys", kind: "TABLE", sql: `CREATE TABLE IF NOT EXISTS ferret_equality_keys (
				collection_id NUMBER(19) NOT NULL,
				index_key RAW(32) NOT NULL,
				value_key RAW(32) NOT NULL,
				document_key RAW(32) NOT NULL,
				PRIMARY KEY (collection_id, index_key, value_key, document_key),
				FOREIGN KEY (collection_id, index_key)
					REFERENCES ferret_indexes(collection_id, index_key) ON DELETE CASCADE
			)`},
			{name: "ferret_documents_natural", kind: "INDEX", sql: `CREATE INDEX IF NOT EXISTS ferret_documents_natural
				ON ferret_documents (collection_id, record_id)`},
			{name: "ferret_unique_by_document", kind: "INDEX", sql: `CREATE INDEX IF NOT EXISTS ferret_unique_by_document
				ON ferret_unique_keys (collection_id, document_key)`},
			{name: "ferret_eq_by_document", kind: "INDEX", sql: `CREATE INDEX IF NOT EXISTS ferret_eq_by_document
				ON ferret_equality_keys (collection_id, document_key)`},
		}, nil
	case Firebird:
		return []schemaStatement{
			{name: "ferret_databases", kind: "TABLE", sql: `CREATE TABLE ferret_databases (
				database_name VARCHAR(63) CHARACTER SET OCTETS PRIMARY KEY
			)`},
			{name: "ferret_collections", kind: "TABLE", sql: `CREATE TABLE ferret_collections (
				collection_id BIGINT GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY,
				database_name VARCHAR(63) CHARACTER SET OCTETS NOT NULL REFERENCES ferret_databases(database_name) ON DELETE CASCADE,
				collection_name VARCHAR(940) CHARACTER SET OCTETS NOT NULL,
				options VARCHAR(256) CHARACTER SET OCTETS NOT NULL,
				UNIQUE (database_name, collection_name)
			)`},
			{name: "ferret_documents", kind: "TABLE", sql: `CREATE TABLE ferret_documents (
				record_id BIGINT GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY,
				collection_id BIGINT NOT NULL REFERENCES ferret_collections(collection_id) ON DELETE CASCADE,
				document_key VARCHAR(32) CHARACTER SET OCTETS NOT NULL,
				document BLOB SUB_TYPE BINARY NOT NULL,
				UNIQUE (collection_id, document_key)
			)`},
			{name: "ferret_indexes", kind: "TABLE", sql: `CREATE TABLE ferret_indexes (
				collection_id BIGINT NOT NULL REFERENCES ferret_collections(collection_id) ON DELETE CASCADE,
				index_key VARCHAR(32) CHARACTER SET OCTETS NOT NULL,
				equality_field VARCHAR(940) CHARACTER SET OCTETS,
				definition BLOB SUB_TYPE BINARY NOT NULL,
				PRIMARY KEY (collection_id, index_key)
			)`},
			{name: "ferret_unique_keys", kind: "TABLE", sql: `CREATE TABLE ferret_unique_keys (
				collection_id BIGINT NOT NULL,
				index_key VARCHAR(32) CHARACTER SET OCTETS NOT NULL,
				value_key VARCHAR(32) CHARACTER SET OCTETS NOT NULL,
				document_key VARCHAR(32) CHARACTER SET OCTETS NOT NULL,
				PRIMARY KEY (collection_id, index_key, value_key),
				FOREIGN KEY (collection_id, index_key)
					REFERENCES ferret_indexes(collection_id, index_key) ON DELETE CASCADE
			)`},
			{name: "ferret_equality_keys", kind: "TABLE", sql: `CREATE TABLE ferret_equality_keys (
				collection_id BIGINT NOT NULL,
				index_key VARCHAR(32) CHARACTER SET OCTETS NOT NULL,
				value_key VARCHAR(32) CHARACTER SET OCTETS NOT NULL,
				document_key VARCHAR(32) CHARACTER SET OCTETS NOT NULL,
				PRIMARY KEY (collection_id, index_key, value_key, document_key),
				FOREIGN KEY (collection_id, index_key)
					REFERENCES ferret_indexes(collection_id, index_key) ON DELETE CASCADE
			)`},
			{name: "ferret_documents_natural", kind: "INDEX", sql: `CREATE INDEX ferret_documents_natural
				ON ferret_documents (collection_id, record_id)`},
			{name: "ferret_unique_by_document", kind: "INDEX", sql: `CREATE INDEX ferret_unique_by_document
				ON ferret_unique_keys (collection_id, document_key)`},
			{name: "ferret_eq_by_document", kind: "INDEX", sql: `CREATE INDEX ferret_eq_by_document
				ON ferret_equality_keys (collection_id, document_key)`},
		}, nil
	case HANA:
		return []schemaStatement{
			{name: "ferret_databases", kind: "TABLE", sql: `CREATE ROW TABLE ferret_databases (
				database_name VARBINARY(63) PRIMARY KEY
			)`},
			{name: "ferret_collections", kind: "TABLE", sql: `CREATE ROW TABLE ferret_collections (
				collection_id BIGINT GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY,
				database_name VARBINARY(63) NOT NULL REFERENCES ferret_databases(database_name) ON DELETE CASCADE,
				collection_name VARBINARY(940) NOT NULL,
				options VARBINARY(256) NOT NULL,
				UNIQUE (database_name, collection_name)
			)`},
			{name: "ferret_documents", kind: "TABLE", sql: `CREATE ROW TABLE ferret_documents (
				record_id BIGINT GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY,
				collection_id BIGINT NOT NULL REFERENCES ferret_collections(collection_id) ON DELETE CASCADE,
				document_key VARBINARY(32) NOT NULL,
				document BLOB NOT NULL,
				UNIQUE (collection_id, document_key)
			)`},
			{name: "ferret_indexes", kind: "TABLE", sql: `CREATE ROW TABLE ferret_indexes (
				collection_id BIGINT NOT NULL REFERENCES ferret_collections(collection_id) ON DELETE CASCADE,
				index_key VARBINARY(32) NOT NULL,
				equality_field VARBINARY(940),
				definition BLOB NOT NULL,
				PRIMARY KEY (collection_id, index_key)
			)`},
			{name: "ferret_unique_keys", kind: "TABLE", sql: `CREATE ROW TABLE ferret_unique_keys (
				collection_id BIGINT NOT NULL,
				index_key VARBINARY(32) NOT NULL,
				value_key VARBINARY(32) NOT NULL,
				document_key VARBINARY(32) NOT NULL,
				PRIMARY KEY (collection_id, index_key, value_key),
				FOREIGN KEY (collection_id, index_key)
					REFERENCES ferret_indexes(collection_id, index_key) ON DELETE CASCADE
			)`},
			{name: "ferret_equality_keys", kind: "TABLE", sql: `CREATE ROW TABLE ferret_equality_keys (
				collection_id BIGINT NOT NULL,
				index_key VARBINARY(32) NOT NULL,
				value_key VARBINARY(32) NOT NULL,
				document_key VARBINARY(32) NOT NULL,
				PRIMARY KEY (collection_id, index_key, value_key, document_key),
				FOREIGN KEY (collection_id, index_key)
					REFERENCES ferret_indexes(collection_id, index_key) ON DELETE CASCADE
			)`},
			{name: "ferret_documents_natural", kind: "INDEX", sql: `CREATE INDEX ferret_documents_natural
				ON ferret_documents (collection_id, record_id)`},
			{name: "ferret_unique_by_document", kind: "INDEX", sql: `CREATE INDEX ferret_unique_by_document
				ON ferret_unique_keys (collection_id, document_key)`},
			{name: "ferret_eq_by_document", kind: "INDEX", sql: `CREATE INDEX ferret_eq_by_document
				ON ferret_equality_keys (collection_id, document_key)`},
		}, nil
	case SQLServer:
		return []schemaStatement{
			{sql: `IF OBJECT_ID(N'ferret_databases', N'U') IS NULL
			CREATE TABLE ferret_databases (
				database_name VARBINARY(63) PRIMARY KEY
			)`},
			{sql: `IF OBJECT_ID(N'ferret_collections', N'U') IS NULL
			CREATE TABLE ferret_collections (
				collection_id BIGINT IDENTITY PRIMARY KEY,
				database_name VARBINARY(63) NOT NULL REFERENCES ferret_databases(database_name) ON DELETE CASCADE,
				collection_name VARBINARY(940) NOT NULL,
				options VARBINARY(256) NOT NULL,
				UNIQUE NONCLUSTERED (database_name, collection_name)
			)`},
			{sql: `IF OBJECT_ID(N'ferret_documents', N'U') IS NULL
			CREATE TABLE ferret_documents (
				record_id BIGINT IDENTITY PRIMARY KEY,
				collection_id BIGINT NOT NULL REFERENCES ferret_collections(collection_id) ON DELETE CASCADE,
				document_key BINARY(32) NOT NULL,
				document VARBINARY(MAX) NOT NULL,
				UNIQUE (collection_id, document_key)
			)`},
			{sql: `IF OBJECT_ID(N'ferret_indexes', N'U') IS NULL
			CREATE TABLE ferret_indexes (
				collection_id BIGINT NOT NULL REFERENCES ferret_collections(collection_id) ON DELETE CASCADE,
				index_key BINARY(32) NOT NULL,
				equality_field VARBINARY(940),
				definition VARBINARY(MAX) NOT NULL,
				PRIMARY KEY (collection_id, index_key)
			)`},
			{sql: `IF OBJECT_ID(N'ferret_unique_keys', N'U') IS NULL
			CREATE TABLE ferret_unique_keys (
				collection_id BIGINT NOT NULL,
				index_key BINARY(32) NOT NULL,
				value_key BINARY(32) NOT NULL,
				document_key BINARY(32) NOT NULL,
				PRIMARY KEY (collection_id, index_key, value_key),
				FOREIGN KEY (collection_id, index_key)
					REFERENCES ferret_indexes(collection_id, index_key) ON DELETE CASCADE
			)`},
			{sql: `IF OBJECT_ID(N'ferret_equality_keys', N'U') IS NULL
			CREATE TABLE ferret_equality_keys (
				collection_id BIGINT NOT NULL,
				index_key BINARY(32) NOT NULL,
				value_key BINARY(32) NOT NULL,
				document_key BINARY(32) NOT NULL,
				PRIMARY KEY (collection_id, index_key, value_key, document_key),
				FOREIGN KEY (collection_id, index_key)
					REFERENCES ferret_indexes(collection_id, index_key) ON DELETE CASCADE
			)`},
			{sql: `IF NOT EXISTS (SELECT 1 FROM sys.indexes
				WHERE object_id = OBJECT_ID(N'ferret_documents') AND name = N'ferret_documents_natural')
			CREATE INDEX ferret_documents_natural ON ferret_documents (collection_id, record_id)`},
			{sql: `IF NOT EXISTS (SELECT 1 FROM sys.indexes
				WHERE object_id = OBJECT_ID(N'ferret_unique_keys') AND name = N'ferret_unique_by_document')
			CREATE INDEX ferret_unique_by_document ON ferret_unique_keys (collection_id, document_key)`},
			{sql: `IF NOT EXISTS (SELECT 1 FROM sys.indexes
				WHERE object_id = OBJECT_ID(N'ferret_equality_keys') AND name = N'ferret_eq_by_document')
			CREATE INDEX ferret_eq_by_document ON ferret_equality_keys (collection_id, document_key)`},
		}, nil
	default:
		return nil, errors.New("unsupported SQL dialect")
	}
}

// oracleDDL uses catalog checks with ordinary CREATE statements on releases
// that predate Oracle's CREATE IF NOT EXISTS syntax.
func oracleDDL(statement, version string) (string, error) {
	major, _, _ := strings.Cut(version, ".")
	n, err := strconv.Atoi(major)
	if err != nil {
		return "", fmt.Errorf("unrecognized Oracle version %q: %w", version, err)
	}
	if n < 23 {
		statement = strings.Replace(statement, " IF NOT EXISTS ", " ", 1)
	}
	return statement, nil
}

// Initialize creates the catalog and document tables in the connected schema.
func (d Dialect) Initialize(ctx context.Context, db *sql.DB) error {
	statements, err := d.schemaStatements()
	if err != nil {
		return err
	}

	var oracleVersion string
	if d == Oracle {
		err = db.QueryRowContext(ctx,
			"SELECT version FROM product_component_version WHERE UPPER(product) LIKE 'ORACLE%DATABASE%' AND ROWNUM = 1",
		).Scan(&oracleVersion)
		if err != nil {
			return fmt.Errorf("detect Oracle Database version: %w", err)
		}
	}

	if d == Firebird {
		var version string
		if err = db.QueryRowContext(ctx, `SELECT RDB$GET_CONTEXT('SYSTEM', 'ENGINE_VERSION') FROM RDB$DATABASE`).Scan(&version); err != nil {
			return fmt.Errorf("detect Firebird version: %w", err)
		}
		major, _, _ := strings.Cut(version, ".")
		n, parseErr := strconv.Atoi(major)
		if parseErr != nil || n < 3 {
			return fmt.Errorf("Firebird 3.0 or later is required, server reported %q", version)
		}
	}
	statements = append(statements, d.sessionCatalogSchema())
	statements = append(statements, d.hashRangeSchema()...)
	for i, stmt := range statements {
		if d == Oracle {
			// Even CREATE IF NOT EXISTS can acquire a DDL lock. Skip it
			// on established schemas so startup can overlap ordinary writes.
			var found int
			err := db.QueryRowContext(ctx,
				"SELECT COUNT(*) FROM user_objects WHERE object_name = :1 AND object_type = :2",
				strings.ToUpper(stmt.name), stmt.kind,
			).Scan(&found)
			if err != nil {
				return fmt.Errorf("check storage object %s: %w", stmt.name, err)
			}
			if found != 0 {
				continue
			}
			stmt.sql, err = oracleDDL(stmt.sql, oracleVersion)
			if err != nil {
				return err
			}
		}

		if d == Firebird {
			catalog, column := "RDB$RELATIONS", "RDB$RELATION_NAME"
			if stmt.kind == "INDEX" {
				catalog, column = "RDB$INDICES", "RDB$INDEX_NAME"
			}
			var found int
			err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+catalog+" WHERE "+column+" = ?",
				strings.ToUpper(stmt.name)).Scan(&found)
			if err != nil {
				return fmt.Errorf("check storage object %s: %w", stmt.name, err)
			}
			if found != 0 {
				continue
			}
		}
		if d == HANA {
			found, err := hanaStorageObjectExists(ctx, db, stmt)
			if err != nil {
				return fmt.Errorf("check storage object %s: %w", stmt.name, err)
			}
			if found {
				continue
			}
		}
		if _, err := db.ExecContext(ctx, stmt.sql); err != nil {
			if d == HANA {
				// Another process may have created the object between the check and DDL.
				if found, checkErr := hanaStorageObjectExists(ctx, db, stmt); checkErr == nil && found {
					continue
				}
			}
			return fmt.Errorf("initialize storage object %d: %w", i+1, err)
		}
	}

	return d.backfillHashRanges(ctx, db)
}

// hanaStorageObjectExists checks tables and indexes in the connected schema.
func hanaStorageObjectExists(ctx context.Context, db *sql.DB, stmt schemaStatement) (bool, error) {
	query := "SELECT COUNT(*) FROM SYS.TABLES WHERE SCHEMA_NAME = CURRENT_SCHEMA AND TABLE_NAME = ?"
	if stmt.kind == "INDEX" {
		query = "SELECT COUNT(*) FROM SYS.INDEXES WHERE SCHEMA_NAME = CURRENT_SCHEMA AND INDEX_NAME = ?"
	}
	var count int
	err := db.QueryRowContext(ctx, query, strings.ToUpper(stmt.name)).Scan(&count)
	return count != 0, err
}

func (d Dialect) explicitCascades() bool {
	return d == DuckDB || d == Turso || d == LibSQL || d == TursoCloud
}

func (d Dialect) portableSchema() []schemaStatement {
	id := "INTEGER PRIMARY KEY AUTOINCREMENT"
	var statements []schemaStatement
	if d == DuckDB {
		id = "BIGINT PRIMARY KEY DEFAULT nextval('%s')"
		statements = append(statements,
			schemaStatement{sql: "CREATE SEQUENCE IF NOT EXISTS ferret_collection_ids"},
			schemaStatement{sql: "CREATE SEQUENCE IF NOT EXISTS ferret_record_ids"})
	}
	identity := func(sequence string) string {
		if d == DuckDB {
			return fmt.Sprintf(id, sequence)
		}
		return id
	}
	return append(statements,
		schemaStatement{sql: "CREATE TABLE IF NOT EXISTS ferret_databases (database_name BLOB PRIMARY KEY NOT NULL)"},
		schemaStatement{sql: "CREATE TABLE IF NOT EXISTS ferret_collections (collection_id " + identity("ferret_collection_ids") +
			", database_name BLOB NOT NULL, collection_name BLOB NOT NULL, options BLOB NOT NULL, UNIQUE (database_name, collection_name))"},
		schemaStatement{sql: "CREATE TABLE IF NOT EXISTS ferret_documents (record_id " + identity("ferret_record_ids") +
			", collection_id BIGINT NOT NULL, document_key BLOB NOT NULL, document BLOB NOT NULL, UNIQUE (collection_id, document_key))"},
		schemaStatement{sql: "CREATE TABLE IF NOT EXISTS ferret_indexes (collection_id BIGINT NOT NULL, index_key BLOB NOT NULL, equality_field BLOB, definition BLOB NOT NULL, PRIMARY KEY (collection_id, index_key))"},
		schemaStatement{sql: "CREATE TABLE IF NOT EXISTS ferret_unique_keys (collection_id BIGINT NOT NULL, index_key BLOB NOT NULL, value_key BLOB NOT NULL, document_key BLOB NOT NULL, PRIMARY KEY (collection_id, index_key, value_key))"},
		schemaStatement{sql: "CREATE TABLE IF NOT EXISTS ferret_equality_keys (collection_id BIGINT NOT NULL, index_key BLOB NOT NULL, value_key BLOB NOT NULL, document_key BLOB NOT NULL, PRIMARY KEY (collection_id, index_key, value_key, document_key))"},
		schemaStatement{sql: "CREATE INDEX IF NOT EXISTS ferret_documents_natural ON ferret_documents (collection_id, record_id)"},
		schemaStatement{sql: "CREATE INDEX IF NOT EXISTS ferret_unique_by_document ON ferret_unique_keys (collection_id, document_key)"},
		schemaStatement{sql: "CREATE INDEX IF NOT EXISTS ferret_eq_by_document ON ferret_equality_keys (collection_id, document_key)"})
}

// hashRangeSchema is separate from the equality catalog so an upgrade leaves
// existing digest keys readable and can populate ordered keys on later writes.
func (d Dialect) hashRangeSchema() []schemaStatement {
	table := schemaStatement{name: "ferret_hash_ranges", kind: "TABLE"}
	index := schemaStatement{name: "ferret_hash_by_value", kind: "INDEX"}
	create, createIndex := "CREATE TABLE IF NOT EXISTS ", "CREATE INDEX IF NOT EXISTS "
	id, key := "BIGINT", "BLOB"
	switch d {
	case Oracle:
		id, key = "NUMBER(19)", "RAW(32)"
	case Firebird:
		create, createIndex = "CREATE TABLE ", "CREATE INDEX "
		key = "VARCHAR(32) CHARACTER SET OCTETS"
	case HANA:
		create, createIndex = "CREATE ROW TABLE ", "CREATE INDEX "
		key = "VARBINARY(32)"
	case SQLServer:
		create = "IF OBJECT_ID(N'ferret_hash_ranges', N'U') IS NULL CREATE TABLE "
		createIndex = "IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE object_id = OBJECT_ID(N'ferret_hash_ranges') AND name = N'ferret_hash_by_value') CREATE INDEX "
		key = "BINARY(32)"
	}
	table.sql = create + table.name + " (collection_id " + id + " NOT NULL, index_key " + key +
		" NOT NULL, document_key " + key + " NOT NULL, hash_value " + id + " NOT NULL, PRIMARY KEY (collection_id, document_key, index_key)"
	if !d.explicitCascades() {
		table.sql += ", FOREIGN KEY (collection_id, index_key) REFERENCES ferret_indexes(collection_id, index_key) ON DELETE CASCADE"
	}
	table.sql += ")"
	index.sql = createIndex + index.name + " ON " + table.name + " (collection_id, index_key, hash_value, document_key)"
	return []schemaStatement{table, index}
}
