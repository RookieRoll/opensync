package apisrv

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"opensync/internal/statscounter"
)

func testConfig(t *testing.T) Config {
	directory := t.TempDir()
	stable, dev, latest := publishedMetadata(t)
	return Config{StatsDatabase: filepath.Join(directory, "sync-stats.db"), ReleaseMetadataPath: releaseMetadataDir(t, stable, dev, latest)}
}
func newTestServer(t *testing.T, config Config) (*Server, *httptest.Server) {
	t.Helper()
	totals, err := statscounter.New(config.StatsDatabase)
	if err != nil {
		t.Fatal(err)
	}
	metadata, err := LoadReleaseMetadata(config.ReleaseMetadataPath)
	if err != nil {
		t.Fatal(err)
	}
	server := New(config, totals, metadata, slog.New(slog.DiscardHandler))
	httpServer := httptest.NewServer(server)
	t.Cleanup(httpServer.Close)
	return server, httpServer
}

func do(t *testing.T, client *http.Client, method, target, body string, headers map[string]string) *http.Response {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	request, err := http.NewRequest(method, target, reader)
	if err != nil {
		t.Fatal(err)
	}
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	return response
}

func readBody(t *testing.T, response *http.Response) string {
	t.Helper()
	defer response.Body.Close()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func copyFixture(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "apiserver", name))
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(target, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return target
}
