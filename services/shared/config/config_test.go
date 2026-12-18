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
