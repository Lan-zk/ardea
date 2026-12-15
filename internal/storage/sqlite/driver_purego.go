//go:build !cgo_sqlite

package sqlite

import (
	"database/sql"

	_ "modernc.org/sqlite"
)

const driverName = "sqlite"

func openSQLiteDB(dsn string) (*sql.DB, error) {
	return sql.Open(driverName, dsn)
}
