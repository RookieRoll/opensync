package engines

import (
	"net/url"
	"strings"

	"taosync/internal/storage"
)

// aliyunDefaultAPI is AliyunDriveDriver.API_URL.
const aliyunDefaultAPI = "https://openapi.alipan.com"

// sftpAuthType is storageService._sftpAuthType.
func sftpAuthType(config storage.Config) string {
	if explicit := strings.ToLower(strings.TrimSpace(config.String("auth_type"))); explicit != "" {
		return explicit
	}
	if strings.TrimSpace(config.String("private_key")) != "" {
		return "private_key"
	}
	return "password"
}

// sftpIdentity is storageService._sftpConnectionIdentity.
func sftpIdentity(config storage.Config) string {
	port := firstNonEmpty(config.String("port"), "22")
	return strings.Join([]string{
		strings.TrimSpace(config.String("host")),
		port,
		strings.TrimSpace(config.String("username")),
		sftpAuthType(config),
	}, "|")
}

// prepareSftpConfig is storageService._prepareSftpConfig: a masked password may
// only be reused for the same host, port, user and auth type.
func prepareSftpConfig(rawConfig map[string]any, old *MountRow) (storage.Config, error) {
	config := storage.Config{}
	if old != nil {
		for key, value := range old.Config {
			config[key] = value
		}
	}
	for key, value := range rawConfig {
		config[key] = value
	}
	sameIdentity := old != nil && sftpIdentity(config) == sftpIdentity(old.Config)
	authType := sftpAuthType(config)
	config["auth_type"] = authType
	switch authType {
	case "password":
		password := textOf(rawConfig["password"])
		if password == "" && sameIdentity {
			password = textOf(old.Config["password"])
		}
		config["password"] = password
		config["private_key"] = ""
		config["private_key_passphrase"] = ""
		if password == "" {
			return nil, fail("SFTP password is required for password authentication")
		}
	case "private_key":
		privateKey := textOf(rawConfig["private_key"])
		passphrase := ""
		if privateKey != "" {
			// A passphrase belongs to one key; never pair a new key with the
			// passphrase stored for the old one.
			passphrase = textOf(rawConfig["private_key_passphrase"])
		} else if sameIdentity {
			privateKey = textOf(old.Config["private_key"])
			passphrase = firstNonEmpty(textOf(rawConfig["private_key_passphrase"]),
				textOf(old.Config["private_key_passphrase"]))
		}
		config["private_key"] = privateKey
		config["private_key_passphrase"] = passphrase
		config["password"] = ""
		if strings.TrimSpace(privateKey) == "" {
			return nil, fail("SFTP private_key is required for private key authentication")
		}
	default:
		config["password"] = ""
		config["private_key"] = ""
		config["private_key_passphrase"] = ""
	}
	return config, nil
}

// aliyunAuthMode is storageService._aliyunAuthMode.
func aliyunAuthMode(config storage.Config) string {
	if explicit := strings.ToLower(strings.TrimSpace(config.String("auth_mode"))); explicit != "" {
		return explicit
	}
	if config.String("auth_service_url") != "" && config.String("client_secret") == "" {
		return "service"
	}
	return "direct"
}

// aliyunEndpointIdentity reports where stored credentials would be sent.
func aliyunEndpointIdentity(config storage.Config, mode string) string {
	apiURL := strings.TrimSuffix(firstNonEmpty(strings.TrimSpace(config.String("api_url")),
		aliyunDefaultAPI), "/")
	if mode == "service" {
		return apiURL
	}
	oauthURL := firstNonEmpty(strings.TrimSpace(config.String("oauth_url")), apiURL+"/oauth/access_token")
	return strings.Join([]string{strings.TrimSpace(config.String("client_id")), apiURL, oauthURL}, "|")
}

