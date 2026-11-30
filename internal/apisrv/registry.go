package apisrv

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"

	"taosync/internal/trustmanifest"

	_ "modernc.org/sqlite"
)

// Snapshot renders one manifest channel from the trust registry, optionally applying a
// push atomically first. The registry is the legacy trust.db schema, so an existing
// Python database keeps working without migration. kind is "stable", "dev" or "latest".
func Snapshot(database string, incoming []byte, kind string, defaultSources *trustmanifest.DownloadSources) ([]byte, error) {
	if kind != "stable" && kind != "dev" && kind != "latest" {
		return nil, fmt.Errorf("invalid manifest kind")
	}
	db, err := openSQLite(database)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	transaction, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = transaction.Rollback() }()
	if err := ensureTrustSchema(transaction); err != nil {
		return nil, err
	}
	if incoming != nil {
		if err := applyPush(transaction, incoming); err != nil {
			return nil, err
		}
	}
	sources, err := loadDownloadSources(transaction, defaultSources)
	if err != nil {
		return nil, err
	}
	versionSources, err := loadVersionSources(transaction)
	if err != nil {
		return nil, err
	}
	builds, err := loadBuilds(transaction)
	if err != nil {
		return nil, err
	}
	stable, dev, latestVersion, latest := trustmanifest.SplitBuilds(builds)
	downloads := trustmanifest.BuildDownloadsCatalog(stable, dev, &sources, versionSources)
	encode := func(channel string) ([]byte, error) {
		switch channel {
		case "stable":
			return trustmanifest.EncodeManifest(stable, trustmanifest.EncodeOptions{
				DownloadSources: &sources,
				VersionSources:  versionSources,
			})
		case "dev":
			return trustmanifest.EncodeManifest(dev, trustmanifest.EncodeOptions{
				DownloadSources: &sources,
				VersionSources:  versionSources,
			})
		}
		var version *string
		if latestVersion != "" {
			version = &latestVersion
		}
		return trustmanifest.EncodeManifest(latest, trustmanifest.EncodeOptions{
			Version:   version,
			Downloads: &downloads,
		})
	}
	if incoming != nil {
		// Every manifest is rendered and size-checked before the commit: a push that
		// would produce a truncated list must not be persisted at all.
		encoded := make(map[string][]byte, 3)
		for _, channel := range []string{"stable", "dev", "latest"} {
			raw, err := encode(channel)
			if err != nil {
				return nil, err
			}
			encoded[channel] = raw
		}
		if err := transaction.Commit(); err != nil {
			return nil, err
		}
		return encoded[kind], nil
	}
	raw, err := encode(kind)
	if err != nil {
		return nil, err
	}
	if err := transaction.Commit(); err != nil {
		return nil, err
	}
	return raw, nil
}

func ensureTrustSchema(transaction *sql.Tx) error {
	statements := []string{
		"CREATE TABLE IF NOT EXISTS builds (version TEXT, arch TEXT, sha256 TEXT, UNIQUE(version, arch, sha256))",
		"CREATE TABLE IF NOT EXISTS metadata (key TEXT PRIMARY KEY, value TEXT)",
	}
	for _, statement := range statements {
		if _, err := transaction.Exec(statement); err != nil {
			return err
		}
	}
	columns, err := transaction.Query("PRAGMA table_info(builds)")
	if err != nil {
		return err
	}
	hasPublishedAt := false
	for columns.Next() {
		var (
			position     int
			name         string
			columnType   string
			notNull      int
			defaultValue any
			primaryKey   int
		)
		if err := columns.Scan(&position, &name, &columnType, &notNull, &defaultValue, &primaryKey); err != nil {
			columns.Close()
			return err
		}
		if name == "published_at" {
			hasPublishedAt = true
		}
	}
	if err := columns.Err(); err != nil {
		columns.Close()
		return err
	}
	columns.Close()
	if !hasPublishedAt {
		if _, err := transaction.Exec("ALTER TABLE builds ADD COLUMN published_at TEXT"); err != nil {
			return err
		}
	}
	return nil
}

