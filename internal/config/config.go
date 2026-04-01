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

type Config struct {
	mu       sync.RWMutex `yaml:"-"`
	Port     int          `yaml:"port"`
	Interval int          `yaml:"interval"`
	Mode     string       `yaml:"mode"`
	Disks    []string     `yaml:"disks"`
	Exclude  []string     `yaml:"exclude"`
	DBPath   string       `yaml:"db_path"`
	Auth     Auth         `yaml:"auth"`
	filePath string       `yaml:"-"`
}

func Load(path string) (*Config, error) {
	cfg := &Config{
		Port:     8080,
		Interval: 3600,
		Mode:     "auto",
		DBPath:   "diskmon.db",
		filePath: path,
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

func (c *Config) GetDisks() []string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	result := make([]string, len(c.Disks))
	copy(result, c.Disks)
	return result
}

func (c *Config) SetDisks(disks []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Disks = make([]string, len(disks))
	copy(c.Disks, disks)
}

func (c *Config) GetMode() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.Mode
}

func (c *Config) SetMode(mode string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Mode = mode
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

func (c *Config) GetExclude() []string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	result := make([]string, len(c.Exclude))
	copy(result, c.Exclude)
	return result
}

func (c *Config) SetExclude(exclude []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Exclude = make([]string, len(exclude))
	copy(c.Exclude, exclude)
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
