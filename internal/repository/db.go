package repository

import (
	"crypto/rand"
	"database/sql"
	"fmt"
	"net/url"
	"path/filepath"
	"runtime"
	"sync"

	_ "modernc.org/sqlite"
)

func cryptoRead(buf []byte) (int, error) { return rand.Read(buf) }

// Store serialises access to data/taoSync.db the way common/sqlBase.py's DB_LOCK
// does: one connection, a re-entrant process lock, and a 30s busy timeout for
// other processes.
type Store struct {
	db   *sql.DB
	mu   sync.RWMutex
	path string
}

// Open opens (creating when missing) the SQLite database at path.
func Open(path string) (*Store, error) {
	dsn := "file:" + filepath.ToSlash(path) + "?" + url.Values{
		"_pragma": []string{"busy_timeout(30000)", "journal_mode(WAL)", "foreign_keys(0)"},
	}.Encode()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// The frozen implementation serialises every statement through one lock and
	// opens a fresh connection per call; one connection keeps the same writer model
	// and avoids SQLITE_BUSY between goroutines of this process.
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("select 1"); err != nil {
		db.Close()
		return nil, fmt.Errorf("open database: %w", err)
	}
	return &Store{db: db, path: path}, nil
}

// DB returns the underlying handle for callers that need a transaction.
func (s *Store) DB() *sql.DB { return s.db }

// Path returns the database path.
func (s *Store) Path() string { return s.path }

// Close releases the connection.
func (s *Store) Close() error { return s.db.Close() }

// JournalMode reports the SQLite journal mode actually in use.
func (s *Store) JournalMode() (string, error) {
	var mode string
	err := s.db.QueryRow("pragma journal_mode").Scan(&mode)
	return mode, err
}

// Query runs a read statement.
func (s *Store) Query(query string, args ...any) (*sql.Rows, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.db.Query(query, args...)
}

// QueryRows runs a read statement and returns all rows as ordered column lists
// plus values, mirroring sqlBase.fetchall_to_table.
func (s *Store) QueryRows(query string, args ...any) ([]map[string]any, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return queryRows(s.db, query, args...)
}

// Scalar runs a read statement and returns its first column of the first row.
func (s *Store) Scalar(query string, args ...any) (any, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		return nil, sql.ErrNoRows
	}
	var value any
	if err := rows.Scan(&value); err != nil {
		return nil, err
	}
	return value, nil
}

// Exec runs a write statement and returns the affected-row count.
func (s *Store) Exec(query string, args ...any) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	result, err := s.db.Exec(query, args...)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// Insert runs an insert and returns its row id.
func (s *Store) Insert(query string, args ...any) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	result, err := s.db.Exec(query, args...)
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}

func queryRows(q queryer, query string, args ...any) ([]map[string]any, error) {
	rows, err := q.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	var result []map[string]any
	for rows.Next() {
		values := make([]any, len(columns))
		scan := make([]any, len(columns))
		for i := range values {
			scan[i] = &values[i]
		}
		if err := rows.Scan(scan...); err != nil {
			return nil, err
		}
		row := make(map[string]any, len(columns))
		for i, name := range columns {
			if raw, ok := values[i].([]byte); ok {
				row[name] = string(raw)
			} else {
				row[name] = values[i]
			}
		}
		result = append(result, row)
	}
	return result, rows.Err()
}

type queryer interface {
	Query(query string, args ...any) (*sql.Rows, error)
}

// tableColumns returns column name -> type for one table.
func tableColumns(q queryer, table string) (map[string]string, error) {
	rows, err := q.Query("pragma table_info(" + table + ")")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns := map[string]string{}
	for rows.Next() {
		var (
			cid       int
			name      string
			ctype     sql.NullString
			notNull   int
			dfltValue sql.NullString
			pk        int
		)
		if err := rows.Scan(&cid, &name, &ctype, &notNull, &dfltValue, &pk); err != nil {
			return nil, err
		}
		columns[name] = ctype.String
	}
	return columns, rows.Err()
}

// ColumnNames returns the column names of a table in declaration order.
func (s *Store) ColumnNames(table string) ([]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query("pragma table_info(" + table + ")")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var (
			cid       int
			name      string
			ctype     sql.NullString
			notNull   int
			dfltValue sql.NullString
			pk        int
		)
		if err := rows.Scan(&cid, &name, &ctype, &notNull, &dfltValue, &pk); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

// Platform reports the build target, used by /svr/settings/update info.
func Platform() string { return runtime.GOOS + "/" + runtime.GOARCH }
