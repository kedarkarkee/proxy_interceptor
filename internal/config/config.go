// Package config persists user preferences between runs.
package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/kedarkarkee/proxy_interceptor/internal/proxy"
)

// DefaultPort is the proxy port used on first run.
const DefaultPort = 8888

// Config is saved as JSON in the config directory.
type Config struct {
	Port  int            `json:"port"`
	Proxy proxy.Settings `json:"proxy"`
	// DeviceLabels maps a device ID (X-QA-Device value, or "ip:<addr>") to a
	// friendly name chosen by the QA.
	DeviceLabels map[string]string `json:"deviceLabels,omitempty"`
}

// Default returns the first-run configuration.
func Default() Config {
	return Config{Port: DefaultPort, Proxy: proxy.DefaultSettings()}
}

// Dir returns the directory holding the CA and config. PROXY_INTERCEPTOR_HOME
// overrides the platform default (~/Library/Application Support/ProxyInterceptor
// on macOS, %AppData%\ProxyInterceptor on Windows).
func Dir() (string, error) {
	if d := os.Getenv("PROXY_INTERCEPTOR_HOME"); d != "" {
		return d, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "ProxyInterceptor"), nil
}

// Load reads config.json from dir, returning defaults if it does not exist.
func Load(dir string) (Config, error) {
	cfg := Default()
	b, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		return Default(), err
	}
	if cfg.Port <= 0 || cfg.Port > 65535 {
		cfg.Port = DefaultPort
	}
	if err := cfg.Proxy.Validate(); err != nil {
		cfg.Proxy.AllowedClients = nil
	}
	return cfg, nil
}

// Save writes config.json atomically.
func Save(dir string, cfg Config) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, "config.json.tmp")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, "config.json"))
}
