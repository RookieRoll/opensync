package engines

import (
	"strings"

	"opensync/internal/storage"
)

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
