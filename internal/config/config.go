package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"gopkg.in/yaml.v3"
)

type Auth struct {
	Username     string `yaml:"username"`
	PasswordHash string `yaml:"password_hash"`
}

// Notify holds optional alerting configuration.
type Notify struct {
	WebhookURL string `yaml:"webhook_url,omitempty"`
}

// DiskEntry represents a monitored disk with its path and smartctl device type.
type DiskEntry struct {
	Path string `yaml:"path"`
	Type string `yaml:"type,omitempty"`
}

type Config struct {
	mu             sync.RWMutex `yaml:"-"`
	Port           int          `yaml:"port"`
	Interval       int          `yaml:"interval"`
	Disks          []DiskEntry  `yaml:"disks"`
	DBPath         string       `yaml:"db_path"`
	Auth           Auth         `yaml:"auth"`
	RetentionCount int          `yaml:"retention_count"`
	Notify         Notify       `yaml:"notify,omitempty"`
	filePath       string       `yaml:"-"`
}

func Load(path string) (*Config, error) {
	cfg := &Config{
		Port:           8080,
		Interval:       3600,
		DBPath:         "diskmon.db",
		RetentionCount: 500,
		filePath:       path,
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return nil, err
	}
	if err := yaml.Unmarshal(data, cfg); err != nil {
		return nil, err
	}
	cfg.filePath = path
	if err := cfg.validateAuth(); err != nil {
		return nil, fmt.Errorf("invalid auth config in %s: %w", path, err)
	}
	return cfg, nil
}

// ValidateAuth returns an error if the auth section is missing or unusable.
// It is called at load time (when a config file exists) and at startup so that
// a missing password_hash produces a clear error instead of a silent login
// failure.
func (c *Config) ValidateAuth() error {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.validateAuth()
}

func (c *Config) validateAuth() error {
	if c.Auth.Username == "" {
		return errors.New("auth.username is empty")
	}
	if c.Auth.PasswordHash == "" {
		return errors.New("auth.password_hash is empty; generate one with: htpasswd -bnBC 10 '' <password> | tr -d ':\\n'")
	}
	return nil
}

// Save atomically writes the current configuration to disk by writing to a
// temporary file in the same directory and then renaming it, so a crash
// mid-write cannot corrupt the existing file.
func (c *Config) Save() error {
	c.mu.RLock()
	defer c.mu.RUnlock()
	data, err := yaml.Marshal(c)
	if err != nil {
		return err
	}
	dir := filepath.Dir(c.filePath)
	tmp, err := os.CreateTemp(dir, ".diskmon-cfg-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp config file: %w", err)
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return fmt.Errorf("write temp config file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("close temp config file: %w", err)
	}
	if err := os.Chmod(tmpName, 0600); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("chmod temp config file: %w", err)
	}
	if err := os.Rename(tmpName, c.filePath); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("rename temp config file: %w", err)
	}
	return nil
}

func (c *Config) GetDiskEntries() []DiskEntry {
	c.mu.RLock()
	defer c.mu.RUnlock()
	result := make([]DiskEntry, len(c.Disks))
	copy(result, c.Disks)
	return result
}

func (c *Config) SetDiskEntries(disks []DiskEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Disks = make([]DiskEntry, len(disks))
	copy(c.Disks, disks)
}

func (c *Config) GetInterval() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.Interval
}

func (c *Config) SetInterval(interval int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Interval = interval
}

func (c *Config) GetAuth() Auth {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.Auth
}

func (c *Config) SetAuth(auth Auth) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Auth = auth
}

func (c *Config) GetPort() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.Port
}

func (c *Config) SetPort(port int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Port = port
}

func (c *Config) GetRetentionCount() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.RetentionCount <= 0 {
		return 500
	}
	return c.RetentionCount
}

func (c *Config) SetRetentionCount(n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.RetentionCount = n
}

func (c *Config) GetNotify() Notify {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.Notify
}

func (c *Config) SetNotify(n Notify) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Notify = n
}

