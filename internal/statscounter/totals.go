// Package statscounter keeps the anonymous /v1/stats counters for one API process.
// No per-report records are stored: totals live in memory and are checkpointed to
// the legacy sync-stats.db schema. The columns stay TEXT because decimal text
// preserves totals beyond SQLite's signed 64-bit range.
package statscounter

import (
	"database/sql"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// Totals is the process-wide anonymous counter pair.
type Totals struct {
	path string

	mu    sync.Mutex
	files *big.Int
	bytes *big.Int

	writeMu    sync.Mutex
	savedFiles *big.Int
	savedBytes *big.Int
	retryCount int
	retryDelay time.Duration
}

// New opens (and creates when missing) the totals database and loads the saved values.
func New(path string) (*Totals, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	totals := &Totals{
		path:       path,
		files:      new(big.Int),
		bytes:      new(big.Int),
		savedFiles: new(big.Int),
		savedBytes: new(big.Int),
		retryCount: 3,
		retryDelay: 100 * time.Millisecond,
	}
	if err := totals.load(); err != nil {
		return nil, err
	}
	return totals, nil
}

func (t *Totals) load() error {
	db, err := openDatabase(t.path)
	if err != nil {
		return err
	}
	defer db.Close()
	statements := []string{
		"CREATE TABLE IF NOT EXISTS totals (id INTEGER PRIMARY KEY CHECK(id=1), files TEXT NOT NULL, bytes TEXT NOT NULL)",
		"INSERT OR IGNORE INTO totals VALUES (1, '0', '0')",
	}
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			return err
		}
	}
	var files, bytes string
	if err := db.QueryRow("SELECT files, bytes FROM totals WHERE id=1").Scan(&files, &bytes); err != nil {
		return err
	}
	filesValue, ok := new(big.Int).SetString(strings.TrimSpace(files), 10)
	if !ok {
		return fmt.Errorf("invalid files total %q", files)
	}
	bytesValue, ok := new(big.Int).SetString(strings.TrimSpace(bytes), 10)
	if !ok {
		return fmt.Errorf("invalid bytes total %q", bytes)
	}
	t.files = filesValue
	t.bytes = bytesValue
	t.savedFiles = new(big.Int).Set(filesValue)
	t.savedBytes = new(big.Int).Set(bytesValue)
	return nil
}

// Add accumulates one report. Callers validate the reported values.
func (t *Totals) Add(files, size int64) {
	filesValue, bytesValue := big.NewInt(files), big.NewInt(size)
	t.mu.Lock()
	defer t.mu.Unlock()
	t.files.Add(t.files, filesValue)
	t.bytes.Add(t.bytes, bytesValue)
}

// Snapshot returns copies of the current totals.
func (t *Totals) Snapshot() (*big.Int, *big.Int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return new(big.Int).Set(t.files), new(big.Int).Set(t.bytes)
}

// Flush persists the in-memory totals. Disk I/O happens outside the hot-path lock,
// a transient write failure is retried, and the saved baseline only moves forward
// after a successful write so a later attempt still sees the pending delta.
func (t *Totals) Flush() error {
	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	files, bytes := t.Snapshot()
	if files.Cmp(t.savedFiles) == 0 && bytes.Cmp(t.savedBytes) == 0 {
		return nil
	}
	var failure error
	for attempt := 1; attempt <= t.retryCount; attempt++ {
		failure = t.write(files, bytes)
		if failure == nil {
			t.savedFiles = files
			t.savedBytes = bytes
			return nil
		}
		if attempt < t.retryCount {
			time.Sleep(t.retryDelay)
		}
	}
	return failure
}

// Close checkpoints the totals a final time.
func (t *Totals) Close() error { return t.Flush() }

func (t *Totals) write(files, bytes *big.Int) error {
	db, err := openDatabase(t.path)
	if err != nil {
		return err
	}
	defer db.Close()
	_, err = db.Exec("UPDATE totals SET files=?, bytes=? WHERE id=1", files.String(), bytes.String())
	return err
}

func openDatabase(path string) (*sql.DB, error) {
	dsn := "file:" + filepath.ToSlash(path) + "?_pragma=busy_timeout(15000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}
