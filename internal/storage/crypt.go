package storage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"sort"
	"strings"
	"sync"

	"opensync/internal/cryptfmt"
)

// namespace tracks reservations inside one encrypted view. Jobs may build
// separate views over the same physical mount, so state is shared per mount.
type namespace struct {
	lock    sync.Mutex
	pending map[string]int
}

var (
	namespacesLock sync.Mutex
	namespaces     = map[string]*namespace{}
)

func namespaceFor(id, root string) *namespace {
	key := id + string(rune(0)) + root
	namespacesLock.Lock()
	defer namespacesLock.Unlock()
	existing, ok := namespaces[key]
	if !ok {
		existing = &namespace{pending: map[string]int{}}
		namespaces[key] = existing
	}
	return existing
}

// CryptDriver is a plaintext view of one subtree of an existing driver.
type CryptDriver struct {
	backing         Driver
	root            string
	cipher          *cryptfmt.Cipher
	encryptDirNames bool
	namespace       *namespace
}

// NewCryptDriver wraps backing. passphrase is the recovered mount key and
// namespaceID identifies the physical mount (defaults to the backing driver).
func NewCryptDriver(backing Driver, root, passphrase string, encryptDirNames bool, namespaceID string) (*CryptDriver, error) {
	normalized, err := NormalizePath(root, true)
	if err != nil {
		return nil, err
	}
	cipher, err := cryptfmt.New(passphrase)
	if err != nil {
		return nil, err
	}
	if namespaceID == "" {
		namespaceID = "driver"
	}
	return &CryptDriver{
		backing:         backing,
		root:            normalized,
		cipher:          cipher,
		encryptDirNames: encryptDirNames,
		namespace:       namespaceFor(namespaceID, normalized),
	}, nil
}

// Type reports the driver type stored on the mount.
func (d *CryptDriver) Type() string { return "crypt" }

// Capabilities reports the frozen crypt driver's transfer constraints.
func (d *CryptDriver) Capabilities() Capabilities {
	return Capabilities{AllowRapidUpload: false, RequiresVerifiedEOF: true}
}

// Backing is the driver holding the ciphertext.
func (d *CryptDriver) Backing() Driver { return d.backing }

// Root is the backing subtree holding this view.
func (d *CryptDriver) Root() string { return d.root }

func (d *CryptDriver) recordPath(directory, physical string) (string, error) {
	return ChildPath(directory, cryptfmt.RecordPrefix+strings.ToLower(physical[len(cryptfmt.LongPrefix):]))
}

func (d *CryptDriver) write(ctx context.Context, path string, source io.Reader, size *int64, create bool, progress Progress) error {
	if create {
		if uploader, ok := d.backing.(CreateOnly); ok {
			_, err := uploader.UploadNew(ctx, path, source, size, progress)
			return err
		}
	}
	_, err := d.backing.Upload(ctx, path, source, size, progress)
	return err
}

func (d *CryptDriver) readRecord(ctx context.Context, directory, physical string) (string, error) {
	recordPath, err := d.recordPath(directory, physical)
	if err != nil {
		return "", err
	}
	var buffer bytes.Buffer
	limited := &limitedWriter{writer: &buffer, remaining: cryptfmt.MaxNameRecord}
	if err := d.backing.Download(ctx, recordPath, limited, nil); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", &cryptfmt.NamespaceError{Key: cryptfmt.KeyNameRecordInvalid}
		}
		return "", err
	}
	return d.cipher.DecodeRecord(physical, buffer.Bytes())
}

// limitedWriter refuses a record larger than the format allows.
type limitedWriter struct {
	writer    io.Writer
	remaining int
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	if len(p) > w.remaining {
		return 0, &cryptfmt.NamespaceError{Key: cryptfmt.KeyNameRecordInvalid}
	}
	w.remaining -= len(p)
	return w.writer.Write(p)
}

