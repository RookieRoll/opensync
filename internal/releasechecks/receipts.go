package releasechecks

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"taosync/internal/trustmanifest"
)

// Receipt is one CI publish receipt: the source that accepted an upload and the
// versions it now holds. PresentVersions is only meaningful for sources (R2)
// that prune old versions and therefore have to state what survived.
type Receipt struct {
	Source          string
	Version         string
	PresentVersions []string
	HasPresent      bool
}

// LoadPublishReceipts reads every *.json receipt in dir in file-name order.
// A missing directory yields no receipts; a malformed receipt is an error, like
// the frozen script.
func LoadPublishReceipts(dir string) ([]Receipt, error) {
	if dir == "" {
		return nil, nil
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return nil, nil
	}
	names, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return nil, err
	}
	sort.Strings(names)
	receipts := []Receipt{}
	for _, name := range names {
		raw, err := os.ReadFile(name)
		if err != nil {
			return nil, err
		}
		var value map[string]any
		if err := json.Unmarshal(raw, &value); err != nil {
			return nil, fmt.Errorf("%s: %w", filepath.Base(name), err)
		}
		if value == nil {
			continue
		}
		source, _ := value["source"].(string)
		version, _ := value["version"].(string)
		if !trustmanifest.IsLabel(source) || strings.EqualFold(source, "auto") ||
			!trustmanifest.IsLabel(version) {
			continue
		}
		receipt := Receipt{Source: source, Version: version}
		if present, ok := value["presentVersions"].([]any); ok {
			receipt.HasPresent = true
			receipt.PresentVersions = []string{}
			for _, item := range present {
				if text, ok := item.(string); ok && trustmanifest.IsLabel(text) {
					receipt.PresentVersions = append(receipt.PresentVersions, text)
				}
			}
		}
		receipts = append(receipts, receipt)
	}
	return receipts, nil
}
