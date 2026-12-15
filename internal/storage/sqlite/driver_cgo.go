//go:build cgo_sqlite

package sqlite

import (
	"database/sql"

	_ "github.com/mattn/go-sqlite3"
)

const driverName = "sqlite3"

func openSQLiteDB(dsn string) (*sql.DB, error) {
	return sql.Open(driverName, dsn)
}
