package engines

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"taosync/internal/storage"
)

// LocalBrowse is discoveryService.localBrowse: the safe child directories of one
// absolute path, plus its parent and the filesystem roots.
func LocalBrowse(path string) (map[string]any, error) {
	boundary := storage.DefaultBoundary()
	current, err := browsePath(path, boundary)
	if err != nil {
		return nil, err
	}
	var parent any
	if up := filepath.Dir(current); filepath.Clean(up) != filepath.Clean(current) {
		parent = up
	}
	entries, err := os.ReadDir(current)
	if err != nil {
		return nil, fail("local browse path is not accessible")
	}
	directories := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		child := filepath.Join(current, entry.Name())
		if err := boundary.Check(child, true); err != nil {
			continue
		}
		directories = append(directories, map[string]any{"name": entry.Name(), "path": child})
	}
	sort.SliceStable(directories, func(i, j int) bool {
		return strings.ToLower(directories[i]["name"].(string)) <
			strings.ToLower(directories[j]["name"].(string))
	})
	return map[string]any{
		"path":        current,
		"parent":      parent,
		"roots":       filesystemRoots(boundary),
		"directories": directories,
	}, nil
}

// browsePath is discoveryService._browse_path.
func browsePath(path string, boundary *storage.Boundary) (string, error) {
	if path == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return "", fail("local browse path is not accessible")
		}
		path = cwd
		for {
			if err := boundary.Check(storage.CanonicalPath(path), true); err == nil {
				break
			}
			up := filepath.Dir(path)
			if up == path {
				return "", fail("local browse path is protected")
			}
			path = up
		}
	}
	if strings.Contains(path, "\x00") || !filepath.IsAbs(path) {
		return "", fail("local browse path must be absolute")
	}
	current := storage.CanonicalPath(path)
	if err := boundary.Check(current, true); err != nil {
		return "", fail("local browse path is protected")
	}
	info, err := os.Lstat(current)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", fail("local browse path must be an existing directory")
	}
	return current, nil
}

// filesystemRoots is discoveryService._filesystem_roots.
func filesystemRoots(boundary *storage.Boundary) []map[string]any {
	candidates := make([][2]string, 0, 4)
	if os.PathSeparator == '\\' {
		for letter := 'A'; letter <= 'Z'; letter++ {
			drive := string(letter) + ":"
			candidates = append(candidates, [2]string{drive, drive + "\\"})
		}
	} else {
		candidates = append(candidates, [2]string{"/", "/"})
		if home, err := os.UserHomeDir(); err == nil && home != "/" {
			candidates = append(candidates, [2]string{"home", home})
		}
		if cwd, err := os.Getwd(); err == nil {
			candidates = append(candidates, [2]string{"cwd", cwd})
		}
	}
	seen := map[string]bool{}
	roots := make([]map[string]any, 0, len(candidates))
	for _, candidate := range candidates {
		path := storage.CanonicalPath(candidate[1])
		if err := boundary.Check(path, true); err != nil {
			continue
		}
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		key := strings.ToLower(path)
		if seen[key] {
			continue
		}
		seen[key] = true
		roots = append(roots, map[string]any{"name": candidate[0], "path": path})
	}
	return roots
}

