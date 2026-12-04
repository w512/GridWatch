package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadAndKey(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, ".env"), []byte("# c\nexport OTHER=1\nMY_KEY=\"from-file\"\n"), 0o600)
	path := filepath.Join(dir, "gridwatch.yaml")
	os.WriteFile(path, []byte("env_file: .env\ntargets:\n  a:\n    url: http://x/v1\n    api_key_env: MY_KEY\n"), 0o600)
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("MY_KEY", "")
	if k, err := c.Key(c.Targets["a"].APIKeyEnv); k != "from-file" || err != nil {
		t.Errorf("%q %v", k, err)
	}
	t.Setenv("MY_KEY", "from-env")
	if k, _ := c.Key("MY_KEY"); k != "from-env" {
		t.Errorf("environment must win, got %q", k)
	}
	if _, err := c.Key("MISSING_KEY_VAR"); err == nil {
		t.Error("missing key must fail")
	}
	os.WriteFile(path, []byte("targets:\n  a:\n    api_key: oops\n"), 0o600)
	if _, err := Load(path); err == nil {
		t.Error("unknown field must fail")
	}
}

func TestExampleConfigParses(t *testing.T) {
	c, err := Load("../../gridwatch.example.yaml")
	if err != nil || len(c.Targets) != 2 {
		t.Fatalf("%v", err)
	}
}