func (d *CryptDriver) component(ctx context.Context, directory, name string, isDir, prepare bool) (string, error) {
	if isDir && !d.encryptDirNames {
		return ChildPath(directory, name)
	}
	physical, record, err := d.cipher.StorageName(name)
	if err != nil {
		return "", err
	}
	path, err := ChildPath(directory, physical)
	if err != nil {
		return "", err
	}
	if record == nil {
		return path, nil
	}
	recordPath, err := d.recordPath(directory, physical)
	if err != nil {
		return "", err
	}
	kind, err := EntryKind(ctx, d.backing, recordPath)
	if err != nil {
		return "", err
	}
	if prepare && kind == KindMissing {
		// Publish metadata first: an interruption can leave a valid orphan
		// record, but never a newly visible file with no mapping.
		existing, err := EntryKind(ctx, d.backing, path)
		if err != nil {
			return "", err
		}
		if existing != KindMissing {
			return "", &cryptfmt.NamespaceError{Key: cryptfmt.KeyNameRecordInvalid}
		}
		size := int64(len(record))
		if err := d.write(ctx, recordPath, bytes.NewReader(record), &size, true, nil); err != nil {
			return "", err
		}
		return path, nil
	}
	stored, err := d.readRecord(ctx, directory, physical)
	if err != nil {
		var namespace *cryptfmt.NamespaceError
		if errors.As(err, &namespace) {
			existing, kindErr := EntryKind(ctx, d.backing, path)
			if kindErr != nil {
				return "", kindErr
			}
			if existing == KindMissing {
				return "", errorf("%w: %s", fs.ErrNotExist, path)
			}
		}
		return "", err
	}
	if stored != name {
		return "", &cryptfmt.NamespaceError{Key: cryptfmt.KeyNameRecordInvalid}
	}
	return path, nil
}

func (d *CryptDriver) directory(ctx context.Context, path string) (string, error) {
	normalized, err := NormalizePath(path, true)
	if err != nil {
		return "", err
	}
	result := d.root
	if normalized == "/" {
		return result, nil
	}
	for _, part := range strings.Split(strings.Trim(normalized, "/"), "/") {
		if part == "" {
			continue
		}
		result, err = d.component(ctx, result, part, true, false)
		if err != nil {
			return "", err
		}
	}
	return result, nil
}

func (d *CryptDriver) file(ctx context.Context, path string) (string, string, error) {
	normalized, err := NormalizePath(path, false)
	if err != nil {
		return "", "", err
	}
	parent, name := SplitPath(normalized)
	directory, err := d.directory(ctx, parent)
	if err != nil {
		return "", "", err
	}
	physical, err := d.component(ctx, directory, name, false, false)
	return directory, physical, err
}

func (d *CryptDriver) decodeEntry(ctx context.Context, entry Entry, directory string, names map[string]string) (Entry, error) {
	item := entry.Copy()
	item.SHA1 = ""
	item.ContentHashes = nil
	if !item.IsDir || d.encryptDirNames {
		physical := strings.ToLower(item.Name)
		if strings.HasPrefix(physical, cryptfmt.LongPrefix) {
			if known, ok := names[physical]; ok {
				item.Name = known
			} else {
				decoded, err := d.readRecord(ctx, directory, physical)
				if err != nil {
					return Entry{}, err
				}
				item.Name = decoded
			}
		} else {
			decoded, err := d.cipher.DecodeName(item.Name)
			if err != nil {
				return Entry{}, err
			}
			item.Name = decoded
		}
	}
	if _, err := ChildPath("/", item.Name); err != nil {
		return Entry{}, err
	}
	if !item.IsDir {
		if item.Size != nil {
			size, err := cryptfmt.DecryptedSize(*item.Size)
			if err != nil {
				return Entry{}, err
			}
			item.Size = &size
		}
		item.Fingerprint = ""
	}
	return item, nil
}

func (d *CryptDriver) decodeEntries(ctx context.Context, directory string, rows []Entry) ([]Entry, error) {
	names := map[string]string{}
	data := make([]Entry, 0, len(rows))
	for _, row := range rows {
		name := strings.ToLower(row.Name)
		if !row.IsDir && strings.HasPrefix(name, cryptfmt.RecordPrefix) {
			alias := cryptfmt.LongPrefix + name[len(cryptfmt.RecordPrefix):]
			decoded, err := d.readRecord(ctx, directory, alias)
			if err != nil {
				return nil, err
			}
			names[alias] = decoded
			continue
		}
		data = append(data, row)
	}
	entries := make([]Entry, 0, len(data))
	kinds := map[string]bool{}
	for _, row := range data {
		entry, err := d.decodeEntry(ctx, row, directory, names)
		if err != nil {
			return nil, err
		}
		if _, seen := kinds[entry.Name]; seen {
			return nil, &cryptfmt.NamespaceError{Key: cryptfmt.KeyNameConflict}
		}
		kinds[entry.Name] = entry.IsDir
		entries = append(entries, entry)
	}
	return entries, nil
}

