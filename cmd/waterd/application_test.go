package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestApplicationSettings(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	path := filepath.Join(dir, "site.yml")
	t.Setenv("WATER_CONFIG", path)
	key := "WATER_LISTEN"
	t.Setenv(key, "")
	if err := os.Unsetenv(key); err != nil {
		t.Fatal(err)
	}
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("listen: site")
	cfg, err := loadApplication()
	if err != nil || cfg.Listen != "site" {
		t.Fatal("missing site setting", err)
	}
	t.Setenv(key, "override")
	cfg, err = loadApplication()
	if err != nil || cfg.Listen != "override" {
		t.Fatal("missing override", err)
	}
	for _, body := range []string{"unknown: sensitive", "{}\n---\n{}", strings.Repeat("x", 65537)} {
		write(body)
		if _, err = loadApplication(); err == nil || strings.Contains(err.Error(), "sensitive") {
			t.Fatal("unsafe settings")
		}
	}
	t.Setenv("WATER_CONFIG", "site.yml")
	write("listen: relative")
	if _, err = loadApplication(); err == nil {
		t.Fatal("relative path accepted")
	}
}

func testSettings(t *testing.T) applicationSettings {
	t.Helper()
	cfg, err := loadApplication()
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestGatewaySettings(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.yml")
	t.Setenv("WATER_CONFIG", path)
	t.Setenv("WATER_SCOPE", "")
	t.Setenv("WATER_GATEWAY_SOCKET", filepath.Join(dir, "gateway.sock"))
	t.Setenv("WATER_INFRA_URL", "")
	if err := os.WriteFile(path, []byte("infra_url: http://localhost:8080\npermissions: '{\"queries\":true}'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadApplication(); err == nil {
		t.Fatal("missing authority")
	}
	t.Setenv("WATER_INFRA_URL", "http://localhost:8081")
	cfg := testSettings(t)
	if cfg.InfraURL != "http://localhost:8081" || cfg.Scope != "" {
		t.Fatal("gateway override")
	}
	t.Setenv("WATER_SCOPE", "A")
	if _, err := loadApplication(); err == nil {
		t.Fatal("mixed access modes")
	}
}
