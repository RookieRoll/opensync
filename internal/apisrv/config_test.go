package apisrv

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

const validConfig = `
server:
  host: 127.0.0.1
  port: 8030
  public_base_url: https://auth.example.com
  signing_secret: test-signing-secret-with-32-characters
  session_ttl: 300
  max_sessions_per_ip: 10
  trust_proxy_headers: true

trust:
  api_key: trust-push-key-with-32-characters-ok

aliyun:
  client_id: app-id
  client_secret: app-secret
`

func TestLoadConfigDefaultsAndDerivedPaths(t *testing.T) {
	path := writeConfig(t, validConfig)
	config, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if config.Server.Host != "127.0.0.1" || config.Server.Port != 8030 || !config.Server.TrustProxyHeaders {
		t.Fatalf("server config = %+v", config.Server)
	}
	if config.Server.SessionTTL != 300*time.Second || config.Server.MaxSessionsPerIP != 10 {
		t.Fatalf("session defaults = %+v", config.Server)
	}
	if config.Aliyun.CallbackURL != "https://auth.example.com/v1/aliyun/callback" {
		t.Fatalf("callback = %q", config.Aliyun.CallbackURL)
	}
	if config.Aliyun.AuthorizeURL != defaultAuthorizeURL || config.Aliyun.TokenURL != defaultTokenURL ||
		config.Aliyun.QRStatusURL != defaultQRStatusURL || config.Aliyun.Scope != defaultScope {
		t.Fatalf("aliyun defaults = %+v", config.Aliyun)
	}
	if config.Aliyun.SigningSecret != config.Server.SigningSecret {
		t.Fatal("the signing secret must reach the OAuth client")
	}
	if config.TrustDatabase != filepath.Join(filepath.Dir(path), "trust.db") ||
		config.StatsDatabase != filepath.Join(filepath.Dir(path), "sync-stats.db") {
		t.Fatalf("databases = %q %q", config.TrustDatabase, config.StatsDatabase)
	}
}

func TestLoadConfigClampsAndValidates(t *testing.T) {
	tight := strings.Replace(validConfig, "session_ttl: 300", "session_ttl: 5", 1)
	if config, err := LoadConfig(writeConfig(t, tight)); err != nil || config.Server.SessionTTL != 60*time.Second {
		t.Fatalf("session_ttl clamp = %v, %v", config.Server.SessionTTL, err)
	}
	loose := strings.Replace(validConfig, "session_ttl: 300", "session_ttl: 5000", 1)
	if config, err := LoadConfig(writeConfig(t, loose)); err != nil || config.Server.SessionTTL != 1800*time.Second {
		t.Fatalf("session_ttl clamp = %v, %v", config.Server.SessionTTL, err)
	}

	cases := map[string]string{
		"no public base url":   strings.Replace(validConfig, "https://auth.example.com", "", 1),
		"https client secret":  strings.Replace(validConfig, "client_secret: app-secret", "client_secret: ''", 1),
		"short signing secret": strings.Replace(validConfig, "test-signing-secret-with-32-characters", "short", 1),
		"short api key":        strings.Replace(validConfig, "trust-push-key-with-32-characters-ok", "tiny", 1),
		"api key with space":   strings.Replace(validConfig, "trust-push-key-with-32-characters-ok", "trust-push-key-with-32-characters ok", 1),
		"insecure base url":    strings.Replace(validConfig, "https://auth.example.com", "http://auth.example.com", 1),
		"query in base url":    strings.Replace(validConfig, "https://auth.example.com", "https://auth.example.com/?x=1", 1),
	}
	for name, body := range cases {
		if _, err := LoadConfig(writeConfig(t, body)); err == nil {
			t.Fatalf("%s: invalid config was accepted", name)
		}
	}

	// Loopback HTTP is the documented local-development exception.
	loopback := strings.Replace(validConfig, "https://auth.example.com", "http://127.0.0.1:8030", 1)
	if _, err := LoadConfig(writeConfig(t, loopback)); err != nil {
		t.Fatalf("loopback config rejected: %v", err)
	}
}
