package apisrv

import (
	"os"
	"path/filepath"
	"testing"
)

func TestConfigWithoutCloudCredentials(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("server:\n  port: 8040\n"), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := LoadConfig(path)
	if err != nil || c.Server.Port != 8040 || c.Server.Host != "0.0.0.0" || c.StatsDatabase != filepath.Join(filepath.Dir(path), "sync-stats.db") {
		t.Fatalf("%+v %v", c, err)
	}
}
