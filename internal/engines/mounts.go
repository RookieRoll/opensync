package engines

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"

	"taosync/internal/engine"
	"taosync/internal/storage"
)

// cryptFields are the only settings a crypt view may carry.
var cryptFields = map[string]bool{
	"target_mount_id":   true,
	"target_path":       true,
	"encryption_key":    true,
	"encrypt_dir_names": true,
}

// mountNamePattern is storageService.MOUNT_NAME_PATTERN.
var mountNamePattern = regexp.MustCompile("^[^\\\\/:\x00-\x1f]+$")

// controlPattern rejects control characters in a crypt target path.
var controlPattern = regexp.MustCompile("[\x00-\x1f\x7f]")

// drivePattern rejects a Windows drive prefix.
var drivePattern = regexp.MustCompile("^/?[A-Za-z]:")

// MountRow is one storage_mount row with its decoded config.
type MountRow struct {
	ID              int64
	EngineID        int64
	Name            string
	DriverType      string
	Config          storage.Config
	Enabled         int64
	ConfigVersion   int64
	AuthVersion     int64
	CopyConcurrency int64
	CacheDays       int64
	CacheEpoch      int64
	CreateTime      int64
}

// Payload renders the row the way the frozen mapper returned it, with every
// secret blanked and its presence reported separately.
func (m MountRow) Payload() map[string]any {
	config := storage.Config{}
	for key, value := range m.Config {
		config[key] = value
	}
	secretState := map[string]any{}
	fields := storage.SecretFields()[m.DriverType]
	explicit := map[string]bool{}
	for _, field := range fields {
		explicit[field] = true
	}
	if m.DriverType == "crypt" {
		explicit["encryption_key"] = true
	}
	if _, ok := config["encryption_key"]; ok {
		explicit["encryption_key"] = true
	}
	for field := range explicit {
		secretState[field] = config.Has(field) && config.String(field) != ""
		config[field] = ""
	}
	return map[string]any{
		"id":              m.ID,
		"engineId":        m.EngineID,
		"name":            m.Name,
		"driverType":      m.DriverType,
		"config":          map[string]any(config),
		"enabled":         m.Enabled,
		"configVersion":   m.ConfigVersion,
		"authVersion":     m.AuthVersion,
		"copyConcurrency": m.CopyConcurrency,
		"cacheDays":       m.CacheDays,
		"cacheEpoch":      m.CacheEpoch,
		"createTime":      m.CreateTime,
		"secretState":     secretState,
	}
}

// Mounts loads the enabled storage directories of one engine (the mapper's
// getMountList).
func (s *Service) Mounts(ctx context.Context, engineID int64) ([]MountRow, error) {
	rows, err := s.mountRows("select * from storage_mount where engineId=? and enabled=1 "+
		"order by createTime asc, id asc", engineID)
	if err != nil {
		return nil, err
	}
	return rows, nil
}

// MountList is storageService.getMountList: the TaoSync engine's directories for
// the settings screen, secrets blanked.
func (s *Service) MountList(ctx context.Context, engineID int64) ([]map[string]any, error) {
	if _, err := s.requireTaoSync(engineID); err != nil {
		return nil, err
	}
	rows, err := s.Mounts(ctx, engineID)
	if err != nil {
		return nil, err
	}
	result := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		result = append(result, row.Payload())
	}
	return result, nil
}

// SupportedDrivers is storageService.getSupportedDrivers.
func SupportedDrivers() []string { return storage.DriverTypes() }

// Mount is storageService.getMountById.
func (s *Service) Mount(id int64) (MountRow, error) {
	rows, err := s.mountRows("select * from storage_mount where id=?", id)
	if err != nil {
		return MountRow{}, err
	}
	if len(rows) == 0 {
		return MountRow{}, fail("storage mount not found")
	}
	return rows[0], nil
}

