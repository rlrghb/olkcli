package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
)

// Config represents the olk configuration
type Config struct {
	DefaultAccount string            `json:"default_account,omitempty"`
	Clients        map[string]Client `json:"clients,omitempty"`
	Timezone       string            `json:"timezone,omitempty"`
	mu             sync.RWMutex

	dirtyDefault   bool
	dirtyTimezone  bool
	dirtyClients   map[string]Client
	removedClients map[string]struct{}
}

// Client represents an OAuth2 client configuration
type Client struct {
	ClientID string `json:"client_id"`
	TenantID string `json:"tenant_id,omitempty"`
}

const (
	DefaultClientID = "51e726d0-22a4-45f7-a71c-b472ff84c027"
	DefaultTenantID = "common"
)

// Load reads config from disk
func Load() (*Config, error) {
	return loadFromDisk()
}

func loadFromDisk() (*Config, error) {
	cfg := &Config{
		Clients: make(map[string]Client),
	}

	path := ConfigFilePath()
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return nil, err
	}

	// Warn if config file is readable by others (Unix only).
	if runtime.GOOS != "windows" {
		if perm := info.Mode().Perm(); perm&0o077 != 0 {
			fmt.Fprintf(os.Stderr, "warning: config file %s has permissions %o, expected 0600; fixing\n", path, perm)
			if chmodErr := os.Chmod(path, 0o600); chmodErr != nil {
				fmt.Fprintf(os.Stderr, "warning: could not fix permissions: %v\n", chmodErr)
			}
		}
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	if err := json.Unmarshal(data, cfg); err != nil {
		return nil, err
	}
	if cfg.Clients == nil {
		cfg.Clients = make(map[string]Client)
	}
	return cfg, nil
}

// Update performs an atomic read-modify-write of the config under the
// cross-process config lock so concurrent processes do not lose each other's
// changes.
func Update(fn func(*Config) error) error {
	unlock, err := lockConfig()
	if err != nil {
		return err
	}
	defer unlock()

	cfg, err := loadFromDisk()
	if err != nil {
		return err
	}
	if err := fn(cfg); err != nil {
		return err
	}
	return writeConfigLocked(cfg)
}

// Save writes config to disk
func (c *Config) Save() error {
	unlock, err := lockConfig()
	if err != nil {
		return err
	}
	defer unlock()

	c.mu.Lock()
	defer c.mu.Unlock()

	diskCfg, err := loadFromDisk()
	if err != nil {
		return err
	}

	hasTrackedChanges := c.dirtyDefault || c.dirtyTimezone || len(c.dirtyClients) > 0 || len(c.removedClients) > 0
	if !hasTrackedChanges {
		c.DefaultAccount = diskCfg.DefaultAccount
		c.Timezone = diskCfg.Timezone
		c.Clients = diskCfg.Clients
		return nil
	}

	for email := range c.removedClients {
		delete(diskCfg.Clients, email)
		if diskCfg.DefaultAccount == email {
			diskCfg.DefaultAccount = ""
		}
	}
	for email, client := range c.dirtyClients {
		diskCfg.Clients[email] = client
	}
	if c.dirtyDefault {
		diskCfg.DefaultAccount = c.DefaultAccount
	}
	if c.dirtyTimezone {
		diskCfg.Timezone = c.Timezone
	}

	if err := writeConfigLocked(diskCfg); err != nil {
		return err
	}

	c.DefaultAccount = diskCfg.DefaultAccount
	c.Timezone = diskCfg.Timezone
	c.Clients = diskCfg.Clients
	c.dirtyDefault = false
	c.dirtyTimezone = false
	c.dirtyClients = nil
	c.removedClients = nil
	return nil
}

func writeConfigLocked(cfg *Config) error {
	targetPath, err := resolveConfigPath(ConfigFilePath())
	if err != nil {
		return err
	}
	if dir := filepath.Dir(targetPath); dir != ConfigDir() {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}

	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(targetPath, data, 0o600)
}

// resolveConfigPath resolves symlinks (including dangling symlinks) so atomic
// writes update the target file rather than replacing a dotfile symlink.
func resolveConfigPath(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err == nil {
		return resolved, nil
	}
	if !os.IsNotExist(err) {
		return "", err
	}

	const maxSymlinkHops = 255
	cur := filepath.Clean(path)
	for hops := 0; hops < maxSymlinkHops; hops++ {
		info, lstatErr := os.Lstat(cur)
		if lstatErr != nil {
			if os.IsNotExist(lstatErr) {
				return cur, nil
			}
			return "", lstatErr
		}
		if info.Mode()&os.ModeSymlink == 0 {
			return cur, nil
		}

		target, readErr := os.Readlink(cur)
		if readErr != nil {
			return "", readErr
		}
		if !filepath.IsAbs(target) {
			dir := filepath.Dir(cur)
			if evalDir, dirErr := filepath.EvalSymlinks(dir); dirErr == nil {
				dir = evalDir
			}
			target = filepath.Join(dir, target)
		}
		cur = filepath.Clean(target)
	}
	return "", fmt.Errorf("too many levels of symbolic links resolving %s", path)
}

// atomicWriteFile writes data to a temp file then renames it to the target path,
// preventing corruption from crashes or interrupts during write.
func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()

	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, path)
}

// SetDefaultAccount sets the default account
func (c *Config) SetDefaultAccount(email string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.DefaultAccount = email
	c.dirtyDefault = true
}

// GetDefaultAccount returns the default account
func (c *Config) GetDefaultAccount() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.DefaultAccount
}

// SetClient stores a client configuration for an account
func (c *Config) SetClient(email string, client Client) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.Clients == nil {
		c.Clients = make(map[string]Client)
	}
	c.Clients[email] = client
	if c.dirtyClients == nil {
		c.dirtyClients = make(map[string]Client)
	}
	c.dirtyClients[email] = client
	delete(c.removedClients, email)
}

// GetClient returns the client config for an account, or defaults
func (c *Config) GetClient(email string) Client {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if cl, ok := c.Clients[email]; ok {
		return cl
	}
	return Client{
		ClientID: DefaultClientID,
		TenantID: DefaultTenantID,
	}
}

// SetTimezone sets the display timezone
func (c *Config) SetTimezone(tz string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Timezone = tz
	c.dirtyTimezone = true
}

// GetTimezone returns the configured display timezone
func (c *Config) GetTimezone() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.Timezone
}

// RemoveAccount removes an account from config
func (c *Config) RemoveAccount(email string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.Clients, email)
	delete(c.dirtyClients, email)
	if c.removedClients == nil {
		c.removedClients = make(map[string]struct{})
	}
	c.removedClients[email] = struct{}{}
	if c.DefaultAccount == email {
		c.DefaultAccount = ""
		c.dirtyDefault = false
	}
}