// List returns the plaintext children of one directory.
func (d *CryptDriver) List(ctx context.Context, path string, details bool) ([]Entry, error) {
	visible := func(name string, isDir bool) bool {
		return (isDir && !d.encryptDirNames) || cryptfmt.IsReservedBackupName(name)
	}
	directory, err := d.directory(ctx, path)
	if err != nil {
		return nil, err
	}
	rows, err := ListFiltered(ctx, d.backing, directory, visible, details)
	if err != nil {
		return nil, err
	}
	entries, err := d.decodeEntries(ctx, directory, rows)
	if err != nil {
		return nil, err
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})
	return entries, nil
}

// FileMetadata describes one plaintext file.
func (d *CryptDriver) FileMetadata(ctx context.Context, path string) (Entry, error) {
	normalized, err := NormalizePath(path, false)
	if err != nil {
		return Entry{}, err
	}
	_, name := SplitPath(normalized)
	directory, physical, err := d.file(ctx, normalized)
	if err != nil {
		return Entry{}, err
	}
	item, err := d.backing.FileMetadata(ctx, physical)
	if err != nil {
		return Entry{}, err
	}
	return d.decodeEntry(ctx, item, directory, map[string]string{strings.ToLower(item.Name): name})
}

func (d *CryptDriver) clearDirectoryExists(ctx context.Context, directory, name string) (bool, error) {
	path, err := ChildPath(directory, name)
	if err != nil {
		return false, err
	}
	kind, err := EntryKind(ctx, d.backing, path)
	if err != nil {
		if len(name) <= cryptfmt.MaxEncodedName {
			return false, err
		}
		// SFTP v3 can report an unrepresentable server-side component as a
		// generic failure. A successful parent listing resolves it.
		rows, listErr := d.backing.List(ctx, directory, false)
		if listErr != nil {
			return false, err
		}
		for _, row := range rows {
			if row.IsDir && strings.EqualFold(row.Name, name) {
				return true, nil
			}
		}
		return false, nil
	}
	return kind == KindDir, nil
}

func (d *CryptDriver) entryKind(ctx context.Context, parent, name string) (Kind, error) {
	directory, err := d.directory(ctx, parent)
	if err != nil {
		return KindMissing, err
	}
	encoded, _, err := d.cipher.StorageName(name)
	if err != nil {
		return KindMissing, err
	}
	path, err := ChildPath(directory, encoded)
	if err != nil {
		return KindMissing, err
	}
	kind, err := EntryKind(ctx, d.backing, path)
	if err != nil {
		return KindMissing, err
	}
	if d.encryptDirNames {
		return kind, nil
	}
	clear, err := d.clearDirectoryExists(ctx, directory, name)
	if err != nil {
		return KindMissing, err
	}
	if clear {
		if kind == KindFile {
			return KindMissing, &cryptfmt.NamespaceError{Key: cryptfmt.KeyNameConflict}
		}
		return KindDir, nil
	}
	if kind == KindFile {
		return KindFile, nil
	}
	return KindMissing, nil
}

// EntryKind probes one plaintext component.
func (d *CryptDriver) EntryKind(ctx context.Context, path string) (Kind, error) {
	normalized, err := NormalizePath(path, false)
	if err != nil {
		return KindMissing, err
	}
	parent, name := SplitPath(normalized)
	return d.entryKind(ctx, parent, name)
}

