// Package config reads the list of targets. API keys are never stored here:
// a target names the environment variable that holds its key.
package config

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// Target is one server.
type Target struct {
	URL       string `yaml:"url"`
	APIKeyEnv string `yaml:"api_key_env"`
	TLSPin    string `yaml:"tls_pin"`
	Insecure  bool   `yaml:"insecure"`
	Model     string `yaml:"model"`
	Context   int    `yaml:"context"` // tokens per request, if the server does not tell
	Notes     string `yaml:"notes"`
	GPU       string `yaml:"gpu"` // local, ssh://user@host or none
}

// Config is a gridwatch.yaml file.
type Config struct {
	// EnvFile is an optional KEY=value file, relative to the config, where
	// keys are looked up when the environment does not have them.
	EnvFile string            `yaml:"env_file"`
	Targets map[string]Target `yaml:"targets"`

	Path string `yaml:"-"`
}

// Find returns the config path to use: explicit, ./gridwatch.yaml or the user
// config directory. Empty means there is none.
func Find(explicit string) string {
	if explicit != "" {
		return explicit
	}
	candidates := []string{"gridwatch.yaml"}
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates, filepath.Join(home, ".config", "gridwatch", "config.yaml"))
	}
	for _, c := range candidates {
		if _, err := os.Stat(c); !errors.Is(err, fs.ErrNotExist) {
			return c
		}
	}
	return ""
}

// Load reads a config; an empty path gives an empty config.
func Load(path string) (*Config, error) {
	c := &Config{Path: path}
	if path == "" {
		return c, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(c); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// Names lists the targets in order.
func (c *Config) Names() []string { return slices.Sorted(maps.Keys(c.Targets)) }

// Key returns the value of the named variable from the environment, falling
// back to the env file. An empty name means no key.
func (c *Config) Key(name string) (string, error) {
	if name == "" {
		return "", nil
	}
	if v := os.Getenv(name); v != "" {
		return v, nil
	}
	if c.EnvFile != "" {
		path := c.EnvFile
		if !filepath.IsAbs(path) {
			path = filepath.Join(filepath.Dir(c.Path), path)
		}
		f, err := os.Open(path)
		if err != nil {
			return "", fmt.Errorf("env_file: %w", err)
		}
		defer f.Close()
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			k, v, ok := strings.Cut(strings.TrimPrefix(strings.TrimSpace(sc.Text()), "export "), "=")
			if ok && strings.TrimSpace(k) == name {
				return strings.Trim(strings.TrimSpace(v), `"'`), nil
			}
		}
		if err := sc.Err(); err != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("API key variable %s is not set", name)
}