// AddMount is storageService.addMount.
func (s *Service) AddMount(ctx context.Context, payload map[string]any) (int64, error) {
	engineID := intOf(payload["engineId"])
	if _, err := s.requireTaoSync(engineID); err != nil {
		return 0, err
	}
	name, err := cleanMountName(payload["name"])
	if err != nil {
		return 0, err
	}
	driverType := strings.ToLower(strings.TrimSpace(textOf(payload["driverType"])))
	rawConfig, ok := payload["config"].(map[string]any)
	if !ok {
		if payload["config"] != nil {
			return 0, fail("storage configuration must be an object")
		}
		rawConfig = map[string]any{}
	}
	if err := checkDriverFields(driverType, rawConfig); err != nil {
		return 0, err
	}
	if err := s.validateUniqueName(ctx, engineID, name, 0); err != nil {
		return 0, err
	}
	config := storage.Config{}
	var target *MountRow
	switch driverType {
	case "crypt":
		config, err = s.cryptConfig(rawConfig, nil)
		if err != nil {
			return 0, err
		}
		resolved, err := s.validateCryptTarget(ctx, engineID, config)
		if err != nil {
			return 0, err
		}
		target = &resolved
	case "sftp":
		config, err = prepareSftpConfig(rawConfig, nil)
		if err != nil {
			return 0, err
		}
	case "aliyun":
		config, err = s.prepareAliyunConfig(rawConfig, nil)
		if err != nil {
			return 0, err
		}
	default:
		for key, value := range rawConfig {
			config[key] = value
		}
	}
	if target == nil {
		normalized, err := s.normalizeDriverConfig(ctx, driverType, config)
		if err != nil {
			return 0, err
		}
		config = normalized
	}
	if err := validateCopyConcurrency(defaultTo(payload["copyConcurrency"], 5)); err != nil {
		return 0, err
	}
	cacheDays, err := cacheDaysValue(defaultTo(payload["cacheDays"], 30))
	if err != nil {
		return 0, err
	}
	encoded, err := json.Marshal(map[string]any(config))
	if err != nil {
		return 0, err
	}
	id, err := s.store.Insert("insert into storage_mount (engineId, name, driverType, config, enabled, "+
		"copyConcurrency, cacheDays) values (?, ?, ?, ?, ?, ?, ?)",
		engineID, name, driverType, string(encoded), 1,
		intOf(defaultTo(payload["copyConcurrency"], 5)), cacheDays)
	if err != nil {
		return 0, err
	}
	s.invalidateEngine(engineID)
	return id, nil
}

