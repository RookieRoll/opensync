// Package settings holds TaoSync's runtime language state and message catalogue,
// replacing common/locales.py + common/LNG.py.
//
// The release executable carries the bundled catalogue and supports local overrides.
package settings

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"opensync/locales"
)

const (
	// DefaultLang is locales.defaultLang.
	DefaultLang = "zh_CN"
	// LanguageFile is where the administrator's language choice is persisted
	// (common/LNG.py fileName).
	LanguageFile = "data/language.txt"

	// KeySuccess is the message key used by every successful result.
	KeySuccess = "success"
	// KeyNotImplemented is emitted by every action this build has not implemented.
	KeyNotImplemented = "not_implemented"
)

// notImplemented carries the message for the not_implemented key. The key is new
// in the Go implementation, so it lives here instead of locales/*.yaml (which stays
// a frozen-baseline asset owned by the retired Python version).
var notImplemented = map[string]string{
	"zh_CN": "尚未实现：{action}（本构建缺少该功能）",
	"en":    "Not implemented in this build: {action}",
}

// Catalogue holds the parsed locale files.
type Catalogue struct {
	mu     sync.RWMutex
	byLang map[string]map[string]any
	// dir is the directory the catalogue was loaded from.
	dir string
}

// defaultCatalogue is the process-wide catalogue used where no request language
// exists (start-up logs and stored-reason rendering).
var (
	defaultCatalogue   *Catalogue
	defaultCatalogueMu sync.Mutex
)

// DefaultCatalogue returns the catalogue loaded from ./locales, loading it once.
// It exists so a stored retry reason can be translated outside a request; the
// fallback keeps a missing directory from panicking at render time.
func DefaultCatalogue() *Catalogue {
	defaultCatalogueMu.Lock()
	defer defaultCatalogueMu.Unlock()
	if defaultCatalogue == nil {
		catalogue, err := LoadCatalogue("")
		if err != nil {
			catalogue = &Catalogue{byLang: map[string]map[string]any{DefaultLang: map[string]any{}}}
		}
		defaultCatalogue = catalogue
	}
	return defaultCatalogue
}

// SetDefaultCatalogue overrides the process-wide catalogue (start-up wiring and
// tests that use a fixtures directory).
func SetDefaultCatalogue(catalogue *Catalogue) {
	defaultCatalogueMu.Lock()
	defer defaultCatalogueMu.Unlock()
	defaultCatalogue = catalogue
}

// LoadCatalogue reads every *.yaml in dir; dir defaults to ./locales.
func LoadCatalogue(dir string) (*Catalogue, error) {
	if dir == "" {
		dir = "locales"
	}
	var files fs.FS = os.DirFS(dir)
	entries, err := fs.ReadDir(files, ".")
	if errors.Is(err, fs.ErrNotExist) && filepath.Clean(dir) == "locales" {
		files = locales.Files
		entries, err = fs.ReadDir(files, ".")
	}
	if err != nil {
		return nil, fmt.Errorf("read locales: %w", err)
	}
	c := &Catalogue{byLang: map[string]map[string]any{}, dir: dir}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".yaml") {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	for _, name := range names {
		content, readErr := fs.ReadFile(files, name)
		if readErr != nil {
			return nil, readErr
		}
		c.byLang[strings.TrimSuffix(name, ".yaml")] = parseFlatYAML(string(content))
	}
	if _, ok := c.byLang[DefaultLang]; !ok {
		return nil, errors.New("no default language " + DefaultLang)
	}
	return c, nil
}

// Dir reports where the catalogue was loaded from.
func (c *Catalogue) Dir() string { return c.dir }

