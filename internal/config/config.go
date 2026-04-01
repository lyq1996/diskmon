package config

import (
	"os"
	"sync"

	"gopkg.in/yaml.v3"
)

type Auth struct {
	Username     string `yaml:"username"`
	PasswordHash string `yaml:"password_hash"`
}

// DiskEntry represents a monitored disk with its path and smartctl device type.
type DiskEntry struct {
	Path string `yaml:"path"`
	Type string `yaml:"type"`
}

type Config struct {
	mu             sync.RWMutex `yaml:"-"`
	Port           int          `yaml:"port"`
	Interval       int          `yaml:"interval"`
	Disks          []DiskEntry  `yaml:"disks"`
	DBPath         string       `yaml:"db_path"`
	Auth           Auth         `yaml:"auth"`
	RetentionCount int          `yaml:"retention_count"`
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
	return cfg, nil
}

func (c *Config) Save() error {
	c.mu.RLock()
	defer c.mu.RUnlock()
	data, err := yaml.Marshal(c)
	if err != nil {
		return err
	}
	return os.WriteFile(c.filePath, data, 0600)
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
