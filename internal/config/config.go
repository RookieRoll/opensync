// Package config loads TaoSync server configuration with the same precedence as
// the frozen common/config.py: built-in defaults, then TAO_* environment
// variables, then the [tao] section of data/config.ini.
package config

import (
	"crypto/rand"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

const (
	DefaultPassword  = "RANDOM"
	DefaultHTTPPort  = 8023
	DefaultHTTPSPort = 8025
	ConfigFileName   = "config.ini"
	SecretKeyName    = "secret.key"
	LanguageFileName = "language.txt"
	DBFileName       = "taoSync.db"

	ConfigKeyTaskSave            = "task_save"
	ConfigKeyTimeout             = "timeout"
	ConfigKeyAliyunAuthServer    = "aliyun_auth_server"
	ConfigKeySourceFullScanDays  = "source_full_scan_days"
	ConfigKeyAnonymousStats      = "anonymous_stats"
)

type valueKind int

const (
	kindInt valueKind = iota
	kindBool
	kindFloat
	kindString
)

// serverKeys keeps the insertion order of the frozen sCfg dict, which decides
// the order in which environment variables are read.
var serverKeys = []struct {
	key  string
	kind valueKind
}{
	{"port", kindInt},
	{"expires", kindInt},
	{"log_level", kindInt},
	{"console_level", kindInt},
	{"log_save", kindInt},
	{"task_save", kindInt},
	{"timeout", kindInt},
	{"anonymous_stats", kindBool},
	{"source_full_scan_days", kindFloat},
	{"aliyun_auth_server", kindString},
}

// EditableSettings is settings.EDITABLE in frozen Python order.
var EditableSettings = []string{ConfigKeyTaskSave, ConfigKeyTimeout, ConfigKeyAliyunAuthServer,
	ConfigKeySourceFullScanDays, ConfigKeyAnonymousStats}

// Config holds the effective server configuration and the system secret.
type Config struct {
	mu        sync.RWMutex
	dataDir   string
	dbName    string
	passwdStr string
	password  string
	values    map[string]any
}

// Options controls Load; zero values reproduce the frozen layout (./data).
type Options struct {
	DataDir string
	// Getenv reports a present environment variable; nil means os.LookupEnv.
	Getenv func(string) (string, bool)
	Logf   func(format string, args ...any)
	// NoSecret skips reading/creating data/secret.key (tests that do not need it).
	NoSecret bool
}

// Load reads defaults, then TAO_* environment variables, then data/config.ini.
// It returns the effective configuration plus the plaintext password baseline
// (DefaultPassword when the administrator password is randomly generated).
func Load(opts Options) (*Config, error) {
	dataDir := opts.DataDir
	if dataDir == "" {
		dataDir = "data"
	}
	getenv := opts.Getenv
	if getenv == nil {
		getenv = os.LookupEnv
	}
	logf := opts.Logf
	if logf == nil {
		logf = log.Printf
	}
	c := &Config{dataDir: dataDir, dbName: filepath.Join(dataDir, DBFileName), values: map[string]any{}}

	if !opts.NoSecret {
		secret, err := readOrCreateSecret(filepath.Join(dataDir, SecretKeyName))
		if err != nil {
			return nil, err
		}
		c.passwdStr = secret
	}

	// Frozen Python: the environment password wins, TAO_PASSWD is the legacy name.
	password := DefaultPassword
	if v, ok := lookupEnv(getenv, "TAO_PASSWORD"); ok {
		password = v
	} else if v, ok := lookupEnv(getenv, "TAO_PASSWD"); ok {
		password = v
	}

	for _, item := range serverKeys {
		c.values[item.key] = defaultFor(item.key)
	}
	for _, item := range serverKeys {
		envKey := "TAO_" + strings.ToUpper(item.key)
		if item.key == ConfigKeyTimeout {
			// The frozen variable name is TAO_TASK_TIMEOUT.
			envKey = "TAO_TASK_TIMEOUT"
		}
		value, ok := lookupEnv(getenv, envKey)
		if item.key == ConfigKeySourceFullScanDays && !ok {
			if hours, hasHours := lookupEnv(getenv, "TAO_SOURCE_FULL_SCAN_HOURS"); hasHours {
				if parsed, err := strconv.ParseFloat(strings.TrimSpace(hours), 64); err == nil {
					c.values[item.key] = parsed / 24
				} else {
					logf("环境变量读取失败_/_Invalid environment setting: %s", "TAO_SOURCE_FULL_SCAN_HOURS")
				}
			}
			continue
		}
		if !ok {
			continue
		}
		parsed, err := readValue(item.key, item.kind, value, c.values[item.key])
		if err != nil {
			logf("环境变量读取失败_/_Invalid environment setting: %s", envKey)
			continue
		}
		c.values[item.key] = parsed
	}

	iniPath := filepath.Join(dataDir, ConfigFileName)
	if content, err := os.ReadFile(iniPath); err == nil {
		file := parseIni(string(content))
		if tao, ok := file.section("tao"); ok {
			if v, hasPassword := tao.get("password"); hasPassword {
				password = v
			}
			for _, item := range serverKeys {
				option := item.key
				if item.key == ConfigKeyTimeout {
					if _, ok := tao.get("task_timeout"); ok {
						option = "task_timeout"
					}
				} else if item.key == ConfigKeySourceFullScanDays {
					if _, ok := tao.get(item.key); !ok {
						option = "source_full_scan_hours"
					}
				}
				raw, ok := tao.get(option)
				if !ok {
					continue
				}
				parsed, err := readValue(item.key, item.kind, raw, c.values[item.key])
				if err != nil {
					logf("配置项读取失败_/_Invalid config setting: %s", option)
					continue
				}
				if option == "source_full_scan_hours" {
					if number, isNumber := parsed.(float64); isNumber {
						parsed = number / 24
					}
				}
				c.values[item.key] = parsed
			}
		}
	} else if !os.IsNotExist(err) {
		logf("配置文件读取失败，将使用环境变量或默认配置_/_config.ini read error: %T", err)
	}

	if strings.TrimSpace(password) == "" {
		password = DefaultPassword
	}
	c.password = password
	return c, nil
}

func lookupEnv(getenv func(string) (string, bool), key string) (string, bool) {
	// The frozen implementation uses os.getenv and cannot distinguish unset from
	// empty, so an empty TAO_PORT counts as an invalid setting, not as "unset".
	return getenv(key)
}

func defaultFor(key string) any {
	switch key {
	case "port":
		return DefaultHTTPPort
	case "expires":
		return 2
	case "log_level":
		return 1
	case "console_level":
		return 2
	case "log_save":
		return 7
	case ConfigKeyTaskSave:
		return 0
	case ConfigKeyTimeout:
		return 72
	case ConfigKeyAnonymousStats:
		return true
	case ConfigKeySourceFullScanDays:
		return 15.0
	case ConfigKeyAliyunAuthServer:
		return "https://taoapi.dr34m.cn"
	}
	return nil
}

// readValue mirrors the nested readValue() helper of common/config.py.
func readValue(key string, kind valueKind, raw string, fallback any) (any, error) {
	switch kind {
	case kindBool:
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "1", "yes", "true", "on":
			return true, nil
		case "0", "no", "false", "off":
			return false, nil
		}
		return nil, fmt.Errorf("invalid boolean")
	case kindFloat:
		value, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
		if err != nil {
			return nil, err
		}
		return value, nil
	case kindInt:
		value, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil {
			return nil, err
		}
		return value, nil
	default:
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return fallback, nil
		}
		return trimmed, nil
	}
}

