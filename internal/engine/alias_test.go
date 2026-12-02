package engine

import (
	"path/filepath"
	"testing"

	"opensync/internal/storage"
)

func TestMountAliasesAndCryptBoundaries(t *testing.T) {
	root := t.TempDir()
	a := Mount{ID: 1, Name: "a", DriverType: "local", Config: storage.Config{"root_path": root}}
	b := Mount{ID: 2, Name: "b", DriverType: "local", Config: storage.Config{"root_path": filepath.Join(root, "inner")}}
	crypt := Mount{ID: 3, Name: "c", DriverType: "crypt", TargetMountID: 2, TargetPath: "/encoded"}
	c := InternalClient{mounts: map[string]Mount{"a": a, "b": b, "c": crypt}}
	if !c.PathsOverlap("/a/inner/encoded", "/c/photos") || c.PathsOverlap("/a/unrelated", "/c/photos") {
		t.Fatal("crypt backing overlap")
	}
	changes := map[string]string{}
	c.EachAlias(a, "/inner/File", func(m Mount, path string, unknown bool) {
		if unknown {
			t.Fatal("plain change marked unknown")
		}
		changes[m.Name] = path
	})
	if len(changes) != 1 || changes["b"] != "/File" {
		t.Fatal(changes)
	}
	c.EachAlias(crypt, "/secret", func(m Mount, path string, unknown bool) {
		if !unknown || path == "/secret" {
			t.Fatal("plaintext cache mutation crossed encrypted view")
		}
	})
}