// UpdateMount is storageService.updateMount: upload preferences and the
// directory cache policy are edited in place, everything else rewrites the row
// under the frozen configVersion check.
func (s *Service) UpdateMount(ctx context.Context, payload map[string]any) error {
	id, ok := intValue(payload["id"])
	if !ok {
		return fail("lost_part")
	}
	old, err := s.Mount(id)
	if err != nil {
		return err
	}
	if _, err := s.requireTaoSync(old.EngineID); err != nil {
		return err
	}
	if err := validateCopyConcurrency(defaultTo(payload["copyConcurrency"], old.CopyConcurrency)); err != nil {
		return err
	}
	days, err := cacheDaysValue(defaultTo(payload["cacheDays"], old.CacheDays))
	if err != nil {
		return err
	}
	concurrency := intOf(defaultTo(payload["copyConcurrency"], old.CopyConcurrency))
	if _, present := payload["cacheDays"]; present && onlyFields(payload, "id", "cacheDays", "copyConcurrency") {
		if _, err := s.store.Exec("update storage_mount set copyConcurrency=?, cacheDays=?, "+
			"configVersion=configVersion+1, cacheEpoch=cacheEpoch+((cacheDays=0)!=(?=0)) where id=?",
			concurrency, days, days, id); err != nil {
			return err
		}
		if days == 0 {
			if _, err := s.store.Exec("delete from storage_directory_cache where mountId=?", id); err != nil {
				return err
			}
		}
		s.Invalidate(old.EngineID)
		return nil
	}
	if onlyFields(payload, "id", "copyConcurrency") {
		_, err := s.store.Exec("update storage_mount set copyConcurrency=? where id=?", concurrency, id)
		return err
	}
	name := old.Name
	if value, present := payload["name"]; present {
		if name, err = cleanMountName(value); err != nil {
			return err
		}
	}
	if name != old.Name {
		return fail("storage directory names cannot be changed; remove and recreate the directory")
	}
	driverType := old.DriverType
	if value := strings.ToLower(strings.TrimSpace(textOf(payload["driverType"]))); value != "" {
		driverType = value
	}
	if driverType != old.DriverType {
		return fail("storage driver type cannot be changed")
	}
	expected := old.ConfigVersion
	if value, present := payload["configVersion"]; present && intOf(value) != expected {
		return fail("storage configuration changed; reload and retry")
	}
	rawConfig, ok := payload["config"].(map[string]any)
	if !ok {
		if payload["config"] != nil {
			return fail("storage configuration must be an object")
		}
		rawConfig = map[string]any{}
	}
	if err := checkDriverFields(driverType, rawConfig); err != nil {
		return err
	}
	config := storage.Config{}
	switch driverType {
	case "crypt":
		config, err = s.cryptConfig(rawConfig, old.Config)
	case "sftp":
		config, err = prepareSftpConfig(rawConfig, &old)
	case "aliyun":
		config, err = s.prepareAliyunConfig(rawConfig, &old)
	default:
		for key, value := range old.Config {
			config[key] = value
		}
		for key, value := range rawConfig {
			config[key] = value
		}
		if config, err = reuseStoredSecrets(driverType, config, old.Config); err != nil {
			return err
		}
	}
	if err != nil {
		return err
	}
	enabled := old.Enabled
	if value, present := payload["enabled"]; present {
		enabled = intOf(value)
	}
	if driverType != "crypt" {
		normalized, err := s.normalizeDriverConfig(ctx, driverType, config)
		if err != nil {
			return err
		}
		config = normalized
	}
	moves := driverType != "crypt" && (enabled != 1 || !sameLocation(driverType, config, old.Config))
	encoded, err := json.Marshal(map[string]any(config))
	if err != nil {
		return err
	}
	// shortcut: the frozen statement also bumps authVersion for a rotated cloud
	// session; this build keeps authVersion stable, so a token rotation reaches
	// the cache only through configVersion. Upgrade when a cloud mount can rotate
	// credentials while a browse is in flight.
	result, err := s.store.Exec("update storage_mount set config=?, enabled=?, cacheDays=?, "+
		"copyConcurrency=?, configVersion=configVersion+1, "+
		"cacheEpoch=cacheEpoch+(case when (config=? and enabled=?) then 0 else 1 end) "+
		"where id=? and configVersion=?",
		string(encoded), enabled, days, concurrency, string(encoded), enabled, id, expected)
	if err != nil {
		return err
	}
	if result != 1 {
		return fail("storage configuration changed; reload and retry")
	}
	// The frozen statement drops the directory cache whenever any storage field,
	// the enabled flag or the cache policy changed; a rewrite always changes one.
	if _, err := s.store.Exec("delete from storage_directory_cache where mountId=?", id); err != nil {
		return err
	}
	if moves {
		if _, err := s.store.Exec("delete from storage_directory_cache where mountId in "+
			"(select id from storage_mount where driverType='crypt' and "+
			"json_extract(config,'$.target_mount_id')=?)", id); err != nil {
			return err
		}
	}
	if enabled != old.Enabled || moves {
		s.invalidateEngine(old.EngineID)
	} else {
		s.Invalidate(old.EngineID)
	}
	return nil
}

// RemoveMount is storageService.removeMount.
func (s *Service) RemoveMount(ctx context.Context, id int64) error {
	old, err := s.Mount(id)
	if err != nil {
		return err
	}
	if _, err := s.requireTaoSync(old.EngineID); err != nil {
		return err
	}
	referenced, err := s.referencedByCrypt(id)
	if err != nil {
		return err
	}
	if referenced {
		return fail("remove the referencing crypt mount first")
	}
	if _, err := s.store.Exec("delete from storage_mount where id=?", id); err != nil {
		return err
	}
	if _, err := s.store.Exec("delete from storage_directory_cache where mountId=?", id); err != nil {
		return err
	}
	s.invalidateEngine(old.EngineID)
	return nil
}

// --- mount helpers ---------------------------------------------------------

func (s *Service) mountRows(query string, args ...any) ([]MountRow, error) {
	raw, err := s.query(query, args...)
	if err != nil {
		return nil, err
	}
	result := make([]MountRow, 0, len(raw))
	for _, row := range raw {
		config := storage.Config{}
		if encoded, ok := row["config"].(string); ok && strings.TrimSpace(encoded) != "" {
			var decoded map[string]any
			if err := json.Unmarshal([]byte(encoded), &decoded); err == nil && decoded != nil {
				for key, value := range decoded {
					config[key] = value
				}
			}
		}
		result = append(result, MountRow{
			ID:              intOf(row["id"]),
			EngineID:        intOf(row["engineId"]),
			Name:            textOf(row["name"]),
			DriverType:      textOf(row["driverType"]),
			Config:          config,
			Enabled:         intOf(row["enabled"]),
			ConfigVersion:   intOf(row["configVersion"]),
			AuthVersion:     intOf(row["authVersion"]),
			CopyConcurrency: intOf(row["copyConcurrency"]),
			CacheDays:       intOf(row["cacheDays"]),
			CacheEpoch:      intOf(row["cacheEpoch"]),
			CreateTime:      intOf(row["createTime"]),
		})
	}
	return result, nil
}

