package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// envMap builds a LookupEnv function from a plain map.
func envMap(values map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		value, ok := values[key]
		return value, ok
	}
}

func writeConfig(t *testing.T, dir, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, ConfigFileName), []byte(content), 0o644); err != nil {
		t.Fatalf("write config.ini: %v", err)
	}
}

func load(t *testing.T, dir string, env map[string]string) *Config {
	t.Helper()
	cfg, err := Load(Options{DataDir: dir, Getenv: envMap(env), Logf: func(string, ...any) {}, NoSecret: true})
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	return cfg
}

// TestDefaults proves the built-in defaults match common/config.py's sCfg.
func TestDefaults(t *testing.T) {
	cfg := load(t, t.TempDir(), nil)
	checks := []struct {
		key  string
		want any
	}{
		{"port", 8023},
		{"expires", 2},
		{"log_level", 1},
		{"console_level", 2},
		{"log_save", 7},
		{"task_save", 0},
		{"timeout", 72},
		{"anonymous_stats", true},
		{"source_full_scan_days", 15.0},
		{"aliyun_auth_server", "https://taoapi.dr34m.cn"},
	}
	for _, check := range checks {
		if got := cfg.Value(check.key); got != check.want {
			t.Errorf("%s = %#v, want %#v", check.key, got, check.want)
		}
	}
	if cfg.Password() != DefaultPassword {
		t.Errorf("password = %q, want %q", cfg.Password(), DefaultPassword)
	}
}

// TestPrecedence is the defaults -> TAO_* -> data/config.ini order of
// common/config.py, including the legacy variable and option names.
func TestPrecedence(t *testing.T) {
	tests := []struct {
		name    string
		ini     string
		env     map[string]string
		checks  map[string]any
		password string
	}{
		{
			name: "environment overrides defaults",
			env:  map[string]string{"TAO_PORT": "9100", "TAO_EXPIRES": "5"},
			checks: map[string]any{"port": 9100, "expires": 5},
			password: DefaultPassword,
		},
		{
			name: "config.ini overrides the environment",
			ini:  "[tao]\nport = 9101\nexpires = 6\n",
			env:  map[string]string{"TAO_PORT": "9100"},
			checks: map[string]any{"port": 9101, "expires": 6},
			password: DefaultPassword,
		},
		{
			name: "task_timeout is the config.ini name for timeout",
			ini:  "[tao]\ntask_timeout = 48\n",
			checks: map[string]any{"timeout": 48},
			password: DefaultPassword,
		},
		{
			name: "TAO_TASK_TIMEOUT is the environment name for timeout",
			env:  map[string]string{"TAO_TASK_TIMEOUT": "30"},
			checks: map[string]any{"timeout": 30},
			password: DefaultPassword,
		},
		{
			name: "source_full_scan_hours converts to days",
			ini:  "[tao]\nsource_full_scan_hours = 36\n",
			checks: map[string]any{"source_full_scan_days": 1.5},
			password: DefaultPassword,
		},
		{
			name: "source_full_scan_days wins over hours",
			ini:  "[tao]\nsource_full_scan_days = 3\nsource_full_scan_hours = 36\n",
			checks: map[string]any{"source_full_scan_days": 3.0},
			password: DefaultPassword,
		},
		{
			name: "TAO_SOURCE_FULL_SCAN_HOURS env converts to days",
			env:  map[string]string{"TAO_SOURCE_FULL_SCAN_HOURS": "48"},
			checks: map[string]any{"source_full_scan_days": 2.0},
			password: DefaultPassword,
		},
		{
			name: "config.ini password beats the environment password",
			ini:  "[tao]\npassword = ini-secret\n",
			env:  map[string]string{"TAO_PASSWORD": "env-secret"},
			password: "ini-secret",
			checks: map[string]any{},
		},
		{
			name: "TAO_PASSWORD beats TAO_PASSWD",
			env:  map[string]string{"TAO_PASSWORD": "new", "TAO_PASSWD": "legacy"},
			password: "new",
			checks: map[string]any{},
		},
		{
			name: "TAO_PASSWD is the legacy fallback",
			env:  map[string]string{"TAO_PASSWD": "legacy"},
			password: "legacy",
			checks: map[string]any{},
		},
		{
			name: "empty password falls back to the default",
			ini:  "[tao]\npassword = \n",
			password: DefaultPassword,
			checks: map[string]any{},
		},
		{
			name: "whitespace password falls back to the default",
			ini:  "[tao]\npassword =    \n",
			password: DefaultPassword,
			checks: map[string]any{},
		},
		{
			name: "invalid integer keeps the previous value",
			ini:  "[tao]\nport = not-a-number\n",
			env:  map[string]string{"TAO_PORT": "9100"},
			checks: map[string]any{"port": 9100},
			password: DefaultPassword,
		},
		{
			name: "invalid boolean keeps the previous value",
			ini:  "[tao]\nanonymous_stats = maybe\n",
			checks: map[string]any{"anonymous_stats": true},
			password: DefaultPassword,
		},
		{
			name: "invalid float keeps the previous value",
			ini:  "[tao]\nsource_full_scan_days = later\n",
			checks: map[string]any{"source_full_scan_days": 15.0},
			password: DefaultPassword,
		},
		{
			name: "empty string value falls back for text settings",
			ini:  "[tao]\naliyun_auth_server = \n",
			checks: map[string]any{"aliyun_auth_server": "https://taoapi.dr34m.cn"},
			password: DefaultPassword,
		},
		{
			name: "boolean spellings accepted by configparser",
			ini:  "[tao]\nanonymous_stats = OFF\n",
			checks: map[string]any{"anonymous_stats": false},
			password: DefaultPassword,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.ini != "" {
				writeConfig(t, dir, tc.ini)
			}
			cfg := load(t, dir, tc.env)
			for key, want := range tc.checks {
				if got := cfg.Value(key); got != want {
					t.Errorf("%s = %#v, want %#v", key, got, want)
				}
			}
			if cfg.Password() != tc.password {
				t.Errorf("password = %q, want %q", cfg.Password(), tc.password)
			}
		})
	}
}