func (d *CryptDriver) prepareDirectory(ctx context.Context, path string) (string, error) {
	normalized, err := NormalizePath(path, true)
	if err != nil {
		return "", err
	}
	directory := d.root
	logical := "/"
	if normalized == "/" {
		return directory, nil
	}
	for _, part := range strings.Split(strings.Trim(normalized, "/"), "/") {
		logical, err = ChildPath(logical, part)
		if err != nil {
			return "", err
		}
		if d.busy(logical) {
			return "", ErrNotDir
		}
		if !d.encryptDirNames {
			encoded, _, nameErr := d.cipher.StorageName(part)
			if nameErr != nil {
				return "", nameErr
			}
			candidate, childErr := ChildPath(directory, encoded)
			if childErr != nil {
				return "", childErr
			}
			kind, kindErr := EntryKind(ctx, d.backing, candidate)
			if kindErr != nil {
				return "", kindErr
			}
			if kind == KindFile {
				return "", ErrNotDir
			}
		}
		directory, err = d.component(ctx, directory, part, true, true)
		if err != nil {
			return "", err
		}
		kind, kindErr := EntryKind(ctx, d.backing, directory)
		if kindErr != nil {
			return "", kindErr
		}
		if kind == KindFile {
			return "", ErrNotDir
		}
		if kind != KindDir {
			if mkdirErr := d.backing.Mkdir(ctx, directory); mkdirErr != nil {
				return "", mkdirErr
			}
		}
	}
	return directory, nil
}

// busy reports a reservation in flight. The caller holds the namespace lock.
func (d *CryptDriver) busy(path string) bool {
	return d.namespace.pending[path] > 0
}

// Mkdir creates the plaintext directory chain.
func (d *CryptDriver) Mkdir(ctx context.Context, path string) error {
	normalized, err := NormalizePath(path, true)
	if err != nil {
		return err
	}
	d.namespace.lock.Lock()
	defer d.namespace.lock.Unlock()
	_, err = d.prepareDirectory(ctx, normalized)
	return err
}

func (d *CryptDriver) verifyFile(ctx context.Context, physical string, size *int64) error {
	prefix := cryptfmt.OwnershipPrefixSize
	var data []byte
	if reader, ok := d.backing.(RandomReader); ok {
		value := int64(prefix)
		if size != nil {
			if *size == 0 {
				return &cryptfmt.NamespaceError{Key: cryptfmt.KeyNameConflict}
			}
			if *size < value {
				value = *size
			}
		} else {
			entry, err := d.backing.FileMetadata(ctx, physical)
			if err != nil {
				return err
			}
			if entry.SizeOrZero() < value {
				value = entry.SizeOrZero()
			}
		}
		chunk, err := reader.ReadRange(ctx, physical, 0, value)
		if err != nil {
			return err
		}
		data = chunk
	} else {
		var buffer bytes.Buffer
		limited := &limitedPrefix{writer: &buffer, remaining: prefix}
		err := d.backing.Download(ctx, physical, limited, nil)
		if err != nil && !errors.Is(err, errPrefixComplete) {
			return err
		}
		data = buffer.Bytes()
	}
	return d.cipher.AuthenticatePrefix(data)
}

var errPrefixComplete = errors.New("prefix complete")

// limitedPrefix stops the download once the ownership prefix was captured.
type limitedPrefix struct {
	writer    io.Writer
	remaining int
}

func (w *limitedPrefix) Write(p []byte) (int, error) {
	if len(p) >= w.remaining {
		_, _ = w.writer.Write(p[:w.remaining])
		return 0, errPrefixComplete
	}
	w.remaining -= len(p)
	return w.writer.Write(p)
}

func (d *CryptDriver) reserve(ctx context.Context, path string) (physical string, create bool, err error) {
	normalized, err := NormalizePath(path, false)
	if err != nil {
		return "", false, err
	}
	parent, name := SplitPath(normalized)
	d.namespace.lock.Lock()
	defer d.namespace.lock.Unlock()
	directory, err := d.prepareDirectory(ctx, parent)
	if err != nil {
		return "", false, err
	}
	if !d.encryptDirNames {
		clear, clearErr := d.clearDirectoryExists(ctx, directory, name)
		if clearErr != nil {
			return "", false, clearErr
		}
		if clear {
			return "", false, ErrIsDir
		}
	}
	physical, err = d.component(ctx, directory, name, false, true)
	if err != nil {
		return "", false, err
	}
	kind, err := EntryKind(ctx, d.backing, physical)
	if err != nil {
		return "", false, err
	}
	if kind == KindDir {
		return "", false, ErrIsDir
	}
	if kind != KindMissing {
		if err := d.verifyFile(ctx, physical, nil); err != nil {
			return "", false, err
		}
	}
	d.namespace.pending[normalized]++
	return physical, kind == KindMissing, nil
}

