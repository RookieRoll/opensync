package config

// Minimal ConfigParser-compatible INI reader/writer.
//
// Reading follows configparser defaults: section names and option names are
// lower-cased, '=' and ':' both delimit, indented lines continue the previous
// value, '#'/';' start a comment, blank values read as "". Writing reproduces
// ConfigParser.write output ("[section]\n" + "key = value\n" + "\n"), which
// keeps unknown sections and unknown keys intact across a settings save.
//
// Deviation from the frozen implementation (documented in NOTES-w1.md):
// common/config.py reads data/config.ini with BasicInterpolation enabled, so a
// value containing a bare '%' makes it discard the whole file. We always read
// values verbatim.

import (
	"fmt"
	"strconv"
	"strings"
)

type iniSection struct {
	name   string
	order  []string
	values map[string]string
}

type iniFile struct {
	order    []string
	sections map[string]*iniSection
}

func newIniFile() *iniFile {
	return &iniFile{sections: map[string]*iniSection{}}
}

func (f *iniFile) section(name string) (*iniSection, bool) {
	sec, ok := f.sections[strings.ToLower(name)]
	return sec, ok
}

func (f *iniFile) ensureSection(name string) *iniSection {
	if sec, ok := f.section(name); ok {
		return sec
	}
	sec := &iniSection{name: strings.ToLower(name), values: map[string]string{}}
	f.order = append(f.order, sec.name)
	f.sections[sec.name] = sec
	return sec
}

func (s *iniSection) get(key string) (string, bool) {
	v, ok := s.values[strings.ToLower(key)]
	return v, ok
}

func (s *iniSection) set(key, value string) {
	key = strings.ToLower(key)
	if _, ok := s.values[key]; !ok {
		s.order = append(s.order, key)
	}
	s.values[key] = value
}

func (s *iniSection) remove(key string) {
	key = strings.ToLower(key)
	if _, ok := s.values[key]; !ok {
		return
	}
	delete(s.values, key)
	for i, item := range s.order {
		if item == key {
			s.order = append(s.order[:i], s.order[i+1:]...)
			break
		}
	}
}

func parseIni(content string) *iniFile {
	file := newIniFile()
	var current *iniSection
	var lastKey string
	for _, raw := range strings.Split(content, "\n") {
		line := strings.TrimRight(raw, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ";") {
			continue
		}
		if strings.HasPrefix(trimmed, "[") {
			if end := strings.Index(trimmed, "]"); end > 0 {
				current = file.ensureSection(trimmed[1:end])
				lastKey = ""
				continue
			}
		}
		indented := line != "" && (line[0] == ' ' || line[0] == '\t')
		if indented && current != nil && lastKey != "" {
			current.values[lastKey] += "\n" + trimmed
			continue
		}
		if current == nil {
			continue
		}
		cut := len(line)
		for _, delim := range []byte{'=', ':'} {
			if i := strings.IndexByte(line, delim); i >= 0 && i < cut {
				cut = i
			}
		}
		if cut == len(line) {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(line[:cut]))
		if key == "" {
			continue
		}
		current.set(key, strings.TrimSpace(line[cut+1:]))
		lastKey = key
	}
	return file
}

func (f *iniFile) bytes() []byte {
	var b strings.Builder
	for _, name := range f.order {
		sec := f.sections[name]
		b.WriteString("[" + sec.name + "]\n")
		for _, key := range sec.order {
			b.WriteString(key + " = " + sec.values[key] + "\n")
		}
		b.WriteString("\n")
	}
	return []byte(b.String())
}

// pythonString renders a settings value the way Python's str() would, so a
// saved file reads back identically through readValue().
func pythonString(value any) string {
	switch v := value.(type) {
	case bool:
		if v {
			return "True"
		}
		return "False"
	case float64:
		text := strconv.FormatFloat(v, 'g', -1, 64)
		if !strings.ContainsAny(text, ".eEn") {
			text += ".0"
		}
		return text
	case int:
		return fmt.Sprintf("%d", v)
	case int64:
		return fmt.Sprintf("%d", v)
	default:
		return fmt.Sprint(v)
	}
}
