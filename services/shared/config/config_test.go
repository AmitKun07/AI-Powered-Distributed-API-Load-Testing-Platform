package config

import "testing"

func TestLoadFromLookup_DefaultsAndValidation(t *testing.T) {
	env := map[string]string{
		"DATABASE_URL": "postgres://admin:secret@localhost:5432/loadtest?sslmode=disable",
	}
	cfg, err := LoadFromLookup("api-gateway", func(k string) (string, bool) {
		v, ok := env[k]
		return v, ok
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.ServerPort != "8080" {
		t.Errorf("expected ServerPort 8080, got %s", cfg.ServerPort)
	}
	if cfg.AllowPrivateTargets {
		t.Errorf("expected AllowPrivateTargets false by default")
	}
	if cfg.MaxRequests != 100000 {
		t.Errorf("expected MaxRequests 100000, got %d", cfg.MaxRequests)
	}
	redacted := cfg.RedactedDatabaseURL()
	if redacted == cfg.DatabaseURL {
		t.Errorf("expected RedactedDatabaseURL to mask password")
	}
}

func TestLoadFromLookup_DockerHostNormalization(t *testing.T) {
	// Localhost should normalize inside Docker
	envLocal := map[string]string{
		"DATABASE_URL":      "postgres://admin:secret@localhost:5432/loadtest?sslmode=disable",
		"RUNNING_IN_DOCKER": "true",
		"DOCKER_DB_HOST":    "postgres",
	}
	cfgLocal, err := LoadFromLookup("api-gateway", func(k string) (string, bool) {
		v, ok := envLocal[k]
		return v, ok
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfgLocal.DatabaseURL != "postgres://admin:secret@postgres:5432/loadtest?sslmode=disable" {
		t.Fatalf("expected localhost to normalize to postgres, got %s", cfgLocal.DatabaseURL)
	}

	// External database URL must be preserved untouched even inside Docker
	envExt := map[string]string{
		"DATABASE_URL":      "postgres://user:pass@db.example.com:5432/prod?sslmode=require",
		"RUNNING_IN_DOCKER": "true",
		"DOCKER_DB_HOST":    "postgres",
	}
	cfgExt, err := LoadFromLookup("api-gateway", func(k string) (string, bool) {
		v, ok := envExt[k]
		return v, ok
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfgExt.DatabaseURL != envExt["DATABASE_URL"] {
		t.Fatalf("expected external DATABASE_URL preserved, got %s", cfgExt.DatabaseURL)
	}
}

func TestLoadFromLookup_MissingDatabaseConfig(t *testing.T) {
	_, err := LoadFromLookup("api-gateway", func(string) (string, bool) { return "", false })
	if err == nil {
		t.Fatalf("expected error when database configuration is missing")
	}
}

func TestLoadFromLookup_ProductionSafetyGuards(t *testing.T) {
	base := map[string]string{
		"APP_ENV":                 "production",
		"DATABASE_URL":            "postgres://loadtest_prod:strongpass@postgres:5432/loadtest?sslmode=disable",
		"COOKIE_SECURE":           "true",
		"INTERNAL_SERVICE_SECRET": "0123456789abcdef0123456789abcdef",
		"FRONTEND_ORIGIN":         "https://loadtest.example.com",
	}
	lookup := func(m map[string]string) LookupFunc {
		return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
	}

	if _, err := LoadFromLookup("api-gateway", lookup(base)); err != nil {
		t.Fatalf("expected valid production config to pass, got %v", err)
	}

	insecureCookie := map[string]string{
		"APP_ENV":                 "production",
		"DATABASE_URL":            base["DATABASE_URL"],
		"COOKIE_SECURE":           "false",
		"INTERNAL_SERVICE_SECRET": base["INTERNAL_SERVICE_SECRET"],
		"FRONTEND_ORIGIN":         base["FRONTEND_ORIGIN"],
	}
	if _, err := LoadFromLookup("api-gateway", lookup(insecureCookie)); err == nil {
		t.Fatalf("expected error when COOKIE_SECURE=false in production")
	}

	defaultCreds := map[string]string{
		"APP_ENV":                 "production",
		"DATABASE_URL":            "postgres://admin:admin@postgres:5432/loadtest?sslmode=disable",
		"COOKIE_SECURE":           "true",
		"INTERNAL_SERVICE_SECRET": base["INTERNAL_SERVICE_SECRET"],
		"FRONTEND_ORIGIN":         base["FRONTEND_ORIGIN"],
	}
	if _, err := LoadFromLookup("api-gateway", lookup(defaultCreds)); err == nil {
		t.Fatalf("expected error when default admin:admin credentials are used in production")
	}
}