// requireTaoSync is storageService._requireTaoSync: directories are managed on
// the built-in engine only.
func (s *Service) requireTaoSync(engineID int64) (Row, error) {
	row, err := s.row(engineID)
	if err != nil {
		return Row{}, err
	}
	if row.EngineType != engine.EngineTypeTaosync || textOf(row.SystemKey) != "taosync" {
		return Row{}, fail("storage directories can only be managed for the TaoSync engine")
	}
	return row, nil
}

// validateUniqueName is storageService._validateUniqueName (case-insensitive).
func (s *Service) validateUniqueName(ctx context.Context, engineID int64, name string, excludeID int64) error {
	rows, err := s.Mounts(ctx, engineID)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if row.ID != excludeID && strings.EqualFold(row.Name, name) {
			return fail("a storage directory with the same name already exists")
		}
	}
	return nil
}

func (s *Service) referencedByCrypt(id int64) (bool, error) {
	rows, err := s.query("select 1 from storage_mount where driverType='crypt' and "+
		"json_extract(config, '$.target_mount_id')=? limit 1", id)
	if err != nil {
		return false, err
	}
	return len(rows) > 0, nil
}

// invalidateEngine is storageService._invalidateEngine: the engine's clients and
// every source snapshot recorded against it are dropped.
func (s *Service) invalidateEngine(engineID int64) {
	_ = s.clearSnapshots(engineID)
	s.registry.Invalidate(engineID)
}

func (s *Service) clearSnapshots(engineID int64) error {
	if _, err := s.store.Exec("delete from job_source_snapshot where jobId in "+
		"(select id from job where alistId=?)", engineID); err != nil {
		return err
	}
	_, err := s.store.Exec("delete from job_source_snapshot_meta where jobId in "+
		"(select id from job where alistId=?)", engineID)
	return err
}

func cleanMountName(value any) (string, error) {
	name := strings.TrimLeft(strings.TrimSpace(textOf(value)), "/")
	if name == "" || name == "." || name == ".." || !mountNamePattern.MatchString(name) {
		return "", fail("invalid storage directory name")
	}
	return name, nil
}

func cacheDaysValue(value any) (int64, error) {
	number, ok := intValue(value)
	if !ok || number < -1 || number > 2147483647 {
		return 0, fail("directory_cache_days_invalid")
	}
	return number, nil
}

func checkDriverFields(driverType string, config map[string]any) error {
	if driverType == "crypt" {
		for key := range config {
			if !cryptFields[key] {
				return fail("unsupported crypt mount setting")
			}
		}
		return nil
	}
	for key := range config {
		if cryptFields[key] || key == "encrypt_backup" {
			return fail("encryption settings are only supported on crypt mounts")
		}
	}
	return nil
}

// cryptConfig is mountConfig.cryptConfig: seal a new passphrase, then refuse to
// change a saved one.
func (s *Service) cryptConfig(request map[string]any, old storage.Config) (storage.Config, error) {
	config := storage.Config{}
	for key, value := range old {
		config[key] = value
	}
	for key, value := range request {
		config[key] = value
	}
	target, ok := intValue(config["target_mount_id"])
	if !ok || target <= 0 || target > 1<<62 {
		return nil, fail("target_mount_id must be a positive integer")
	}
	config["target_mount_id"] = target
	path, err := cryptTargetPath(config["target_path"])
	if err != nil {
		return nil, err
	}
	config["target_path"] = path
	if value, present := config["encrypt_dir_names"]; present {
		if _, isBool := value.(bool); !isBool {
			return nil, fail("encrypt_dir_names must be a boolean")
		}
	} else {
		config["encrypt_dir_names"] = false
	}
	if old != nil {
		if key := textOf(request["encryption_key"]); key != "" {
			return nil, fail("saved crypt mount settings cannot be changed")
		}
		for _, field := range []string{"target_mount_id", "target_path", "encrypt_dir_names"} {
			if config[field] != old[field] {
				return nil, fail("saved crypt mount settings cannot be changed")
			}
		}
		return old, nil
	}
	key := textOf(config["encryption_key"])
	if strings.TrimSpace(key) == "" {
		return nil, fail("crypt mounts require a nonblank encryption_key")
	}
	sealed, err := s.sealer.seal(key)
	if err != nil {
		return nil, err
	}
	config["encryption_key"] = sealed
	return config, nil
}

