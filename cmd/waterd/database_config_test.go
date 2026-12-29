package main

import "testing"

func TestDatabaseConfigLegacyGSS(t *testing.T) {
	for _, dsn := range []string{
		"host=localhost dbname=water application_name=probe sslmode=disable gssencmode=disable",
		"postgres://localhost/water?gssencmode=disable&application_name=probe&sslmode=disable",
		"postgres://localhost/water?application_name=probe&sslmode=disable",
	} {
		cfg, err := databaseConfig(dsn)
		if err != nil {
			t.Fatal(err)
		}
		if _, found := cfg.RuntimeParams["gssencmode"]; found || cfg.RuntimeParams["application_name"] != "probe" || cfg.Database != "water" || cfg.TLSConfig != nil {
			t.Fatal("unexpected startup settings")
		}
	}
	for _, mode := range []string{"require", "prefer", "invalid"} {
		if cfg, err := databaseConfig("postgres://localhost/water?gssencmode=" + mode); err == nil || cfg != nil {
			t.Fatalf("silently discarded gssencmode=%s", mode)
		}
	}
}