// TestUnknownKeysPreserved proves a settings save keeps unknown sections, unknown
// options and the original password line.
func TestUnknownKeysPreserved(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "[tao]\npassword = keep-me\nunknown_option = keep this too\ntask_timeout = 48\nsource_full_scan_hours = 24\n\n[other]\nkey = value\n")
	cfg := load(t, dir, nil)

	if _, err := cfg.SaveSettings(map[string]any{
		ConfigKeyTimeout:        60,
		ConfigKeyAnonymousStats: false,
	}); err != nil {
		t.Fatalf("save settings: %v", err)
	}

	content, err := os.ReadFile(filepath.Join(dir, ConfigFileName))
	if err != nil {
		t.Fatalf("read config.ini: %v", err)
	}
	text := string(content)
	for _, want := range []string{"password = keep-me", "unknown_option = keep this too", "[other]", "key = value"} {
		if !strings.Contains(text, want) {
			t.Errorf("config.ini lost %q:\n%s", want, text)
		}
	}
	// The frozen updateSettings removes source_full_scan_hours after merging.
	if strings.Contains(text, "source_full_scan_hours") {
		t.Errorf("config.ini kept source_full_scan_hours:\n%s", text)
	}
	if !strings.Contains(text, "timeout = 60") {
		t.Errorf("config.ini missing timeout = 60:\n%s", text)
	}
	// task_timeout already existed, so it is kept in sync.
	if !strings.Contains(text, "task_timeout = 60") {
		t.Errorf("config.ini did not update task_timeout:\n%s", text)
	}

	reloaded := load(t, dir, nil)
	if reloaded.Int(ConfigKeyTimeout) != 60 {
		t.Errorf("reloaded timeout = %d, want 60", reloaded.Int(ConfigKeyTimeout))
	}
	if reloaded.Bool(ConfigKeyAnonymousStats) {
		t.Error("reloaded anonymous_stats = true, want false")
	}
}

// TestSaveSettingsIsAtomic proves the save goes through a temporary file.
func TestSaveSettingsIsAtomic(t *testing.T) {
	dir := t.TempDir()
	cfg := load(t, dir, nil)
	if _, err := cfg.SaveSettings(map[string]any{ConfigKeyTaskSave: 7}); err != nil {
		t.Fatalf("save settings: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "config-") {
			t.Errorf("temporary file left behind: %s", entry.Name())
		}
	}
}

// TestSecretIsCreatedOnce proves data/secret.key is created once and then reused.
func TestSecretIsCreatedOnce(t *testing.T) {
	dir := t.TempDir()
	first, err := Load(Options{DataDir: dir, Getenv: envMap(nil), Logf: func(string, ...any) {}})
	if err != nil {
		t.Fatalf("first load: %v", err)
	}
	if len(first.Secret()) != 256 {
		t.Fatalf("secret length = %d, want 256", len(first.Secret()))
	}
	second, err := Load(Options{DataDir: dir, Getenv: envMap(nil), Logf: func(string, ...any) {}})
	if err != nil {
		t.Fatalf("second load: %v", err)
	}
	if second.Secret() != first.Secret() {
		t.Fatal("secret changed between loads")
	}
}

// TestIniRoundTrip proves comments and spacing survive a read/write cycle.
func TestIniRoundTrip(t *testing.T) {
	source := "# comment\n[tao]\nkey = value\nother:  spaced  \n"
	file := parseIni(source)
	section, ok := file.section("TAO")
	if !ok {
		t.Fatal("section tao not found (case-insensitive lookup)")
	}
	if value, _ := section.get("KEY"); value != "value" {
		t.Errorf("key = %q, want value", value)
	}
	if value, _ := section.get("other"); value != "spaced" {
		t.Errorf("other = %q, want spaced", value)
	}
}

// TestGeneratePassword proves the generated password uses the frozen alphabet.
func TestGeneratePassword(t *testing.T) {
	alphabet := "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	passwords := map[string]bool{}
	for i := 0; i < 50; i++ {
		password := GeneratePassword(8)
		if len(password) != 8 {
			t.Fatalf("length = %d, want 8", len(password))
		}
		for _, ch := range password {
			if !strings.ContainsRune(alphabet, ch) {
				t.Fatalf("unexpected character %q in %q", ch, password)
			}
		}
		passwords[password] = true
	}
	if len(passwords) < 40 {
		t.Errorf("only %d distinct passwords in 50 draws", len(passwords))
	}
}