func (d *CryptDriver) release(path string) {
	d.namespace.lock.Lock()
	defer d.namespace.lock.Unlock()
	d.namespace.pending[path]--
	if d.namespace.pending[path] <= 0 {
		delete(d.namespace.pending, path)
	}
}

// Upload encrypts source into the backing driver.
func (d *CryptDriver) Upload(ctx context.Context, path string, source io.Reader, size *int64, progress Progress) (bool, error) {
	normalized, err := NormalizePath(path, false)
	if err != nil {
		return false, err
	}
	if err := CheckCancel(ctx); err != nil {
		return false, err
	}
	physical, create, err := d.reserve(ctx, normalized)
	if err != nil {
		return false, err
	}
	defer d.release(normalized)
	sizeCopy := size
	reader, err := cryptfmt.NewEncryptReader(ctx, d.cipher, source, sizeCopy)
	if err != nil {
		return false, err
	}
	encryptedSize, _ := reader.Size()
	if err := d.write(ctx, physical, reader, &encryptedSize, create, progress); err != nil {
		return false, err
	}
	return false, nil
}

// Download decrypts path into target.
func (d *CryptDriver) Download(ctx context.Context, path string, target io.Writer, progress Progress) error {
	_, physical, err := d.file(ctx, path)
	if err != nil {
		return err
	}
	writer := cryptfmt.NewDecryptWriter(ctx, d.cipher, target)
	if err := d.backing.Download(ctx, physical, writer, progress); err != nil {
		return err
	}
	return writer.Finish()
}

// Delete removes one plaintext entry and its side record.
func (d *CryptDriver) Delete(ctx context.Context, path string) error {
	normalized, err := NormalizePath(path, false)
	if err != nil {
		return err
	}
	parent, name := SplitPath(normalized)
	d.namespace.lock.Lock()
	defer d.namespace.lock.Unlock()
	for pending := range d.namespace.pending {
		if pending == normalized || strings.HasPrefix(pending, normalized+"/") {
			return &cryptfmt.NamespaceError{Key: cryptfmt.KeyPathBusy}
		}
	}
	kind, err := d.entryKind(ctx, parent, name)
	if err != nil {
		return err
	}
	if kind == KindMissing {
		return errorf("%w: %s", fs.ErrNotExist, normalized)
	}
	directory, err := d.directory(ctx, parent)
	if err != nil {
		return err
	}
	physical, err := d.component(ctx, directory, name, kind == KindDir, false)
	if err != nil {
		return err
	}
	if kind == KindDir {
		if err := d.verifySubtree(ctx, physical); err != nil {
			return err
		}
	} else {
		var size *int64
		if entry, metaErr := d.backing.FileMetadata(ctx, physical); metaErr == nil {
			value := entry.SizeOrZero()
			size = &value
		}
		if err := d.verifyFile(ctx, physical, size); err != nil {
			return err
		}
	}
	if err := d.backing.Delete(ctx, physical); err != nil {
		return err
	}
	alias := physical[strings.LastIndex(physical, "/")+1:]
	if (kind != KindDir || d.encryptDirNames) && strings.HasPrefix(alias, cryptfmt.LongPrefix) {
		recordPath, err := d.recordPath(directory, alias)
		if err != nil {
			return err
		}
		return d.backing.Delete(ctx, recordPath)
	}
	return nil
}

// verifySubtree authenticates every foreign entry and orphan record before a
// recursive delete, including ciphertext produced with another key.
func (d *CryptDriver) verifySubtree(ctx context.Context, physical string) error {
	pending := []string{physical}
	for len(pending) > 0 {
		if err := CheckCancel(ctx); err != nil {
			return err
		}
		subtree := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		rows, err := d.backing.List(ctx, subtree, true)
		if err != nil {
			return err
		}
		if _, err := d.decodeEntries(ctx, subtree, rows); err != nil {
			return err
		}
		for _, row := range rows {
			child, err := ChildPath(subtree, row.Name)
			if err != nil {
				return err
			}
			if row.IsDir {
				pending = append(pending, child)
				continue
			}
			if strings.HasPrefix(strings.ToLower(row.Name), cryptfmt.RecordPrefix) {
				continue
			}
			var size *int64
			if row.Size != nil {
				value := *row.Size
				size = &value
			}
			if err := d.verifyFile(ctx, child, size); err != nil {
				return err
			}
		}
	}
	return nil
}
