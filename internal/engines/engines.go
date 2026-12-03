// Package engines is the Go peer of service/engine + service/alist +
// service/storage: the engine (OpenList client) catalogue behind /svr/alist and
// the storage directory catalogue behind /svr/storage.
//
// The persisted names are unchanged on purpose: the table is alist_list, the id
// column is alistId at the API surface, engineType keeps the default 'alist',
// and the built-in engine keeps taosync://internal with engineType='taosync'.
// Only Go-internal names say OpenList.
package engines

import (
	"context"
	"strconv"
	"strings"

	"opensync/internal/engine"
	"opensync/internal/openlist"
	"opensync/internal/storage"
)

// Error carries a locale key - or a literal message - to the HTTP layer.
type Error struct{ Key string }

func (e *Error) Error() string { return e.Key }

// LocaleKey lets httpapi resolve the message in the request language.
func (e *Error) LocaleKey() string { return e.Key }

func fail(key string) error { return &Error{Key: key} }

// Store is the row access this package needs; repository.Store satisfies it.
type Store interface {
	QueryRows(query string, args ...any) ([]map[string]any, error)
	Exec(query string, args ...any) (int64, error)
	Insert(query string, args ...any) (int64, error)
}

// Service owns the engine rows, the storage directory rows and the cached
// engine clients.
type Service struct {
	store    Store
	registry *engine.Registry
	sealer   *sealer
}

// New builds the service. secret is the app passphrase used to open the sealed
// crypt passphrases stored in a mount's config.
func New(store Store, secret string) *Service {
	service := &Service{store: store, sealer: newSealer(secret)}
	service.registry = engine.NewRegistry(mountProvider{service: service})
	return service
}

// Close releases the engine registry's cached connections.
func (s *Service) Close() error { return s.registry.Close() }

// Row is one alist_list row.
type Row struct {
	ID              int64
	Remark          any
	URL             string
	UserName        string
	Token           string
	EngineType      string
	SystemKey       any
	Protected       int64
	CreateTime      int64
	CopyConcurrency int64
}

// Engine converts the row into the engine package's shape.
func (r Row) Engine() engine.Engine {
	return engine.Engine{
		ID:              r.ID,
		Type:            r.EngineType,
		URL:             r.URL,
		Token:           r.Token,
		Remark:          textOf(r.Remark),
		CopyConcurrency: int(r.CopyConcurrency),
		Protected:       r.Protected == 1,
	}
}

// List is alistService.getClientList: every engine, secrets removed and the
// built-in engine decorated with its directory count.
func (s *Service) List(ctx context.Context) ([]map[string]any, error) {
	rows, err := s.query("select * from alist_list order by protected desc, createTime asc, id asc")
	if err != nil {
		return nil, err
	}
	result := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		delete(row, "token")
		if textOf(row["engineType"]) == engine.EngineTypeTaosync {
			delete(row, "copyConcurrency")
			row["displayName"] = engine.BuiltinUserName
			mounts, err := s.query("select id from storage_mount where engineId=? and enabled=1", row["id"])
			if err != nil {
				return nil, err
			}
			row["directoryCount"] = len(mounts)
		} else {
			display := textOf(row["remark"])
			if strings.TrimSpace(display) == "" {
				display = textOf(row["url"])
			}
			row["displayName"] = display
		}
		result = append(result, row)
	}
	return result, nil
}

// row loads one engine, raising the frozen alist_not_found message.
func (s *Service) row(id int64) (Row, error) {
	rows, err := s.query("select * from alist_list where id=?", id)
	if err != nil {
		return Row{}, err
	}
	if len(rows) == 0 {
		return Row{}, fail("alist_not_found")
	}
	raw := rows[0]
	copyConcurrency, _ := intValue(raw["copyConcurrency"])
	protected, _ := intValue(raw["protected"])
	createTime, _ := intValue(raw["createTime"])
	return Row{
		ID:              id,
		Remark:          raw["remark"],
		URL:             textOf(raw["url"]),
		UserName:        textOf(raw["userName"]),
		Token:           textOf(raw["token"]),
		EngineType:      textOf(raw["engineType"]),
		SystemKey:       raw["systemKey"],
		Protected:       protected,
		CreateTime:      createTime,
		CopyConcurrency: copyConcurrency,
	}, nil
}