// prepareAliyunConfig is storageService._prepareAliyunConfig.
func (s *Service) prepareAliyunConfig(rawConfig map[string]any, old *MountRow) (storage.Config, error) {
	oldConfig := storage.Config{}
	oldMode := ""
	if old != nil {
		for key, value := range old.Config {
			oldConfig[key] = value
		}
		oldMode = aliyunAuthMode(oldConfig)
	}
	inferred := "direct"
	if textOf(rawConfig["auth_service_url"]) != "" && textOf(rawConfig["client_secret"]) == "" {
		inferred = "service"
	}
	requested := strings.ToLower(strings.TrimSpace(firstNonEmpty(
		textOf(rawConfig["auth_mode"]), oldMode, inferred)))
	if requested != "service" && requested != "direct" {
		return nil, fail("invalid Aliyun auth_mode")
	}
	sameMode := old != nil && requested == oldMode
	config := storage.Config{}
	if sameMode {
		for key, value := range oldConfig {
			config[key] = value
		}
	}
	for key, value := range rawConfig {
		config[key] = value
	}
	// An explicit threshold replaces the stored spelling, including on legacy edits.
	if _, present := rawConfig["rapid_upload_threshold"]; present {
		delete(config, "rapid_upload_min_mb")
	} else if _, present := rawConfig["rapid_upload_min_mb"]; present {
		delete(config, "rapid_upload_threshold")
	}
	config["auth_mode"] = requested
	endpointChanged := false
	if sameMode {
		endpointChanged = aliyunEndpointIdentity(config, requested) != aliyunEndpointIdentity(oldConfig, requested)
		for _, field := range []string{"client_secret", "refresh_token", "refresh_proof", "access_token", "expires_at"} {
			if textOf(rawConfig[field]) != "" {
				continue
			}
			if endpointChanged {
				delete(config, field)
			} else if oldConfig.Has(field) {
				config[field] = oldConfig[field]
			}
		}
	}
	if requested == "service" {
		configured := s.authServerURL()
		submitted := strings.TrimSuffix(strings.TrimSpace(config.String("auth_service_url")), "/")
		if submitted != "" && submitted != configured {
			return nil, fail("Aliyun authorization must use the configured public service")
		}
		config["auth_service_url"] = configured
		config["client_secret"] = ""
		if !config.Has("refresh_token") || !config.Has("refresh_proof") {
			if endpointChanged {
				return nil, fail("Aliyun api_url changed; scan authorization is required again")
			}
			return nil, fail("Aliyun scan authorization is required")
		}
	} else {
		config["auth_service_url"] = ""
		config["refresh_proof"] = ""
		if config.String("client_id") == "" || config.String("client_secret") == "" ||
			config.String("refresh_token") == "" {
			if endpointChanged {
				return nil, fail("Aliyun client_id, api_url or oauth_url changed; " +
					"client_secret and refresh_token must be entered again")
			}
			return nil, fail("Aliyun client_id, client_secret and refresh_token are required")
		}
	}
	return config, nil
}

// SetAuthServer records the configured Aliyun authorization service.
func (s *Service) SetAuthServer(value string) { s.authServer = strings.TrimSuffix(strings.TrimSpace(value), "/") }

// authServerURL is aliyunAuth._auth_server_url, including its HTTPS rule.
func (s *Service) authServerURL() string { return s.authServer }

// networkIdentity is storageService._networkIdentity: the host/port/user that a
// stored password authenticates against.
func networkIdentity(driverType string, config storage.Config) string {
	defaultPort := map[string]string{"smb": "445", "ftp": "21"}[driverType]
	host := strings.ToLower(strings.TrimSpace(firstNonEmpty(config.String("host"), config.String("server"))))
	username := strings.TrimSpace(config.String("username"))
	if username == "" && driverType == "ftp" {
		username = "anonymous"
	}
	domain := ""
	if driverType == "smb" {
		domain = strings.ToLower(strings.TrimSpace(config.String("domain")))
	}
	return strings.Join([]string{host, firstNonEmpty(config.String("port"), defaultPort), username, domain}, "|")
}

// reuseStoredSecrets is the frozen masked-password rule for the plain drivers: a
// saved password survives an edit only while the target it authenticates against
// is unchanged.
func reuseStoredSecrets(driverType string, config, oldConfig storage.Config) (storage.Config, error) {
	fields := storage.SecretFields()[driverType]
	if len(fields) == 0 {
		return config, nil
	}
	identityChanged := networkIdentity(driverType, config) != networkIdentity(driverType, oldConfig)
	for _, secret := range fields {
		if textOf(config[secret]) != "" {
			continue
		}
		if identityChanged && oldConfig.Has(secret) {
			return nil, fail(strings.ToUpper(driverType) + " " + secret +
				" must be entered again when host, port or username changes")
		}
		config[secret] = oldConfig[secret]
	}
	return config, nil
}

// secureAuthServer validates an Aliyun authorization service URL: HTTPS, or
// plain HTTP against a loopback address.
func secureAuthServer(value string) error {
	parsed, err := url.Parse(value)
	if err != nil || parsed.Hostname() == "" || parsed.User != nil ||
		parsed.RawQuery != "" || parsed.Fragment != "" {
		return fail("invalid Aliyun authorization service URL")
	}
	loopback := parsed.Scheme == "http" &&
		(parsed.Hostname() == "127.0.0.1" || parsed.Hostname() == "localhost" || parsed.Hostname() == "::1")
	if parsed.Scheme != "https" && !loopback {
		return fail("Aliyun authorization service must use HTTPS")
	}
	return nil
}