// Normalize maps an Accept-Language value or stored name to a catalogue key.
// Mirrors common/locales.py normalize_lang + getOrSetDefaultLang.
func (c *Catalogue) Normalize(lang string) string {
	if lang == "" {
		return DefaultLang
	}
	value := strings.TrimSpace(strings.Split(strings.Split(lang, ",")[0], ";")[0])
	if value == "" {
		return DefaultLang
	}
	value = strings.ReplaceAll(value, "-", "_")
	switch strings.ToLower(value) {
	case "zh":
		return "zh_CN"
	case "zh_cn", "zh_hans", "zh_hans_cn", "chinese (simplified)_china":
		return "zh_CN"
	case "eng", "en", "en_us", "english_united states":
		return "en"
	}
	lower := strings.ToLower(value)
	if strings.HasPrefix(lower, "zh") {
		return "zh_CN"
	}
	if strings.HasPrefix(lower, "en") {
		return "en"
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if _, ok := c.byLang[value]; ok {
		return value
	}
	if base := strings.Split(value, "_")[0]; base != value {
		if _, ok := c.byLang[base]; ok {
			return base
		}
	}
	return DefaultLang
}

// Text resolves one key for one language, falling back to the default language
// and finally to the key itself (common/locales.py t()).
func (c *Catalogue) Text(lang, key string) string {
	lang = c.Normalize(lang)
	c.mu.RLock()
	defer c.mu.RUnlock()
	if value, ok := c.byLang[lang][key]; ok {
		if text, isText := value.(string); isText {
			return text
		}
	}
	if value, ok := c.byLang[DefaultLang][key]; ok {
		if text, isText := value.(string); isText {
			return text
		}
	}
	if key == KeyNotImplemented {
		if text, ok := notImplemented[lang]; ok {
			return text
		}
		return notImplemented[DefaultLang]
	}
	return key
}

// TaskStatus resolves an entry in the ordered task_status locale list.
func (c *Catalogue) TaskStatus(lang string, status int64) string {
	lang = c.Normalize(lang)
	c.mu.RLock()
	defer c.mu.RUnlock()
	for _, key := range []string{lang, DefaultLang} {
		values, _ := c.byLang[key]["task_status"].([]any)
		if status >= 0 && status < int64(len(values)) {
			if s, ok := values[status].(string); ok {
				return s
			}
		}
	}
	return strconv.FormatInt(status, 10)
}

// Format resolves a key and applies Python-style str.format placeholders: "{}"
// positional fields, "{0}" indexed fields and "{name}" keyword fields.
//
// Messages in locales/*.yaml use both styles (for example "启动成功：{url}" and
// "已为 admin 生成随机密码：{}"), so positional values are also bound to the
// keyword names each message uses when FormatPositional is called.
func (c *Catalogue) Format(lang, key string, positional []any, named map[string]any) string {
	return format(c.Text(lang, key), positional, named)
}

// FormatPositional resolves a key and fills placeholders positionally, binding the
// first positional values to any keyword names the message contains.
func (c *Catalogue) FormatPositional(lang, key string, positional ...any) string {
	template := c.Text(lang, key)
	return format(template, positional, positionalNames(template, positional))
}

// positionalNames maps the keyword fields of a template onto positional values in
// order of first appearance, so one call site can satisfy both "{url}" and "{}".
func positionalNames(template string, positional []any) map[string]any {
	if len(positional) == 0 {
		return nil
	}
	named := map[string]any{}
	next := 0
	for i := 0; i < len(template); i++ {
		if template[i] != '{' {
			continue
		}
		end := strings.IndexByte(template[i:], '}')
		if end < 0 {
			break
		}
		field := template[i+1 : i+end]
		i += end
		if field == "" || isIndexField(field) {
			next++
			continue
		}
		if next < len(positional) {
			named[field] = positional[next]
			next++
		}
	}
	return named
}

func isIndexField(field string) bool {
	if field == "" {
		return true
	}
	for i := 0; i < len(field); i++ {
		if field[i] < '0' || field[i] > '9' {
			return false
		}
	}
	return true
}

func format(template string, positional []any, named map[string]any) string {
	var b strings.Builder
	next := 0
	for i := 0; i < len(template); i++ {
		ch := template[i]
		if ch != '{' {
			b.WriteByte(ch)
			continue
		}
		// "{{" and "}}" are literal braces in str.format.
		if i+1 < len(template) && template[i+1] == '{' {
			b.WriteByte('{')
			i++
			continue
		}
		end := strings.IndexByte(template[i:], '}')
		if end < 0 {
			b.WriteByte(ch)
			continue
		}
		field := template[i+1 : i+end]
		switch {
		case field == "":
			if next < len(positional) {
				b.WriteString(toString(positional[next]))
				next++
			}
		case isIndexField(field):
			index, err := strconv.Atoi(field)
			if err == nil && index >= 0 && index < len(positional) {
				b.WriteString(toString(positional[index]))
			}
		default:
			if named != nil {
				if value, ok := named[field]; ok {
					b.WriteString(toString(value))
					break
				}
			}
			// An unbound keyword field keeps its braces so the gap is visible.
			b.WriteString(template[i : i+end+1])
		}
		i += end
	}
	return b.String()
}

func toString(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case nil:
		return "None"
	case bool:
		if v {
			return "True"
		}
		return "False"
	default:
		return fmt.Sprint(v)
	}
}

