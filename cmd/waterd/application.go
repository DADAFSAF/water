package main

import (
	"bytes"
	_ "embed"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

//go:embed application.yml
var applicationDefaults []byte

//go:embed sources.yml
var sourceDefaults []byte

type applicationSettings struct {
	DSN             string `yaml:"dsn"`
	SourcesFile     string `yaml:"sources_file"`
	Permissions     string `yaml:"permissions"`
	InfraURL        string `yaml:"infra_url"`
	HTTPSources     string `yaml:"http_sources"`
	ESSources       string `yaml:"es_sources"`
	AnalyticsDSN    string `yaml:"analytics_dsn"`
	PGSources       string `yaml:"pg_sources"`
	EvolutionSource string `yaml:"evolution_source"`
	EvolutionDSN    string `yaml:"evolution_dsn"`
	MCPSources      string `yaml:"mcp_sources"`
	MCPGateway      string `yaml:"mcp_gateway"`
	MCPReadToken    string `yaml:"mcp_read_token"`
	MCPSelfCodes    string `yaml:"mcp_self_codes"`
	GatewaySocket   string `yaml:"gateway_socket"`

	Listen string `yaml:"listen"`
	Scope  string `yaml:"scope"`
}

// loadApplication 只读取内置配置和显式指定的站点文件，不依赖启动目录。
func loadApplication() (applicationSettings, error) {
	var cfg applicationSettings
	if err := cfg.decode(applicationDefaults); err != nil {
		return applicationSettings{}, err
	}
	if path := os.Getenv("WATER_CONFIG"); path != "" {
		info, err := os.Lstat(path)
		if !filepath.IsAbs(path) || err != nil || !info.Mode().IsRegular() || info.Size() > 65536 {
			return applicationSettings{}, errors.New("invalid WATER_CONFIG file")
		}
		f, err := os.Open(path)
		if err != nil {
			return applicationSettings{}, errors.New("cannot open WATER_CONFIG")
		}

		data, err := io.ReadAll(io.LimitReader(f, 65537))
		if closeErr := f.Close(); err != nil || closeErr != nil || len(data) > 65536 || cfg.decode(data) != nil {
			return applicationSettings{}, errors.New("invalid WATER_CONFIG content")
		}
	}
	if cfg.SourcesFile != "" && !filepath.IsAbs(cfg.SourcesFile) {
		cfg.SourcesFile = filepath.Join(filepath.Dir(os.Getenv("WATER_CONFIG")), cfg.SourcesFile)
	}
	if value := os.Getenv("WATER_LISTEN"); value != "" {
		cfg.Listen = value
	}
	if value, ok := os.LookupEnv("WATER_SCOPE"); ok {
		cfg.Scope = value
	}
	for key, field := range map[string]*string{
		"WATER_DSN":              &cfg.DSN,
		"WATER_PERMISSIONS":      &cfg.Permissions,
		"WATER_INFRA_URL":        &cfg.InfraURL,
		"WATER_HTTP_SOURCES":     &cfg.HTTPSources,
		"WATER_ES_SOURCES":       &cfg.ESSources,
		"WATER_ANALYTICS_DSN":    &cfg.AnalyticsDSN,
		"WATER_PG_SOURCES":       &cfg.PGSources,
		"WATER_EVOLUTION_SOURCE": &cfg.EvolutionSource,
		"WATER_EVOLUTION_DSN":    &cfg.EvolutionDSN,
		"WATER_MCP_SOURCES":      &cfg.MCPSources,
		"WATER_MCP_GATEWAY":      &cfg.MCPGateway,
		"WATER_MCP_READ_TOKEN":   &cfg.MCPReadToken,
		"WATER_MCP_SELF_CODES":   &cfg.MCPSelfCodes,
		"WATER_GATEWAY_SOCKET":   &cfg.GatewaySocket,
	} {
		if v, ok := os.LookupEnv(key); ok {
			*field = v
		}
	}
	if cfg.GatewaySocket != "" && (!filepath.IsAbs(cfg.GatewaySocket) || cfg.Scope != "" || cfg.InfraURL == "") {
		return applicationSettings{}, errors.New("WATER_GATEWAY_SOCKET requires an absolute path, WATER_INFRA_URL and no fixed scope")
	}
	return cfg, nil
}

// decode 拒绝拼错的字段及多文档输入，错误中不包含配置值。
func (cfg *applicationSettings) decode(data []byte) error {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if dec.Decode(cfg) != nil || !errors.Is(dec.Decode(new(any)), io.EOF) {
		return errors.New("invalid application.yml")
	}
	return nil
}

// readSourceSettings loads only external-source keys. Service settings remain in application.yml.
func (cfg applicationSettings) readSourceSettings() (applicationSettings, error) {
	fields := map[string]*string{
		"http_sources": &cfg.HTTPSources, "es_sources": &cfg.ESSources,
		"analytics_dsn": &cfg.AnalyticsDSN, "pg_sources": &cfg.PGSources,
		"evolution_source": &cfg.EvolutionSource, "evolution_dsn": &cfg.EvolutionDSN,
		"mcp_sources": &cfg.MCPSources, "mcp_gateway": &cfg.MCPGateway,
		"mcp_read_token": &cfg.MCPReadToken, "mcp_self_codes": &cfg.MCPSelfCodes,
	}
	data := sourceDefaults
	if cfg.SourcesFile != "" {
		var err error
		data, err = readSiteSourceFile(cfg.SourcesFile)
		if err != nil {
			return applicationSettings{}, err
		}
	}
	values := map[string]string{}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	if dec.Decode(&values) != nil || !errors.Is(dec.Decode(new(any)), io.EOF) {
		return applicationSettings{}, errors.New("invalid Water sources YAML")
	}
	for key, value := range values {
		slot := fields[key]
		if slot == nil {
			return applicationSettings{}, errors.New("unknown key in Water sources YAML")
		}
		if _, overridden := os.LookupEnv("WATER_" + strings.ToUpper(key)); !overridden {
			*slot = value
		}
	}
	return cfg, nil
}

func readSiteSourceFile(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 65536 {
		return nil, errors.New("invalid Water sources file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errors.New("cannot open Water sources file")
	}
	data, err := io.ReadAll(io.LimitReader(f, 65537))
	if closeErr := f.Close(); err != nil || closeErr != nil || len(data) > 65536 {
		return nil, errors.New("cannot read Water sources file")
	}
	return data, nil
}