// Add is alistService.addClient: the token is proven through /api/me before the
// row exists, so a dead address is never persisted.
func (s *Service) Add(ctx context.Context, payload map[string]any) (int64, error) {
	url := strings.TrimSuffix(textOf(payload["url"]), "/")
	remark := blankToNil(payload["remark"])
	token := textOf(payload["token"])
	client, err := openlist.New(ctx, url, token, 0)
	if err != nil {
		return 0, &Error{Key: "add_alist_client_fail"}
	}
	id, err := s.store.Insert("insert into alist_list (remark, url, userName, token) values (?, ?, ?, ?)",
		remark, url, client.User, token)
	if err != nil {
		return 0, err
	}
	client.UpdateAlistID(id)
	s.registry.Invalidate(id)
	return id, nil
}

// Update is alistService.updateClient.
func (s *Service) Update(ctx context.Context, payload map[string]any) error {
	id, ok := intValue(payload["id"])
	if !ok {
		return fail("lost_part")
	}
	if _, present := payload["copyConcurrency"]; present {
		if err := validateCopyConcurrency(payload["copyConcurrency"]); err != nil {
			return err
		}
		if onlyFields(payload, "id", "copyConcurrency") {
			return s.SetCopyConcurrency(id, payload["copyConcurrency"])
		}
	}
	old, err := s.row(id)
	if err != nil {
		return err
	}
	if old.Protected == 1 {
		return fail("builtin_engine_protected")
	}
	remark := old.Remark
	if value, present := payload["remark"]; present {
		remark = blankToNil(value)
	}
	url := old.URL
	if value, present := payload["url"]; present {
		url = strings.TrimSuffix(textOf(value), "/")
	}
	token := old.Token
	tokenGiven := false
	if value, present := payload["token"]; present {
		if value != nil {
			trimmed := strings.TrimSpace(textOf(value))
			if trimmed != "" {
				token = trimmed
				tokenGiven = true
			}
		}
	}
	connectionChanged := old.URL != url || tokenGiven
	if connectionChanged {
		if !tokenGiven {
			// A token is mandatory so a hijacked address can never harvest the
			// stored credential.
			return fail("without_token")
		}
		if _, err := openlist.New(ctx, url, token, id); err != nil {
			return &Error{Key: "alist_connect_fail"}
		}
	}
	statement := "update alist_list set remark=?, url=?"
	args := []any{remark, url}
	if tokenGiven {
		statement += ", token=?"
		args = append(args, token)
	}
	args = append(args, id)
	if _, err := s.store.Exec(statement+" where id=?", args...); err != nil {
		return err
	}
	if _, present := payload["copyConcurrency"]; present {
		if err := s.SetCopyConcurrency(id, payload["copyConcurrency"]); err != nil {
			return err
		}
	}
	if connectionChanged {
		if err := s.clearSnapshots(id); err != nil {
			return err
		}
	}
	s.registry.Invalidate(id)
	return nil
}

// SetCopyConcurrency is engineService.updateCopyConcurrency.
func (s *Service) SetCopyConcurrency(id int64, value any) error {
	if err := validateCopyConcurrency(value); err != nil {
		return err
	}
	row, err := s.row(id)
	if err != nil {
		return err
	}
	if row.EngineType == engine.EngineTypeTaosync {
		return fail("configure copy concurrency for each storage directory")
	}
	concurrency, _ := intValue(value)
	_, err = s.store.Exec("update alist_list set copyConcurrency=? where id=?", concurrency, id)
	return err
}

// Remove is alistService.removeClient. The built-in engine is a system object.
func (s *Service) Remove(id int64) error {
	row, err := s.row(id)
	if err != nil {
		return err
	}
	if row.Protected == 1 {
		return fail("builtin_engine_protected")
	}
	s.registry.Invalidate(id)
	_, err = s.store.Exec("delete from alist_list where id=? and protected=0", id)
	return err
}

// Client is engineService.getClientById with the per-engine construction lock.
func (s *Service) Client(ctx context.Context, id int64) (engine.Client, error) {
	row, err := s.row(id)
	if err != nil {
		return nil, err
	}
	return s.registry.Client(ctx, row.Engine())
}

// Invalidate drops the cached client for one engine.
func (s *Service) Invalidate(id int64) { s.registry.Invalidate(id) }

// ChildPath is alistService.getChildPath.
func (s *Service) ChildPath(ctx context.Context, id int64, path string) ([]openlist.PathRef, error) {
	client, err := s.Client(ctx, id)
	if err != nil {
		return nil, err
	}
	return client.FilePathList(ctx, path)
}

