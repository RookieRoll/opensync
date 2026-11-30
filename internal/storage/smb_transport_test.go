package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// --- recording SMB transport: asserts the operation bytes the driver sends ---

type smbFakeEntry struct {
	isDir bool
	data  []byte
	mod   time.Time
}

type smbFakeInfo struct {
	name string
	dir  bool
	size int64
	mod  time.Time
}

func (i smbFakeInfo) Name() string { return i.name }
func (i smbFakeInfo) Size() int64  { return i.size }
func (i smbFakeInfo) Mode() fs.FileMode {
	if i.dir {
		return fs.ModeDir | 0o777
	}
	return 0o666
}
func (i smbFakeInfo) ModTime() time.Time { return i.mod }
func (i smbFakeInfo) IsDir() bool        { return i.dir }
func (i smbFakeInfo) Sys() any           { return nil }

type smbFakeShare struct {
	mutex   sync.Mutex
	entries map[string]*smbFakeEntry
	ops     []string
	fail    error
	readAt  []string
}

func newSMBFakeShare() *smbFakeShare {
	return &smbFakeShare{entries: map[string]*smbFakeEntry{"team": {isDir: true, mod: time.Unix(1700000000, 0)}}}
}

func (s *smbFakeShare) record(op string) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.ops = append(s.ops, op)
}

func (s *smbFakeShare) operations() []string {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return append([]string(nil), s.ops...)
}

func (s *smbFakeShare) withContext(ctx context.Context) smbShare { return s }

func (s *smbFakeShare) Open(name string) (smbFile, error) {
	s.record("Open:" + name)
	s.mutex.Lock()
	defer s.mutex.Unlock()
	entry, ok := s.entries[name]
	if !ok {
		return nil, fmt.Errorf("%w: %s", fs.ErrNotExist, name)
	}
	if entry.isDir {
		return nil, errors.New("is a directory")
	}
	return &smbFakeFile{share: s, name: name}, nil
}

func (s *smbFakeShare) OpenFile(name string, flag int, perm os.FileMode) (smbFile, error) {
	s.record(fmt.Sprintf("OpenFile:%s:%#x", name, flag))
	if s.fail != nil {
		return nil, s.fail
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.entries[name] = &smbFakeEntry{mod: time.Unix(1700000001, 0)}
	return &smbFakeFile{share: s, name: name}, nil
}

func (s *smbFakeShare) Stat(name string) (os.FileInfo, error) {
	s.record("Stat:" + name)
	return s.info(name)
}

func (s *smbFakeShare) Lstat(name string) (os.FileInfo, error) {
	s.record("Lstat:" + name)
	return s.info(name)
}

func (s *smbFakeShare) info(name string) (os.FileInfo, error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	entry, ok := s.entries[name]
	if !ok {
		return nil, fmt.Errorf("%w: %s", fs.ErrNotExist, name)
	}
	return smbFakeInfo{name: pathBase(name), dir: entry.isDir, size: int64(len(entry.data)), mod: entry.mod}, nil
}

func (s *smbFakeShare) ReadDir(name string) ([]os.FileInfo, error) {
	s.record("ReadDir:" + name)
	s.mutex.Lock()
	defer s.mutex.Unlock()
	info := []os.FileInfo{}
	prefix := name + "/"
	for candidate, entry := range s.entries {
		if !strings.HasPrefix(candidate, prefix) {
			continue
		}
		if strings.Contains(strings.TrimPrefix(candidate, prefix), "/") {
			continue
		}
		info = append(info, smbFakeInfo{name: pathBase(candidate), dir: entry.isDir, size: int64(len(entry.data)), mod: entry.mod})
	}
	sort.Slice(info, func(i, j int) bool { return info[i].Name() < info[j].Name() })
	return info, nil
}

func (s *smbFakeShare) MkdirAll(name string, perm os.FileMode) error {
	s.record("MkdirAll:" + name)
	s.mutex.Lock()
	defer s.mutex.Unlock()
	parts := strings.Split(name, "/")
	for index := range parts {
		prefix := strings.Join(parts[:index+1], "/")
		if prefix == "" {
			continue
		}
		if entry, ok := s.entries[prefix]; ok && !entry.isDir {
			return errors.New("not a directory: " + prefix)
		}
		s.entries[prefix] = &smbFakeEntry{isDir: true, mod: time.Unix(1700000000, 0)}
	}
	return nil
}

func (s *smbFakeShare) Remove(name string) error {
	s.record("Remove:" + name)
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if _, ok := s.entries[name]; !ok {
		return fmt.Errorf("%w: %s", fs.ErrNotExist, name)
	}
	delete(s.entries, name)
	return nil
}

func (s *smbFakeShare) Rename(oldpath, newpath string) error {
	s.record("Rename:" + oldpath + "->" + newpath)
	s.mutex.Lock()
	defer s.mutex.Unlock()
	entry, ok := s.entries[oldpath]
	if !ok {
		return fmt.Errorf("%w: %s", fs.ErrNotExist, oldpath)
	}
	delete(s.entries, oldpath)
	s.entries[newpath] = entry
	return nil
}

func (s *smbFakeShare) content(name string) ([]byte, bool) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	entry, ok := s.entries[name]
	if !ok {
		return nil, false
	}
	return append([]byte(nil), entry.data...), true
}