// SMBDiscover is discoveryService.smbDiscover: a bounded sweep of the local IPv4
// subnets for hosts listening on 445. The result is cached for 60 seconds so a
// picker that opens and closes does not rescan.
func SMBDiscover() (map[string]any, error) {
	smbCache.mutex.Lock()
	if time.Since(smbCache.at) < time.Minute && smbCache.value != nil {
		value := smbCache.value
		smbCache.mutex.Unlock()
		return value, nil
	}
	smbCache.mutex.Unlock()

	addresses := localIPv4()
	candidates := candidateHosts(addresses)
	reachable := make([]string, 0, len(candidates))
	var mutex sync.Mutex
	var wait sync.WaitGroup
	slots := make(chan struct{}, 64)
	for _, address := range candidates {
		wait.Add(1)
		go func(target string) {
			defer wait.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			connection, err := net.DialTimeout("tcp", net.JoinHostPort(target, "445"), 400*time.Millisecond)
			if err != nil {
				return
			}
			_ = connection.Close()
			mutex.Lock()
			reachable = append(reachable, target)
			mutex.Unlock()
		}(address)
	}
	wait.Wait()
	sort.Strings(reachable)
	devices := make([]map[string]any, 0, len(reachable))
	for _, address := range reachable {
		devices = append(devices, map[string]any{"address": address, "name": address})
	}
	value := map[string]any{"devices": devices, "addresses": addresses}
	smbCache.mutex.Lock()
	smbCache.value = value
	smbCache.at = time.Now()
	smbCache.mutex.Unlock()
	return value, nil
}

var smbCache struct {
	mutex sync.Mutex
	at    time.Time
	value map[string]any
}

// localIPv4 lists this host's private IPv4 addresses.
func localIPv4() []string {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	result := make([]string, 0, 4)
	for _, item := range interfaces {
		if item.Flags&net.FlagUp == 0 || item.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := item.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			network, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			if v4 := network.IP.To4(); v4 != nil && v4.IsPrivate() {
				result = append(result, v4.String())
			}
		}
	}
	sort.Strings(result)
	return result
}

// candidateHosts expands each local /24 into probe targets.
func candidateHosts(addresses []string) []string {
	seen := map[string]bool{}
	result := make([]string, 0, len(addresses)*254)
	for _, address := range addresses {
		parsed := net.ParseIP(address).To4()
		if parsed == nil {
			continue
		}
		prefix := parsed.String()[:strings.LastIndex(parsed.String(), ".")+1]
		for host := 1; host <= 254; host++ {
			target := prefix + strconv.Itoa(host)
			if target == address || seen[target] {
				continue
			}
			seen[target] = true
			result = append(result, target)
		}
	}
	return result
}

// SMBShares is storageService.discoverSmbShares. The SMB driver in this build
// addresses one known share, so enumerating a host's share list is reported
// rather than guessed (see NOTES-w8.md).
func (s *Service) SMBShares(payload map[string]any) (any, error) {
	if _, err := s.networkRequestConfig(payload, "smb"); err != nil {
		return nil, err
	}
	return nil, fail("SMB share discovery is not available in this build; enter the share name directly")
}

// SFTPProbe is storageService.testSftp: prove the credentials by listing "/".
func (s *Service) SFTPProbe(ctx context.Context, payload map[string]any) (any, error) {
	config, err := s.sftpRequestConfig(payload)
	if err != nil {
		return nil, err
	}
	driver, err := storage.CreateDriver("sftp", config)
	if err != nil {
		return nil, &Error{Key: err.Error()}
	}
	entries, err := storage.ListFiltered(ctx, driver, "/", nil, true)
	if err != nil {
		return nil, &Error{Key: err.Error()}
	}
	return map[string]any{"entries": len(entries)}, nil
}

// SFTPBrowse is storageService.browseSftp.
func (s *Service) SFTPBrowse(ctx context.Context, payload map[string]any) (any, error) {
	path, present := payload["path"]
	if !present {
		return nil, fail("SFTP browse path is required")
	}
	config, err := s.sftpRequestConfig(payload)
	if err != nil {
		return nil, err
	}
	driver, err := storage.CreateDriver("sftp", config)
	if err != nil {
		return nil, &Error{Key: err.Error()}
	}
	return folderListing(ctx, driver, textOf(path), "")
}

