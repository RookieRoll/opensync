package storage

import (
	"errors"
	"io/fs"
	"strings"
	"testing"
)

func TestRemoteDriverConfigValidation(t *testing.T) {
	if _, err := NewFTPDriver(Config{}); err == nil {
		t.Fatal("ftp without a host must fail")
	}
	ftp, err := NewFTPDriver(Config{"host": "example.invalid", "root_path": "/pub"})
	if err != nil {
		t.Fatalf("ftp driver: %v", err)
	}
	if ftp.username != "anonymous" {
		t.Fatalf("default ftp user = %q", ftp.username)
	}
	if target, err := ftp.path("/a/b"); err != nil || target != "/pub/a/b" {
		t.Fatalf("ftp path = %q, %v", target, err)
	}
	if _, err := ftp.path("/../escape"); !errors.Is(err, ErrPathDenied) {
		t.Fatalf("ftp traversal error = %v", err)
	}
	zeroTimeout, err := NewFTPDriver(Config{"host": "h", "tls": true, "timeout": 0, "port": 0})
	if err != nil {
		t.Fatalf("zero timeout must fall back to the default: %v", err)
	}
	if zeroTimeout.timeout.Seconds() != 60 {
		t.Fatalf("default ftp timeout = %s", zeroTimeout.timeout)
	}

	if _, err := NewSMBDriver(Config{"host": "h"}); err == nil {
		t.Fatal("smb without a share must fail")
	}
	smb, err := NewSMBDriver(Config{"server": "h", "share": "\\docs\\", "root_path": "team"})
	if err != nil {
		t.Fatalf("smb driver: %v", err)
	}
	if smb.share != "docs" {
		t.Fatalf("smb share = %q", smb.share)
	}
	if target, err := smb.path("/a/b"); err != nil || target != "team/a/b" {
		t.Fatalf("smb path = %q, %v", target, err)
	}

	if _, err := NewSFTPDriver(Config{"host": "h"}); err == nil {
		t.Fatal("sftp without a user must fail")
	}
	if _, err := NewSFTPDriver(Config{"host": "h", "username": "u"}); err == nil {
		t.Fatal("sftp without credentials must fail")
	}
}

func TestDriverRegistryRejectsUnknownAndKeepsSecrets(t *testing.T) {
	if _, err := CreateDriver("nope", Config{}); err == nil {
		t.Fatal("unknown driver type must fail")
	}
	if _, err := CreateDriver("crypt", Config{}); err == nil {
		t.Fatal("crypt needs a backing driver")
	}
	types := DriverTypes()
	if len(types) != 6 || types[5] != "crypt" {
		t.Fatalf("driver types = %v", types)
	}
	secrets := SecretFields()
	for _, driverType := range []string{"smb", "ftp", "sftp", "aliyun"} {
		if len(secrets[driverType]) == 0 {
			t.Fatalf("%s must declare secret fields", driverType)
		}
	}
	for _, value := range []string{"Password", "PASSWORD"} {
		_ = value
	}
	for _, row := range secrets["sftp"] {
		if strings.ToLower(row) == "password" {
			return
		}
	}
	t.Fatal("sftp password field missing")
}

func TestConfigAccessors(t *testing.T) {
	config := Config{"text": " v ", "number": float64(21), "flag": true, "zero": int64(0), "empty": ""}
	if config.String("missing", "text") != " v " {
		t.Fatalf("string accessor = %q", config.String("missing", "text"))
	}
	if config.Int(9, "number") != 21 || config.Int(9, "zero") != 0 || config.Int(9, "missing") != 9 {
		t.Fatal("int accessor")
	}
	if !config.Bool("flag") || config.Bool("missing") {
		t.Fatal("bool accessor")
	}
	if !config.Has("empty") || config.Has("missing") {
		t.Fatal("has accessor")
	}
	if _, err := NormalizePath("../x", true); !errors.Is(err, ErrPathDenied) {
		t.Fatalf("normalize traversal error = %v", err)
	}
	if _, err := NormalizePath("/", false); !errors.Is(err, ErrPathDenied) {
		t.Fatalf("root rejection = %v", err)
	}
	if _, err := ChildPath("/a", "b/c"); !errors.Is(err, ErrInvalidName) {
		t.Fatalf("child path name error = %v", err)
	}
	if parent, name := SplitPath("/a/b"); parent != "/a" || name != "b" {
		t.Fatalf("split = %q %q", parent, name)
	}
	if parent, name := SplitPath("/b"); parent != "/" || name != "b" {
		t.Fatalf("root split = %q %q", parent, name)
	}
	if err := ValidateName("ok.txt"); err != nil {
		t.Fatalf("valid name: %v", err)
	}
	if !IsNotExist(errorf("%w: x", fs.ErrNotExist)) {
		t.Fatal("IsNotExist")
	}
}