// CreateDirectory is alistService.createDirectory.
func (s *Service) CreateDirectory(ctx context.Context, id int64, parent, name string) (string, error) {
	if !strings.HasPrefix(parent, "/") {
		return "", fail("an absolute parent path is required")
	}
	if strings.TrimSpace(name) == "" {
		return "", fail("invalid_directory_name")
	}
	normalized, err := storage.NormalizePath(parent, true)
	if err != nil {
		return "", err
	}
	if normalized == "/" {
		return "", fail("root_directory_creation_forbidden")
	}
	path, err := storage.ChildPath(normalized, name)
	if err != nil {
		return "", err
	}
	client, err := s.Client(ctx, id)
	if err != nil {
		return "", err
	}
	entries, err := client.FilePathList(ctx, normalized)
	if err != nil {
		return "", err
	}
	// FilePathList reports bare child names, so the guard compares the requested
	// name against them; comparing the resolved child path would never match and
	// would let the same directory be created twice.
	for _, entry := range entries {
		if strings.TrimSuffix(entry.Path, "/") == name {
			return "", fail("directory_name_exists")
		}
	}
	if err := client.Mkdir(ctx, path); err != nil {
		return "", err
	}
	return path + "/", nil
}

// --- mount provider --------------------------------------------------------

// mountProvider turns storage_mount rows into drivers for the built-in engine.
type mountProvider struct{ service *Service }

// Mounts loads the enabled storage directories of one engine.
func (p mountProvider) Mounts(ctx context.Context, engineID int64) ([]engine.Mount, error) {
	rows, err := p.service.Mounts(ctx, engineID)
	if err != nil {
		return nil, err
	}
	result := make([]engine.Mount, 0, len(rows))
	for _, mount := range rows {
		installed := engine.Mount{
			ID:              mount.ID,
			Name:            mount.Name,
			DriverType:      mount.DriverType,
			Config:          mount.Config,
			CopyConcurrency: int(mount.CopyConcurrency),
			EncryptDirNames: truthy(mount.Config["encrypt_dir_names"]),
		}
		if mount.DriverType == "crypt" {
			installed.TargetMountID = intOf(mount.Config["target_mount_id"])
			installed.TargetPath = textOf(mount.Config["target_path"])
			passphrase, err := p.service.sealer.open(mount.Config["encryption_key"])
			if err != nil {
				installed.DriverError = err
			}
			installed.Passphrase = passphrase
		} else {
			driver, err := storage.CreateDriver(mount.DriverType, mount.Config)
			if err != nil {
				installed.DriverError = err
			}
			installed.Driver = driver
		}
		result = append(result, installed)
	}
	return result, nil
}

// --- helpers ---------------------------------------------------------------

func (s *Service) query(query string, args ...any) ([]map[string]any, error) {
	rows, err := s.store.QueryRows(query, args...)
	if err != nil {
		return nil, err
	}
	return rows, nil
}

// validateCopyConcurrency is engineService.validateCopyConcurrency.
func validateCopyConcurrency(value any) error {
	number, ok := intValue(value)
	if !ok || number < int64(engine.MinCopyConcurrency) || number > int64(engine.MaxCopyConcurrency) {
		return fail("copy concurrency must be an integer between 1 and 100")
	}
	return nil
}

// onlyFields reports whether the payload carries nothing beyond the listed keys
// (the handler-injected __user / __lang fields are ignored).
func onlyFields(payload map[string]any, names ...string) bool {
	allowed := map[string]bool{"__user": true, "__lang": true}
	for _, name := range names {
		allowed[name] = true
	}
	for key := range payload {
		if !allowed[key] {
			return false
		}
	}
	return true
}

func blankToNil(value any) any {
	text, ok := value.(string)
	if ok && strings.TrimSpace(text) == "" {
		return nil
	}
	return value
}

func textOf(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case int64:
		return strconv.FormatInt(typed, 10)
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	}
	return ""
}

func intValue(value any) (int64, bool) {
	switch typed := value.(type) {
	case int:
		return int64(typed), true
	case int64:
		return typed, true
	case float64:
		return int64(typed), true
	case string:
		parsed, err := strconv.ParseInt(strings.TrimSpace(typed), 10, 64)
		return parsed, err == nil
	}
	return 0, false
}

func intOf(value any) int64 {
	number, _ := intValue(value)
	return number
}

func truthy(value any) bool {
	switch typed := value.(type) {
	case bool:
		return typed
	case nil:
		return false
	}
	number, ok := intValue(value)
	return ok && number != 0
}
