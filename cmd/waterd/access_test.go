package main

import (
	"strings"
	"testing"
)

func TestWaterLocalAccess(t *testing.T) {
	t.Setenv("WATER_DSN", "")
	for _, addr := range []string{"0.0.0.0:8096", ":8096", "[::]:8096", "192.168.1.10:8096", "example.com:8096", "127.0.0.1:0", "127.0.0.1:invalid"} {
		t.Setenv("WATER_LISTEN", addr)
		if err := serve(); err == nil || !strings.Contains(err.Error(), "WATER_LISTEN") {
			t.Fatalf("%s: %v", addr, err)
		}
	}
	for _, addr := range []string{"", "127.0.0.1:8096", "[::1]:8096"} {
		t.Setenv("WATER_LISTEN", addr)
		if err := serve(); err == nil || !strings.Contains(err.Error(), "WATER_DSN") {
			t.Fatalf("%s: %v", addr, err)
		}
	}
}

func TestWaterRejectsBlankCredential(t *testing.T) {
	t.Setenv("WATER_CONFIG", "")
	t.Setenv("WATER_LISTEN", "")
	t.Setenv("WATER_DSN", "   ")
	if err := serve(); err == nil || !strings.Contains(err.Error(), "WATER_DSN") {
		t.Fatal(err)
	}
}