// DataDir returns the data directory used by this configuration.
func (c *Config) DataDir() string { return c.dataDir }

// DBPath returns data/taoSync.db under the configured data directory.
func (c *Config) DBPath() string { return c.dbName }

// Secret returns the system secret (data/secret.key content).
func (c *Config) Secret() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.passwdStr
}

// Password returns the configured administrator password, or DefaultPassword
// when the first start must generate one.
func (c *Config) Password() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.password
}

// Value returns one server setting by name.
func (c *Config) Value(key string) any {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.values[key]
}

// Int returns a server setting as an int, or 0 when absent.
func (c *Config) Int(key string) int {
	switch v := c.Value(key).(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	}
	return 0
}

// Float returns a server setting as a float64, or 0 when absent.
func (c *Config) Float(key string) float64 {
	switch v := c.Value(key).(type) {
	case float64:
		return v
	case int:
		return float64(v)
	}
	return 0
}

// Bool returns a server setting as a bool.
func (c *Config) Bool(key string) bool {
	value, _ := c.Value(key).(bool)
	return value
}

// Str returns a server setting as a string.
func (c *Config) Str(key string) string {
	value, _ := c.Value(key).(string)
	return value
}

// Port returns the HTTP port.
func (c *Config) Port() int { return c.Int("port") }

