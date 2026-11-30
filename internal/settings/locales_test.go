package settings

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const localesDir = "../../locales"

func loadCatalogue(t *testing.T) *Catalogue {
	t.Helper()
	catalogue, err := LoadCatalogue(localesDir)
	if err != nil {
		t.Fatalf("load catalogue: %v", err)
	}
	return catalogue
}

// TestNormalize covers common/locales.py normalize_lang for the values browsers
// and older clients send.
func TestNormalize(t *testing.T) {
	catalogue := loadCatalogue(t)
	cases := map[string]string{
		"":                          DefaultLang,
		"zh-CN":                     "zh_CN",
		"zh":                        "zh_CN",
		"zh-Hans-CN":                "zh_CN",
		"zh-CN,zh;q=0.9,en;q=0.8":   "zh_CN",
		"en":                        "en",
		"en-US":                     "en",
		"eng":                       "en",
		"en-GB,en;q=0.9":            "en",
		"Chinese (Simplified)_China": "zh_CN",
		"fr":                        DefaultLang,
		"ja-JP":                     DefaultLang,
	}
	for input, want := range cases {
		if got := catalogue.Normalize(input); got != want {
			t.Errorf("Normalize(%q) = %q, want %q", input, got, want)
		}
	}
}

// TestText proves both languages resolve the same keys and unknown keys fall back
// to the key itself (locales.t).
func TestText(t *testing.T) {
	catalogue := loadCatalogue(t)
	if got := catalogue.Text("zh_CN", KeySuccess); got != "操作成功" {
		t.Errorf("zh success = %q", got)
	}
	if got := catalogue.Text("en", KeySuccess); got != "Success" {
		t.Errorf("en success = %q", got)
	}
	if got := catalogue.Text("en", "totally_unknown_key"); got != "totally_unknown_key" {
		t.Errorf("unknown key = %q, want the key itself", got)
	}
}

// TestKeyParity proves every key exists in both locale files, so a message can
// never silently fall back to the other language.
func TestKeyParity(t *testing.T) {
	catalogue := loadCatalogue(t)
	zh := catalogue.byLang["zh_CN"]
	en := catalogue.byLang["en"]
	for key := range zh {
		if _, ok := en[key]; !ok {
			t.Errorf("key %q exists in zh_CN but not in en", key)
		}
	}
	for key := range en {
		if _, ok := zh[key]; !ok {
			t.Errorf("key %q exists in en but not in zh_CN", key)
		}
	}
}

// TestFormat covers Python-style str.format placeholders used by the messages.
func TestFormat(t *testing.T) {
	catalogue := loadCatalogue(t)
	got := catalogue.FormatPositional("zh_CN", "running_success", "http://x/")
	if got != "启动成功：http://x/" {
		t.Errorf("positional format = %q", got)
	}
	// Named placeholders (e.g. network.codeErr {code}) also resolve.
	catalogue.mu.Lock()
	catalogue.byLang["en"]["__test_named"] = "code {code} of {0}"
	catalogue.byLang[DefaultLang]["__test_named"] = "code {code} of {0}"
	catalogue.mu.Unlock()
	got = catalogue.Format("en", "__test_named", []any{"first"}, map[string]any{"code": 404})
	if got != "code 404 of first" {
		t.Errorf("named format = %q", got)
	}
}

// TestNotImplementedIsLocalized proves the new key has both languages.
func TestNotImplementedIsLocalized(t *testing.T) {
	catalogue := loadCatalogue(t)
	zh := catalogue.FormatPositional("zh_CN", KeyNotImplemented, "GET /x")
	en := catalogue.FormatPositional("en", KeyNotImplemented, "GET /x")
	if zh == en {
		t.Fatalf("not-implemented text is not localized: %q", zh)
	}
	for _, text := range []string{zh, en} {
		if len(text) == 0 {
			t.Fatal("empty not-implemented text")
		}
		if !strings.Contains(text, "GET /x") {
			t.Errorf("placeholder not filled: %q", text)
		}
	}
}

// TestLanguageStorePersists proves the choice is written to data/language.txt.
func TestLanguageStorePersists(t *testing.T) {
	catalogue := loadCatalogue(t)
	previous, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "data"), 0o755); err != nil {
		t.Fatalf("create data dir: %v", err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(previous) })

	store := NewLanguageStore(catalogue)
	if got := store.Get(); got != DefaultLang {
		t.Fatalf("fresh store = %q, want %q", got, DefaultLang)
	}
	content, err := os.ReadFile(LanguageFile)
	if err != nil {
		t.Fatalf("language file not created: %v", err)
	}
	if string(content) != DefaultLang {
		t.Fatalf("language file = %q, want %q", content, DefaultLang)
	}
	if got := store.Set("en-US"); got != "en" {
		t.Fatalf("Set(en-US) = %q, want en", got)
	}
	reloaded := NewLanguageStore(catalogue)
	if got := reloaded.Get(); got != "en" {
		t.Fatalf("reloaded store = %q, want en", got)
	}
}

// TestParseFlatYAML covers the one block list the locale files carry.
func TestParseFlatYAML(t *testing.T) {
	data := parseFlatYAML("key: value\nquoted: \"has: colon\"\nflag: true\nlist:\n  - one\n  - two\n")
	if data["key"] != "value" {
		t.Errorf("key = %#v", data["key"])
	}
	if data["quoted"] != "has: colon" {
		t.Errorf("quoted = %#v", data["quoted"])
	}
	if data["flag"] != true {
		t.Errorf("flag = %#v", data["flag"])
	}
	list, ok := data["list"].([]any)
	if !ok || len(list) != 2 || list[0] != "one" || list[1] != "two" {
		t.Errorf("list = %#v", data["list"])
	}
}

// TestMissingCatalogueFails proves a missing locales directory is a start-up error
// rather than silently empty messages.
func TestMissingCatalogueFails(t *testing.T) {
	if _, err := LoadCatalogue(filepath.Join(t.TempDir(), "nope")); err == nil {
		t.Fatal("expected an error for a missing locales directory")
	}
}
