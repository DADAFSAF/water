package main

import (
	"errors"
	"net/url"
	"os"
	"strings"

	"github.com/DADAFSAF/water/internal/transport"
)

func configureGateway(d *transport.Directory) error {
	raw := os.Getenv("WATER_MCP_SOURCES")
	if raw == "" {
		return nil
	}
	base := os.Getenv("WATER_MCP_GATEWAY")
	u, err := url.Parse(base)
	if err != nil || !gatewayOrigin(u) || strings.ContainsAny(base, "?#") || d.ProjectLookup == nil {
		return errors.New("MCP sources require Infra and a trusted gateway origin")
	}
	token := os.Getenv("WATER_MCP_READ_TOKEN")
	if strings.ContainsAny(token, " \r\n\t") {
		return errors.New("invalid gateway read credential")
	}
	self := strings.Split(os.Getenv("WATER_MCP_SELF_CODES"), ",")
	call := newGateway(strings.TrimSuffix(base, "/"), token, self)
	sources, err := d.ObservationSources.WithTools(raw, call, self...)
	if err != nil {
		return err
	}
	d.ObservationSources = sources
	return nil
}

func gatewayOrigin(u *url.URL) bool {
	if u.Hostname() == "" || u.User != nil || u.RawPath != "" || u.Path != "" && u.Path != "/" {
		return false
	}
	return u.Scheme == "https" || u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1")
}