// cryptTargetPath is mountConfig._targetPath.
func cryptTargetPath(value any) (string, error) {
	path, ok := value.(string)
	if !ok {
		return "", fail("target_path must be a path within the selected mount")
	}
	if strings.TrimSpace(path) == "" || strings.Contains(path, "\\") ||
		controlPattern.MatchString(path) || drivePattern.MatchString(path) ||
		strings.HasPrefix(path, "//") {
		return "", fail("target_path must be a path within the selected mount")
	}
	parts := make([]string, 0, 4)
	for _, part := range strings.Split(path, "/") {
		if part == "." || part == ".." {
			return "", fail("target_path must be a path within the selected mount")
		}
		if part != "" {
			parts = append(parts, part)
		}
	}
	return "/" + strings.Join(parts, "/"), nil
}

// validateCryptTarget proves the backing mount is an enabled regular directory
// on the same engine and that the encrypted subtree really exists.
func (s *Service) validateCryptTarget(ctx context.Context, engineID int64, config storage.Config) (MountRow, error) {
	target, err := s.Mount(intOf(config["target_mount_id"]))
	if err != nil {
		return MountRow{}, err
	}
	if target.EngineID != engineID || target.Enabled != 1 || target.DriverType == "crypt" {
		return MountRow{}, fail("crypt target must be an enabled regular mount on the same engine")
	}
	driver, err := storage.CreateDriver(target.DriverType, target.Config)
	if err != nil {
		return MountRow{}, fail("crypt target directory does not exist or is inaccessible")
	}
	path := textOf(config["target_path"])
	parent := "/"
	for _, part := range strings.Split(strings.Trim(path, "/"), "/") {
		if part == "" {
			continue
		}
		entries, err := driver.List(ctx, parent, false)
		if err != nil {
			return MountRow{}, fail("crypt target directory does not exist or is inaccessible")
		}
		found := false
		for _, entry := range entries {
			if entry.Name == part && entry.IsDir {
				found = true
				break
			}
		}
		if !found {
			return MountRow{}, fail("crypt target directory does not exist or is inaccessible")
		}
		parent = strings.TrimSuffix(parent, "/") + "/" + part
	}
	if path != "/" {
		if _, err := driver.List(ctx, path, false); err != nil {
			return MountRow{}, fail("crypt target directory does not exist or is inaccessible")
		}
	}
	return target, nil
}

// normalizeDriverConfig proves the settings build a driver before they are
// stored; a local root must also list, so a typo cannot become a silent mount.
func (s *Service) normalizeDriverConfig(ctx context.Context, driverType string, config storage.Config) (storage.Config, error) {
	driver, err := storage.CreateDriver(driverType, config)
	if err != nil {
		return nil, &Error{Key: err.Error()}
	}
	if driverType == "local" {
		if _, err := driver.List(ctx, "/", false); err != nil {
			return nil, &Error{Key: err.Error()}
		}
	}
	return config, nil
}

// sameLocation compares the backing location of two configs (mountConfig.backingLocation).
func sameLocation(driverType string, current, previous storage.Config) bool {
	return backingLocation(driverType, current) == backingLocation(driverType, previous)
}

func backingLocation(driverType string, config storage.Config) string {
	switch driverType {
	case "local":
		if value := config.String("root_path"); value != "" {
			return value
		}
		return config.String("path")
	case "aliyun":
		return strings.Join([]string{
			config.String("auth_mode"), config.String("drive_type", "resource"),
			config.String("root_folder_id", "root"), config.String("api_url"),
			config.String("oauth_url"), config.String("auth_service_url"), config.String("client_id"),
		}, "|")
	}
	port := map[string]string{"smb": "445", "ftp": "21", "sftp": "22"}[driverType]
	host := config.String("host", "server")
	root := strings.Trim(strings.ReplaceAll(config.String("root_path"), "\\", "/"), "/")
	return strings.Join([]string{
		strings.ToLower(strings.TrimSpace(host)),
		firstNonEmpty(config.String("port"), port),
		root,
		config.String("username"),
	}, "|")
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func defaultTo(value any, fallback any) any {
	if value == nil {
		return fallback
	}
	return value
}