// RemoteFolder is storageService.remoteFolder: browse, and optionally create, a
// directory on an SMB/FTP/SFTP target straight from the picker.
func (s *Service) RemoteFolder(ctx context.Context, payload map[string]any, create bool) (any, error) {
	kind := textOf(payload["driverType"])
	if kind != "smb" && kind != "ftp" && kind != "sftp" {
		return nil, fail("picker_mount_type_mismatch")
	}
	parent := textOf(payload["path"])
	if !strings.HasPrefix(parent, "/") {
		return nil, fail("picker_invalid_parent")
	}
	normalized, err := storage.NormalizePath(parent, true)
	if err != nil || normalized != parent {
		return nil, fail("picker_invalid_parent")
	}
	name := ""
	if create {
		if name, err = folderName(payload["name"]); err != nil {
			return nil, err
		}
	}
	var config storage.Config
	if kind == "sftp" {
		config, err = s.sftpRequestConfig(payload)
	} else {
		config, err = s.networkRequestConfig(payload, kind)
	}
	if err != nil {
		return nil, err
	}
	driver, err := storage.CreateDriver(kind, config)
	if err != nil {
		return nil, &Error{Key: err.Error()}
	}
	return folderListing(ctx, driver, parent, name)
}

// AliyunBrowse is storageService.browseAliyun. The Go driver addresses folders by
// path rather than by file id, so a returned id is that child's path and can be
// fed straight back as parentId.
func (s *Service) AliyunBrowse(ctx context.Context, payload map[string]any, create bool) (any, error) {
	engineID := intOf(payload["engineId"])
	if _, err := s.requireTaoSync(engineID); err != nil {
		return nil, err
	}
	rawConfig, ok := payload["config"].(map[string]any)
	if !ok {
		if payload["config"] != nil {
			return nil, fail("storage configuration must be an object")
		}
		rawConfig = map[string]any{}
	}
	var old *MountRow
	if id := textOf(payload["mountId"]); id != "" {
		row, err := s.Mount(intOf(payload["mountId"]))
		if err != nil {
			return nil, err
		}
		if row.EngineID != engineID || row.DriverType != "aliyun" {
			return nil, fail("storage directory does not belong to the selected Aliyun engine")
		}
		old = &row
	}
	if err := checkDriverFields("aliyun", rawConfig); err != nil {
		return nil, err
	}
	config, err := s.prepareAliyunConfig(rawConfig, old)
	if err != nil {
		return nil, err
	}
	driver, err := storage.CreateDriver("aliyun", config)
	if err != nil {
		return nil, &Error{Key: err.Error()}
	}
	parentID := textOf(payload["parentId"])
	if parentID == "" || parentID == "root" {
		parentID = "/"
	} else if !strings.HasPrefix(parentID, "/") {
		return nil, fail("picker_invalid_parent")
	}
	if create {
		name, err := folderName(payload["name"])
		if err != nil {
			return nil, err
		}
		path, err := storage.ChildPath(parentID, name)
		if err != nil {
			return nil, &Error{Key: err.Error()}
		}
		entries, err := storage.ListFiltered(ctx, driver, parentID, nil, false)
		if err != nil {
			return nil, &Error{Key: err.Error()}
		}
		for _, entry := range entries {
			if entry.Name == name {
				return nil, fail("directory_name_exists")
			}
		}
		if err := driver.Mkdir(ctx, path); err != nil {
			return nil, &Error{Key: err.Error()}
		}
		return map[string]any{"directory": map[string]any{"id": path, "name": name}}, nil
	}
	entries, err := storage.ListFiltered(ctx, driver, parentID, func(_ string, isDir bool) bool {
		return isDir
	}, false)
	if err != nil {
		return nil, &Error{Key: err.Error()}
	}
	directories := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		directories = append(directories, map[string]any{
			"id":   strings.TrimSuffix(parentID, "/") + "/" + entry.Name,
			"name": entry.Name,
		})
	}
	return map[string]any{"directories": directories}, nil
}

