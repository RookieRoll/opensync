package statscounter

import (
	"os"
	"path/filepath"
	"testing"
)

func createLegacyTotals(t *testing.T, path, files, bytes string) {
	t.Helper()
	db, err := openDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	statements := []string{
		"CREATE TABLE totals (id INTEGER PRIMARY KEY CHECK(id=1), files TEXT NOT NULL, bytes TEXT NOT NULL)",
		"INSERT INTO totals VALUES (1, '" + files + "', '" + bytes + "')",
	}
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
}

func readTotals(t *testing.T, path string) (string, string) {
	t.Helper()
	db, err := openDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var files, bytes string
	if err := db.QueryRow("SELECT files, bytes FROM totals WHERE id=1").Scan(&files, &bytes); err != nil {
		t.Fatal(err)
	}
	return files, bytes
}

func TestReadsLegacyTotalsBeyondSigned64Bit(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "nested", "sync-stats.db")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	legacyFiles := "123456789012345678901234567890"
	legacyBytes := "98765432109876543210987654321098765"
	createLegacyTotals(t, path, legacyFiles, legacyBytes)

	totals, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	files, bytes := totals.Snapshot()
	if files.String() != legacyFiles || bytes.String() != legacyBytes {
		t.Fatalf("legacy totals = %s/%s", files, bytes)
	}

	totals.Add(10, 20)
	files, bytes = totals.Snapshot()
	if files.String() != "123456789012345678901234567900" ||
		bytes.String() != "98765432109876543210987654321098785" {
		t.Fatalf("accumulated totals = %s/%s", files, bytes)
	}
	if storedFiles, storedBytes := readTotals(t, path); storedFiles != legacyFiles || storedBytes != legacyBytes {
		t.Fatalf("totals must not be written before a checkpoint: %s/%s", storedFiles, storedBytes)
	}
	if err := totals.Flush(); err != nil {
		t.Fatal(err)
	}
	if storedFiles, storedBytes := readTotals(t, path); storedFiles != files.String() || storedBytes != bytes.String() {
		t.Fatalf("checkpoint wrote %s/%s", storedFiles, storedBytes)
	}
	reopened, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	if reloadedFiles, reloadedBytes := reopened.Snapshot(); reloadedFiles.Cmp(files) != 0 || reloadedBytes.Cmp(bytes) != 0 {
		t.Fatalf("reloaded totals = %s/%s", reloadedFiles, reloadedBytes)
	}
}

func TestNewCreatesMissingParentDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "deep", "nested", "sync-stats.db")
	totals, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	files, bytes := totals.Snapshot()
	if files.Sign() != 0 || bytes.Sign() != 0 {
		t.Fatalf("fresh totals = %s/%s", files, bytes)
	}
}

func TestFailedCheckpointKeepsBaselineAndRecovers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sync-stats.db")
	createLegacyTotals(t, path, "5", "7")
	totals, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	totals.retryCount = 2
	totals.retryDelay = 0
	totals.Add(1, 2)

	// A read-only file makes the UPDATE fail on every attempt without losing the file.
	if err := os.Chmod(path, 0o444); err != nil {
		t.Skipf("cannot make the database read-only: %v", err)
	}
	if err := totals.Flush(); err == nil {
		_ = os.Chmod(path, 0o644)
		t.Skip("the platform allows writing a read-only database file")
	}
	if storedFiles, storedBytes := readTotals(t, path); storedFiles != "5" || storedBytes != "7" {
		t.Fatalf("failed checkpoint moved the baseline: %s/%s", storedFiles, storedBytes)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := totals.Flush(); err != nil {
		t.Fatalf("a later checkpoint must succeed: %v", err)
	}
	if storedFiles, storedBytes := readTotals(t, path); storedFiles != "6" || storedBytes != "9" {
		t.Fatalf("recovered checkpoint wrote %s/%s", storedFiles, storedBytes)
	}
	if err := totals.Flush(); err != nil {
		t.Fatal(err)
	}
}