func applyPush(transaction *sql.Tx, incoming []byte) error {
	builds, err := trustmanifest.ParseBuilds(incoming)
	if err != nil {
		return err
	}
	sources, err := trustmanifest.ParseDownloadSources(incoming)
	if err != nil {
		return err
	}
	versionSources, err := trustmanifest.ParseVersionSources(incoming)
	if err != nil {
		return err
	}
	statement, err := transaction.Prepare(
		"INSERT INTO builds (version, arch, sha256, published_at) VALUES (?, ?, ?, ?) " +
			"ON CONFLICT(version, arch, sha256) DO UPDATE SET published_at=excluded.published_at " +
			"WHERE builds.published_at IS NULL")
	if err != nil {
		return err
	}
	defer statement.Close()
	for _, build := range builds {
		published := sql.NullString{String: build.PublishedAt, Valid: build.PublishedAt != ""}
		if _, err := statement.Exec(build.Version, build.Arch, build.SHA256, published); err != nil {
			return err
		}
	}
	if sources != nil {
		raw, err := json.Marshal(sources)
		if err != nil {
			return err
		}
		if err := upsertMetadata(transaction, "download_sources", string(raw)); err != nil {
			return err
		}
	}
	if versionSources != nil {
		raw, err := json.Marshal(versionSources)
		if err != nil {
			return err
		}
		if err := upsertMetadata(transaction, "version_sources", string(raw)); err != nil {
			return err
		}
	}
	return nil
}

func loadDownloadSources(transaction *sql.Tx, defaultSources *trustmanifest.DownloadSources) (trustmanifest.DownloadSources, error) {
	var value string
	err := transaction.QueryRow("SELECT value FROM metadata WHERE key = ?", "download_sources").Scan(&value)
	switch {
	case err == nil:
		var decoded any
		if err := json.Unmarshal([]byte(value), &decoded); err != nil {
			return trustmanifest.DownloadSources{}, fmt.Errorf("invalid download sources")
		}
		return trustmanifest.NormalizeDownloadSources(decoded)
	case errors.Is(err, sql.ErrNoRows):
		if defaultSources != nil {
			return *defaultSources, nil
		}
		return trustmanifest.LoadDownloadSources("")
	}
	return trustmanifest.DownloadSources{}, err
}

func loadVersionSources(transaction *sql.Tx) (map[string][]string, error) {
	var value string
	err := transaction.QueryRow("SELECT value FROM metadata WHERE key = ?", "version_sources").Scan(&value)
	switch {
	case err == nil:
		var decoded any
		if err := json.Unmarshal([]byte(value), &decoded); err != nil {
			return nil, fmt.Errorf("invalid version sources")
		}
		return trustmanifest.NormalizeVersionSources(decoded)
	case errors.Is(err, sql.ErrNoRows):
		return nil, nil
	}
	return nil, err
}

func loadBuilds(transaction *sql.Tx) ([]trustmanifest.Build, error) {
	rows, err := transaction.Query("SELECT version, arch, sha256, published_at FROM builds ORDER BY rowid")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	builds := []trustmanifest.Build{}
	for rows.Next() {
		var (
			version   string
			arch      string
			sha256    string
			published sql.NullString
		)
		if err := rows.Scan(&version, &arch, &sha256, &published); err != nil {
			return nil, err
		}
		builds = append(builds, trustmanifest.Build{
			Version:     version,
			Arch:        arch,
			SHA256:      sha256,
			PublishedAt: published.String,
		})
	}
	return builds, rows.Err()
}

func upsertMetadata(transaction *sql.Tx, key, value string) error {
	_, err := transaction.Exec(
		"INSERT INTO metadata (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value",
		key, value)
	return err
}

func openSQLite(path string) (*sql.DB, error) {
	dsn := "file:" + filepath.ToSlash(path) + "?_pragma=busy_timeout(15000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}
