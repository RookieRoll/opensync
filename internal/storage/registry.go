package storage

import (
	"errors"
)

// DriverTypes lists the mount types a user can create. A crypt view needs an
// existing driver instance and is built by the engine, so it is listed but not
// constructible here.
func DriverTypes() []string {
	return []string{"local", "smb", "ftp", "sftp", "aliyun", "crypt"}
}

// SecretFields lists the settings that must never be returned to a browser.
func SecretFields() map[string][]string {
	return map[string][]string{
		"local":  {},
		"smb":    {"password"},
		"ftp":    {"password"},
		"sftp":   {"password", "private_key", "private_key_passphrase"},
		"aliyun": {"client_secret", "refresh_token", "refresh_proof", "access_token"},
		"crypt":  {"encryption_key"},
	}
}

// CreateDriver builds a physical driver from a saved mount.
func CreateDriver(driverType string, config Config) (Driver, error) {
	switch driverType {
	case "local":
		return NewLocalDriver(config)
	case "ftp":
		return NewFTPDriver(config)
	case "sftp":
		return NewSFTPDriver(config)
	case "smb":
		return NewSMBDriver(config)
	case "aliyun":
		return NewAliyunDriver(config, nil)
	case "crypt":
		return nil, errors.New("a crypt mount needs its backing driver; use NewCryptDriver")
	}
	return nil, errors.New("unsupported storage driver: " + driverType)
}
