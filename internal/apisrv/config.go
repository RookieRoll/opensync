package apisrv

import (
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

type ServerConfig struct {
	Host string
	Port int
}
type Config struct {
	Server              ServerConfig
	StatsDatabase       string
	ReleaseMetadataPath string
}

func LoadConfig(path string) (Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	config := Config{Server: ServerConfig{Host: "0.0.0.0", Port: 8030}}
	document := struct{ Server ServerConfig }{Server: config.Server}
	if err := yaml.Unmarshal(raw, &document); err != nil {
		return Config{}, err
	}
	config.Server = document.Server
	directory := filepath.Dir(path)
	config.StatsDatabase = filepath.Join(directory, "sync-stats.db")
	config.ReleaseMetadataPath = filepath.Join(directory, "release-metadata")
	return config, nil
}
