package engine

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"taosync/internal/storage"
)

type mountSpace struct {
	kind, host, share, user string
	port                    int
}

func defaultString(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

// canonicalLocal resolves existing symlinks even for a child that was just deleted.
func canonicalLocal(name string) string {
	if resolved, err := filepath.EvalSymlinks(name); err == nil {
		return resolved
	}
	parent := filepath.Dir(name)
	if parent == name {
		return name
	}
	return filepath.Join(canonicalLocal(parent), filepath.Base(name))
}

func mountPath(m Mount, relative string) (mountSpace, string, bool) {
	cfg := m.Config
	root := strings.ReplaceAll(cfg.String("root_path"), "\\", "/")
	space := mountSpace{kind: m.DriverType}
	switch m.DriverType {
	case "local":
		root = cfg.String("root_path", "path")
		if root == "" {
			return space, "", false
		}
		if strings.HasPrefix(root, "~/") {
			if home, err := os.UserHomeDir(); err == nil {
				root = filepath.Join(home, root[2:])
			}
		}
		absolute, err := filepath.Abs(filepath.Join(root, filepath.FromSlash(strings.Trim(relative, "/"))))
		if err != nil {
			return space, "", false
		}
		return space, filepath.ToSlash(canonicalLocal(absolute)), true
	case "smb", "ftp", "sftp":
		space.host = strings.TrimSuffix(strings.ToLower(cfg.String("host", "server")), ".")
		switch m.DriverType {
		case "smb":
			space.share = strings.ToLower(strings.Trim(cfg.String("share"), "/\\"))
			space.port = cfg.Int(445, "port")
			if space.share == "" {
				return space, "", false
			}
		case "ftp":
			space.user = defaultString(cfg.String("username"), "anonymous")
			space.port = cfg.Int(21, "port")
		case "sftp":
			space.user = cfg.String("username")
			space.port = cfg.Int(22, "port")
			if space.user == "" {
				return space, "", false
			}
		}
		return space, path.Join("/", root, relative), space.host != ""
	}
	return space, "", false
}

func apiIdentity(cfg storage.Config) string {
	raw := defaultString(cfg.String("api_url"), storage.AliyunAPIURL)
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	u.Host = strings.ToLower(u.Host)
	u.Scheme = strings.ToLower(u.Scheme)
	if (u.Scheme == "https" && u.Port() == "443") || (u.Scheme == "http" && u.Port() == "80") {
		u.Host = strings.TrimSuffix(u.Host, ":"+u.Port())
	}
	u.Path = strings.TrimSuffix(path.Clean("/"+u.Path), "/")
	return u.String()
}

func cloudAccount(cfg storage.Config) string {
	token, client := cfg.String("refresh_token"), cfg.String("client_id")
	if token == "" || client == "" {
		return ""
	}
	identity := fmt.Sprintf("token:%x", sha256.Sum256([]byte(token)))
	parts := strings.Split(token, ".")
	if len(parts) > 1 {
		b, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
		var claims struct{ Sub any }
		if err == nil && json.Unmarshal(b, &claims) == nil && claims.Sub != nil {
			identity = fmt.Sprint("subject:", claims.Sub)
		}
	}
	return client + "\x00" + identity
}

func sameDrive(a, b storage.Config) bool {
	if apiIdentity(a) != apiIdentity(b) {
		return false
	}
	x, y := a.String("drive_id"), b.String("drive_id")
	if x != "" && y != "" {
		return x == y
	}
	account := cloudAccount(a)
	return account != "" && account == cloudAccount(b) && defaultString(a.String("drive_type"), "resource") == defaultString(b.String("drive_type"), "resource")
}

// relativeAlias maps a change to a view of the same storage. Root means the
// changed path contains the other mount or the cloud ancestry is unknown.
func relativeAlias(source Mount, relative string, other Mount) (string, bool) {
	if source.ID == other.ID {
		return path.Clean("/" + relative), true
	}
	if source.DriverType != other.DriverType {
		return "", false
	}
	if source.DriverType == "aliyun" {
		if !sameDrive(source.Config, other.Config) {
			return "", false
		}
		if defaultString(source.Config.String("root_folder_id"), "root") == defaultString(other.Config.String("root_folder_id"), "root") {
			return path.Clean("/" + relative), true
		}
		return "/", true
	}
	left, child, ok := mountPath(source, relative)
	right, base, found := mountPath(other, "/")
	if !ok || !found || left != right {
		return "", false
	}
	a, b := strings.TrimRight(child, "/"), strings.TrimRight(base, "/")
	if source.DriverType == "smb" || (source.DriverType == "local" && runtime.GOOS == "windows") {
		a, b = strings.ToLower(a), strings.ToLower(b)
	}
	if a == b || strings.HasPrefix(b, a+"/") {
		return "/", true
	}
	if !strings.HasPrefix(a, b+"/") {
		return "", false
	}
	parts := strings.Split(strings.Trim(child, "/"), "/")
	n := strings.Count(strings.TrimPrefix(a, b+"/"), "/") + 1
	return "/" + strings.Join(parts[len(parts)-n:], "/"), true
}

func (c *InternalClient) backing(m Mount, relative string) (Mount, string, bool) {
	if m.DriverType != "crypt" {
		return m, relative, true
	}
	for _, candidate := range c.mounts {
		if candidate.ID == m.TargetMountID {
			return candidate, path.Clean("/" + m.TargetPath), true
		}
	}
	return Mount{}, "", false
}

func subtreeOverlap(a, b string) bool {
	a, b = strings.TrimRight(a, "/"), strings.TrimRight(b, "/")
	return a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

func (c *InternalClient) PathsOverlap(first, second string) bool {
	a, x, e := c.Resolve(first)
	b, y, f := c.Resolve(second)
	if e != nil || f != nil {
		return false
	}
	if a.ID == b.ID {
		return subtreeOverlap(strings.ToLower(x), strings.ToLower(y))
	}
	a, x, ok := c.backing(a, x)
	b, y, found := c.backing(b, y)
	if !ok || !found {
		return true
	}
	alias, ok := relativeAlias(a, x, b)
	if !ok {
		return false
	}
	if a.DriverType == "smb" || (a.DriverType == "local" && runtime.GOOS == "windows") {
		alias, y = strings.ToLower(alias), strings.ToLower(y)
	}
	return subtreeOverlap(alias, y)
}

func (c *InternalClient) EachAlias(m Mount, relative string, visit func(Mount, string, bool)) {
	physical, x, ok := c.backing(m, relative)
	if !ok {
		return
	}
	for _, other := range c.mounts {
		if other.ID == m.ID {
			continue
		}
		backing, root, ok := c.backing(other, "/")
		if !ok {
			continue
		}
		mapped, ok := relativeAlias(physical, x, backing)
		if !ok {
			continue
		}
		encrypted := m.DriverType == "crypt" || other.DriverType == "crypt"
		if encrypted {
			if !subtreeOverlap(strings.ToLower(mapped), strings.ToLower(root)) {
				continue
			}
			if other.DriverType == "crypt" {
				mapped = "/"
			}
		}
		visit(other, mapped, encrypted)
	}
}