// CloudFileOperation is storageService.cloudFileOperation.
func (s *Service) CloudFileOperation(ctx context.Context, payload map[string]any) (any, error) {
	engineID := intOf(payload["engineId"])
	if _, err := s.requireTaoSync(engineID); err != nil {
		return nil, err
	}
	action := textOf(payload["action"])
	if action == "fileTask" || action == "fileCancel" {
		client, err := s.Client(ctx, engineID)
		if err != nil {
			return nil, err
		}
		taskID := textOf(payload["taskId"])
		if action == "fileCancel" {
			if err := client.CopyTaskCancel(ctx, taskID); err != nil {
				return nil, &Error{Key: err.Error()}
			}
			info, err := client.TaskInfo(ctx, taskID)
			if err != nil {
				return nil, &Error{Key: err.Error()}
			}
			return info, nil
		}
		info, err := client.TaskInfo(ctx, taskID)
		if err != nil {
			return nil, &Error{Key: err.Error()}
		}
		if truthy(payload["forget"]) && (info.State == 2 || info.State == 4 || info.State == 7) {
			_ = client.CopyTaskDelete(ctx, taskID)
		}
		return info, nil
	}
	row, err := s.aliyunMountFor(ctx, engineID, textOf(payload["path"]))
	if err != nil {
		return nil, err
	}
	driver, err := storage.CreateDriver("aliyun", row.Config)
	if err != nil {
		return nil, &Error{Key: err.Error()}
	}
	switch action {
	case "fileList":
		path := textOf(payload["path"])
		entries, err := storage.ListFiltered(ctx, driver, path, nil, true)
		if err != nil {
			return nil, &Error{Key: err.Error()}
		}
		items := make([]map[string]any, 0, len(entries))
		for _, entry := range entries {
			items = append(items, map[string]any{
				"name":  entry.Name,
				"isDir": entry.IsDir,
				"size":  entry.SizeOrZero(),
			})
		}
		return items, nil
	case "fileRename":
		relocator, ok := driver.(storage.Relocator)
		if !ok {
			return nil, fail("this storage directory cannot rename files")
		}
		if err := relocator.Rename(ctx, textOf(payload["path"]), textOf(payload["name"])); err != nil {
			return nil, &Error{Key: err.Error()}
		}
		return map[string]any{"taskId": "rename:" + textOf(payload["path"])}, nil
	case "fileMove":
		relocator, ok := driver.(storage.Relocator)
		if !ok {
			return nil, fail("this storage directory cannot move files")
		}
		if err := relocator.Move(ctx, textOf(payload["path"]), textOf(payload["destination"]), nil, nil); err != nil {
			return nil, &Error{Key: err.Error()}
		}
		return map[string]any{"taskId": "move:" + textOf(payload["path"])}, nil
	}
	return nil, fail("unknown cloud file action")
}

// aliyunMountFor finds the enabled Aliyun directory that owns a virtual path.
func (s *Service) aliyunMountFor(ctx context.Context, engineID int64, path string) (MountRow, error) {
	normalized, err := storage.NormalizePath(path, false)
	if err != nil {
		return MountRow{}, &Error{Key: err.Error()}
	}
	rows, err := s.Mounts(ctx, engineID)
	if err != nil {
		return MountRow{}, err
	}
	for _, row := range rows {
		root := "/" + row.Name
		if normalized == root || strings.HasPrefix(normalized, root+"/") {
			if row.DriverType != "aliyun" {
				return MountRow{}, fail("cloud file management requires an Aliyun storage directory")
			}
			decorated := row
			decorated.Config = storage.Config{}
			for key, value := range row.Config {
				decorated.Config[key] = value
			}
			decorated.Config["root_folder_id"] = "root"
			return decorated, nil
		}
	}
	return MountRow{}, fail("cloud file management requires an Aliyun storage directory")
}

// --- picker plumbing -------------------------------------------------------

