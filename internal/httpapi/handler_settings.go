package httpapi

import (
	"math"
	"net/http"
	"net/url"
	"strings"

	"taosync/internal/auth"
	"taosync/internal/config"
)

// settings implements controller/systemController.Settings.
func (s *Server) settings(w http.ResponseWriter, r *http.Request, ctx *Context) (any, error) {
	switch r.Method {
	case http.MethodGet:
		return s.cfg.Editable(), nil
	case http.MethodPut:
		settingsArg := ctx.Request.Get("settings")
		values, err := settingsArg.Object()
		if err != nil {
			return nil, err
		}
		normalized, err := normalizeSettings(values, ctx)
		if err != nil {
			return nil, err
		}
		return s.cfg.SaveSettings(normalized)
	}
	return nil, NotImplemented(ctx, r.Method+" "+r.URL.Path)
}

// normalizeSettings is config.updateSettings validation, in the same order.
func normalizeSettings(values map[string]any, ctx *Context) (map[string]any, error) {
	if len(values) == 0 {
		return nil, Errorf("Unsupported settings")
	}
	normalized := make(map[string]any, len(values))
	for key, value := range values {
		switch key {
		case config.ConfigKeyAnonymousStats:
			boolean, ok := value.(bool)
			if !ok {
				return nil, Errorf(ctx.Text("invalid_stats_setting"))
			}
			normalized[key] = boolean
		case config.ConfigKeyAliyunAuthServer:
			text, ok := value.(string)
			if !ok {
				return nil, Errorf("aliyun_auth_server must be an HTTP(S) URL")
			}
			text = strings.TrimRight(strings.TrimSpace(text), "/")
			parsed, parseErr := url.Parse(text)
			if parseErr != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") ||
				parsed.Hostname() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
				return nil, Errorf("aliyun_auth_server must be an HTTP(S) URL")
			}
			normalized[key] = text
		case config.ConfigKeyTaskSave, config.ConfigKeyTimeout, config.ConfigKeySourceFullScanDays:
			number, ok := numeric(value)
			if !ok || math.IsNaN(number) || math.IsInf(number, 0) || number < 0 {
				return nil, Errorf(key + " must be a non-negative number")
			}
			if key != config.ConfigKeySourceFullScanDays {
				if number != math.Trunc(number) {
					return nil, Errorf(key + " must be an integer")
				}
				normalized[key] = int(number)
				continue
			}
			normalized[key] = number
		default:
			return nil, Errorf("Unsupported settings")
		}
	}
	return normalized, nil
}

// numeric converts a JSON number to float64, rejecting booleans the way the frozen
// isinstance(value, bool) check does.
func numeric(value any) (float64, bool) {
	switch v := value.(type) {
	case float64:
		return v, true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	}
	return 0, false
}

// apiKeySettings implements controller/systemController.ApiKey.
func (s *Server) apiKeySettings(w http.ResponseWriter, r *http.Request, ctx *Context) (any, error) {
	// The frozen handler reads req.get('scope'): the query for GET and the JSON body
	// for PUT, both of which land in the parsed payload.
	scopeArg := ctx.Request.Get("scope").String()
	if scopeArg == "" {
		scopeArg = ctx.Request.QueryValue("scope")
	}
	scope := auth.NormalizeScope(scopeArg)
	if _, ok := auth.APIKeyTable(scope); !ok {
		return nil, KeyError("api_key_unknown_action")
	}
	w.Header().Set("Cache-Control", "no-store")
	switch r.Method {
	case http.MethodGet:
		enabled, err := s.sessions.APIKeyEnabled(scope)
		if err != nil {
			return nil, err
		}
		return map[string]any{"enabled": enabled}, nil
	case http.MethodPut:
		action := ctx.Request.Get("action").String()
		if action != "disable" && action != "enable" && action != "reset" {
			return nil, KeyError("api_key_unknown_action")
		}
		return s.changeAPIKey(scope, action, ctx.User.ID)
	}
	return nil, NotImplemented(ctx, r.Method+" "+r.URL.Path)
}

// changeAPIKey is apiKey.change: enable inserts a row, reset rotates the existing
// digest, disable deletes it. A key is only returned for the operation that
// created or rotated it.
func (s *Server) changeAPIKey(scope, action string, userID int64) (any, error) {
	table, _ := auth.APIKeyTable(scope)
	switch action {
	case "disable":
		if _, err := s.store.Exec("delete from " + table + " where slot=1"); err != nil {
			return nil, err
		}
		return map[string]any{"enabled": false}, nil
	}
	key, err := auth.GenerateAPIKey(scope, randomHex)
	if err != nil {
		return nil, err
	}
	digest := auth.KeyDigest(key)
	if action == "enable" {
		// insert or ignore: an existing row means the key was already issued and
		// must not be replaced silently.
		affected, execErr := s.store.Exec("insert or ignore into "+table+
			"(slot, userId, digest) values (1, ?, ?)", userID, digest)
		if execErr != nil {
			return nil, execErr
		}
		if affected == 0 {
			return map[string]any{"enabled": true}, nil
		}
		return map[string]any{"enabled": true, "key": key}, nil
	}
	affected, err := s.store.Exec("update "+table+" set digest=?, userId=? where slot=1", digest, userID)
	if err != nil {
		return nil, err
	}
	if affected == 0 {
		return nil, KeyError("api_key_enable_first")
	}
	return map[string]any{"enabled": true, "key": key}, nil
}

// language implements controller/systemController.Language.
func (s *Server) language(w http.ResponseWriter, r *http.Request, ctx *Context) (any, error) {
	switch r.Method {
	case http.MethodGet:
		return s.languages.Get(), nil
	case http.MethodPost:
		value, err := ctx.Request.Get("language").RequiredString("language")
		if err != nil {
			return nil, err
		}
		return s.languages.Set(value), nil
	}
	return nil, NotImplemented(ctx, r.Method+" "+r.URL.Path)
}

// randomHex is the salt/key source for auth helpers.
func randomHex(n int) (string, error) { return auth.RandomHex(n) }
