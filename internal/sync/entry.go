package sync

// Entry is one scanned source or target child, the frozen detail shape. Path is
// relative to the compared root without a leading slash; directories carry no
// trailing slash, which is what the snapshot table stores.
type Entry struct {
	Path                string
	IsDir               bool
	Size                *int64
	Fingerprint         string
	MigratedFingerprint string
	ContentHashes       map[string]string
}

// Snapshot is the committed source view of a job: what the previous successful
// run delivered. It is what makes a subsequent run incremental.
type Snapshot struct {
	Entries      []Entry
	Initialized  bool
	FullScanTime int64
	Identity     string
}

// text and number are the pointer helpers the item records need.
func text(value string) *string { return &value }

func number(value int64) *int64 { return &value }

// SizeOrZero is the plain size used by comparisons and listings.
func (e Entry) SizeOrZero() int64 {
	if e.Size == nil {
		return 0
	}
	return *e.Size
}

// dirPath returns the relative path in the form the exclude matcher expects:
// a directory keeps its trailing slash so a directory-only pattern can match it.
func (e Entry) dirPath() string {
	if e.IsDir {
		return e.Path + "/"
	}
	return e.Path
}

// sourceEntryChanged reports whether a source entry differs from its snapshot
// predecessor. It is the frozen sourceEntryChanged: the entry itself, its kind
// or its size, plus a fingerprint disagreement whenever either side carries one.
//
// This is the one place where hashes from an external engine may be used: the
// snapshot and the fresh listing come from the same backend, so a change in the
// recorded marker means the file changed. The marker is opaque, never a
// same-algorithm certificate for the copy decision.
func sourceEntryChanged(previous *Entry, current Entry) bool {
	if previous == nil || previous.IsDir != current.IsDir || previous.SizeOrZero() != current.SizeOrZero() {
		return true
	}
	if previous.Fingerprint == current.Fingerprint {
		return false
	}
	return current.MigratedFingerprint == "" || previous.Fingerprint != current.MigratedFingerprint
}

// pathWithin reports whether path is prefix or sits below it.
func pathWithin(path, prefix string) bool {
	return path == prefix || (prefix != "" && len(path) > len(prefix) && path[:len(prefix)+1] == prefix+"/")
}