// Expires returns the session cookie lifetime in days.
func (c *Config) Expires() int { return c.Int("expires") }

// Editable returns the editable settings subset (frozen getSettings()).
func (c *Config) Editable() map[string]any {
	c.mu.RLock()
	defer c.mu.RUnlock()
	result := make(map[string]any, len(EditableSettings))
	for _, key := range EditableSettings {
		result[key] = c.values[key]
	}
	return result
}

// Apply overwrites already validated settings in memory.
func (c *Config) Apply(values map[string]any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for key, value := range values {
		if _, ok := c.values[key]; ok || isEditable(key) {
			c.values[key] = value
		}
	}
}

func isEditable(key string) bool {
	for _, item := range EditableSettings {
		if item == key {
			return true
		}
	}
	return false
}

// SaveSettings validates nothing; it writes the given settings into
// data/config.ini with a temp file + rename and applies them in memory.
func (c *Config) SaveSettings(values map[string]any) (map[string]any, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	merged := make(map[string]any, len(EditableSettings))
	for _, key := range EditableSettings {
		if value, ok := values[key]; ok {
			merged[key] = value
		} else {
			merged[key] = c.values[key]
		}
	}
	iniPath := filepath.Join(c.dataDir, ConfigFileName)
	file := newIniFile()
	if content, err := os.ReadFile(iniPath); err == nil {
		file = parseIni(string(content))
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	tao := file.ensureSection("tao")
	for _, key := range EditableSettings {
		tao.set(key, pythonString(merged[key]))
	}
	tao.remove("source_full_scan_hours")
	if _, ok := tao.get("task_timeout"); ok {
		tao.set("task_timeout", pythonString(merged[ConfigKeyTimeout]))
	}
	if err := writeFileAtomic(iniPath, file.bytes()); err != nil {
		return nil, err
	}
	for key, value := range merged {
		c.values[key] = value
	}
	return merged, nil
}

// writeFileAtomic writes through a temporary file in the same directory and
// renames it into place, matching config.updateSettings().
func writeFileAtomic(path string, content []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "config-*.ini")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(content); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

const passwdAlphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

// GeneratePassword returns a cryptographically secure password of the frozen
// alphabet (string.ascii_letters + string.digits).
func GeneratePassword(length int) string {
	buf := make([]byte, length)
	out := make([]byte, length)
	if _, err := rand.Read(buf); err != nil {
		panic(err)
	}
	for i, b := range buf {
		out[i] = passwdAlphabet[int(b)%len(passwdAlphabet)]
	}
	return string(out)
}

// readOrCreateSecret mirrors commonUtils.readOrSet for data/secret.key.
func readOrCreateSecret(path string) (string, error) {
	if content, err := os.ReadFile(path); err == nil {
		return string(content), nil
	} else if !os.IsNotExist(err) {
		return "", err
	}
	secret := GeneratePassword(256)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, []byte(secret), 0o644); err != nil {
		return "", err
	}
	return secret, nil
}
