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

func TestConfigureClientsWithoutProject(t *testing.T) {
	for _, origin := range []string{"", "invalid until used"} {
		cfg := applicationSettings{InfraURL: origin}
		clients, directory, err := cfg.configureClients("")
		if err != nil || len(clients) != 1 || clients[0].Scope != "" {
			t.Fatalf("startup unexpectedly requires project configuration: %v", err)
		}
		if origin != "" {
			if _, err := directory.ProjectLookup(t.Context(), "mall"); err == nil {
				t.Fatal("invalid Infra URL accepted at lookup")
			}
		}
	}
}

func TestSplitSourceSettings(t *testing.T) {
	dir := t.TempDir()
	main := filepath.Join(dir, "application.local.yml")
	sourceFile := filepath.Join(dir, "sources.local.yml")
	t.Setenv("WATER_CONFIG", main)
	if err := os.WriteFile(main, []byte("sources_file: sources.local.yml\nhttp_sources: legacy\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := testSettings(t)
	if cfg.SourcesFile != sourceFile {
		t.Fatalf("source path resolved to %q", cfg.SourcesFile)
	}
	if _, err := cfg.readSourceSettings(); err == nil {
		t.Fatal("missing source file was not reported at use time")
	}
	if err := os.WriteFile(sourceFile, []byte("http_sources: source-file\nes_sources: source-es\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WATER_ES_SOURCES", "environment-es")
	effective, err := testSettings(t).readSourceSettings()
	if err != nil || effective.HTTPSources != "source-file" || effective.ESSources != "environment-es" {
		t.Fatalf("incorrect source precedence: %v", err)
	}
	if err := os.WriteFile(sourceFile, []byte("listen: invalid\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.readSourceSettings(); err == nil {
		t.Fatal("source file accepted service-only setting")
	}
}

func TestEmbeddedDeploymentSettings(t *testing.T) {
	for _, key := range []string{"WATER_CONFIG", "WATER_DSN", "WATER_SCOPE", "WATER_GATEWAY_SOCKET", "WATER_INFRA_URL", "WATER_LISTEN", "WATER_PERMISSIONS"} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(t.TempDir())
	cfg := testSettings(t)
	if cfg.Scope != "" || cfg.GatewaySocket != "" || cfg.InfraURL != "" || cfg.Listen != "127.0.0.1:8096" {
		t.Fatal("embedded deployment defaults require an unexpected project or listener")
	}
	clients, _, err := cfg.configureClients("")
	if err != nil || len(clients) != 1 {
		t.Fatalf("invalid embedded operation permissions: %v", err)
	}
	if c := clients[0]; !c.Queries || !c.Timeline || !c.Directory || !c.Evolution {
		t.Fatal("embedded permissions do not cover the Water workbench")
	}
	pg, err := databaseConfig(cfg.DSN)
	if err != nil || pg.Database != "water" || pg.User != "water_app" {
		t.Fatal("embedded metadata database configuration is invalid")
	}
	if _, err := cfg.readSourceSettings(); err != nil {
		t.Fatal(err)
	}
}