type smbFakeFile struct {
	share  *smbFakeShare
	name   string
	offset int64
	closed bool
}

func (f *smbFakeFile) Read(p []byte) (int, error) {
	f.share.mutex.Lock()
	defer f.share.mutex.Unlock()
	entry := f.share.entries[f.name]
	if entry == nil {
		return 0, fs.ErrNotExist
	}
	if f.offset >= int64(len(entry.data)) {
		return 0, io.EOF
	}
	read := copy(p, entry.data[f.offset:])
	f.offset += int64(read)
	return read, nil
}

func (f *smbFakeFile) ReadAt(p []byte, offset int64) (int, error) {
	f.share.mutex.Lock()
	defer f.share.mutex.Unlock()
	f.share.readAt = append(f.share.readAt, f.name+"@"+strconv.FormatInt(offset, 10))
	entry := f.share.entries[f.name]
	if entry == nil {
		return 0, fs.ErrNotExist
	}
	if offset >= int64(len(entry.data)) {
		return 0, io.EOF
	}
	read := copy(p, entry.data[offset:])
	if read < len(p) {
		return read, io.EOF
	}
	return read, nil
}

func (f *smbFakeFile) Write(p []byte) (int, error) {
	f.share.mutex.Lock()
	defer f.share.mutex.Unlock()
	entry := f.share.entries[f.name]
	if entry == nil {
		return 0, fs.ErrNotExist
	}
	entry.data = append(entry.data, p...)
	return len(p), nil
}

func (f *smbFakeFile) Close() error {
	f.share.record("Close:" + f.name)
	f.closed = true
	return nil
}

func (f *smbFakeFile) Stat() (os.FileInfo, error) { return f.share.info(f.name) }

func pathBase(value string) string {
	if index := strings.LastIndex(value, "/"); index >= 0 {
		return value[index+1:]
	}
	return value
}

func isStagingName(value string) bool {
	base := pathBase(value)
	const prefix = ".taosync-"
	if !strings.HasPrefix(base, prefix) || len(base) != len(prefix)+32 {
		return false
	}
	for _, char := range base[len(prefix):] {
		if !strings.ContainsRune("0123456789abcdef", char) {
			return false
		}
	}
	return true
}

func newSMBForTest(t *testing.T, transport *smbFakeShare) *SMBDriver {
	t.Helper()
	driver, err := NewSMBDriver(Config{
		"host": "smb.invalid", "share": "docs", "username": "u", "password": "p", "root_path": "/team",
	})
	if err != nil {
		t.Fatalf("smb driver: %v", err)
	}
	driver.SetShareTransport(func(ctx context.Context) (smbShare, error) { return transport, nil })
	return driver
}