// LanguageStore owns the administrator's language choice (common/LNG.py).
type LanguageStore struct {
	catalogue *Catalogue
	mu        sync.RWMutex
	current   string
	loaded    bool
}

// NewLanguageStore returns a store reading data/language.txt on first use.
func NewLanguageStore(catalogue *Catalogue) *LanguageStore {
	return &LanguageStore{catalogue: catalogue}
}

// Catalogue exposes the message catalogue.
func (s *LanguageStore) Catalogue() *Catalogue { return s.catalogue }

// Get returns the configured language, creating data/language.txt when missing.
func (s *LanguageStore) Get() string {
	s.mu.RLock()
	if s.loaded {
		value := s.current
		s.mu.RUnlock()
		return value
	}
	s.mu.RUnlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loaded {
		return s.current
	}
	raw, err := readOrSet(LanguageFile, DefaultLang)
	if err != nil {
		raw = DefaultLang
	}
	s.current = s.catalogue.Normalize(raw)
	// The frozen implementation rewrites the file with the normalized value.
	_ = writeFile(LanguageFile, s.current)
	s.loaded = true
	return s.current
}

// Set stores a new language choice and returns the normalized value.
func (s *LanguageStore) Set(lang string) string {
	normalized := s.catalogue.Normalize(lang)
	s.mu.Lock()
	s.current = normalized
	s.loaded = true
	s.mu.Unlock()
	_ = writeFile(LanguageFile, normalized)
	return normalized
}

func readOrSet(path, fallback string) (string, error) {
	content, err := os.ReadFile(path)
	if err == nil {
		return string(content), nil
	}
	if !os.IsNotExist(err) {
		return fallback, err
	}
	if writeErr := writeFile(path, fallback); writeErr != nil {
		return fallback, writeErr
	}
	return fallback, nil
}

func writeFile(path, content string) error {
	return os.WriteFile(path, []byte(content), 0o644)
}

// parseFlatYAML reads the flat "key: value" files used by locales/*.yaml,
// including the one block list (task_status). It intentionally supports only the
// subset those files use.
func parseFlatYAML(content string) map[string]any {
	data := map[string]any{}
	currentList := ""
	for _, raw := range strings.Split(content, "\n") {
		line := strings.TrimRight(raw, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.HasPrefix(trimmed, "- ") && currentList != "" {
			if list, ok := data[currentList].([]any); ok {
				data[currentList] = append(list, parseScalar(strings.TrimSpace(trimmed[2:])))
			}
			continue
		}
		if strings.HasPrefix(line, " ") || !strings.Contains(line, ":") {
			continue
		}
		key, value, _ := strings.Cut(line, ":")
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		if value == "" {
			data[key] = []any{}
			currentList = key
			continue
		}
		currentList = ""
		data[key] = parseScalar(value)
	}
	return data
}

func parseScalar(value string) any {
	if len(value) >= 2 {
		if (value[0] == '"' && value[len(value)-1] == '"') || (value[0] == '\'' && value[len(value)-1] == '\'') {
			inner := value[1 : len(value)-1]
			if value[0] == '"' {
				if unquoted, err := strconv.Unquote(value); err == nil {
					return unquoted
				}
			}
			return strings.ReplaceAll(inner, "''", "'")
		}
	}
	switch value {
	case "true", "True":
		return true
	case "false", "False":
		return false
	}
	return value
}