// networkRequestConfig is storageService._networkRequestConfig.
func (s *Service) networkRequestConfig(payload map[string]any, driverType string) (storage.Config, error) {
	engineID := intOf(payload["engineId"])
	if _, err := s.requireTaoSync(engineID); err != nil {
		return nil, err
	}
	rawConfig, ok := payload["config"].(map[string]any)
	if !ok {
		if payload["config"] != nil {
			return nil, fail("storage configuration must be an object")
		}
		rawConfig = map[string]any{}
	}
	var old *MountRow
	if id := textOf(payload["mountId"]); id != "" {
		row, err := s.Mount(intOf(payload["mountId"]))
		if err != nil {
			return nil, err
		}
		if row.EngineID != engineID {
			return nil, fail("storage directory does not belong to the selected engine")
		}
		if row.DriverType != driverType {
			return nil, fail("picker_mount_type_mismatch")
		}
		old = &row
	}
	config := storage.Config{}
	if old != nil {
		for key, value := range old.Config {
			config[key] = value
		}
	}
	for key, value := range rawConfig {
		config[key] = value
	}
	// A masked password may only be reused for the same host/port/user/TLS state.
	if textOf(rawConfig["password"]) == "" && old != nil {
		sameIdentity := networkIdentity(driverType, config) == networkIdentity(driverType, old.Config)
		if sameIdentity && truthy(config["tls"]) == truthy(old.Config["tls"]) {
			config["password"] = textOf(old.Config["password"])
		} else {
			config["password"] = ""
		}
	}
	if err := checkDriverFields(driverType, rawConfig); err != nil {
		return nil, err
	}
	if driverType == "smb" && strings.EqualFold(strings.Trim(strings.TrimSpace(textOf(config["share"])), "\\/"), "ipc$") {
		return nil, fail("picker_smb_share_unavailable")
	}
	return config, nil
}

// sftpRequestConfig is storageService._sftpRequestConfig.
func (s *Service) sftpRequestConfig(payload map[string]any) (storage.Config, error) {
	engineID := intOf(payload["engineId"])
	if _, err := s.requireTaoSync(engineID); err != nil {
		return nil, err
	}
	rawConfig, ok := payload["config"].(map[string]any)
	if !ok {
		if payload["config"] != nil {
			return nil, fail("storage configuration must be an object")
		}
		rawConfig = map[string]any{}
	}
	var old *MountRow
	if id := textOf(payload["mountId"]); id != "" {
		row, err := s.Mount(intOf(payload["mountId"]))
		if err != nil {
			return nil, err
		}
		if row.EngineID != engineID {
			return nil, fail("storage directory does not belong to the selected engine")
		}
		if row.DriverType != "sftp" {
			return nil, fail("storage directory is not an SFTP mount")
		}
		old = &row
	}
	if err := checkDriverFields("sftp", rawConfig); err != nil {
		return nil, err
	}
	return prepareSftpConfig(rawConfig, old)
}

// folderListing lists directories under parent and, when name is set, also
// proves the child does not exist yet before creating it.
func folderListing(ctx context.Context, driver storage.Driver, parent, name string) (any, error) {
	entries, err := storage.ListFiltered(ctx, driver, parent, func(child string, isDir bool) bool {
		return isDir || child == name
	}, false)
	if err != nil {
		return nil, &Error{Key: err.Error()}
	}
	if name == "" {
		directories := make([]map[string]any, 0, len(entries))
		for _, entry := range entries {
			if !entry.IsDir {
				continue
			}
			path, err := storage.ChildPath(parent, entry.Name)
			if err != nil {
				continue
			}
			directories = append(directories, map[string]any{"name": entry.Name, "path": path})
		}
		return map[string]any{"directories": directories}, nil
	}
	for _, entry := range entries {
		if entry.Name == name {
			return nil, fail("directory_name_exists")
		}
	}
	path, err := storage.ChildPath(parent, name)
	if err != nil {
		return nil, &Error{Key: err.Error()}
	}
	if err := driver.Mkdir(ctx, path); err != nil {
		return nil, &Error{Key: err.Error()}
	}
	return map[string]any{"directory": map[string]any{"name": name, "path": path}}, nil
}

// folderName is storageService._folderName.
func folderName(value any) (string, error) {
	name, ok := value.(string)
	if !ok || strings.TrimSpace(name) == "" || name == "." || name == ".." ||
		strings.ContainsAny(name, "/\\") || controlPattern.MatchString(name) {
		return "", fail("invalid_directory_name")
	}
	return name, nil
}
