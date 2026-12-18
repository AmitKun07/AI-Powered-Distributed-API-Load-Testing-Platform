package validate

import (
	"context"
	"net"
	"testing"
)

func TestValidateTargetURL_SSRFProtection(t *testing.T) {
	ctx := context.Background()
	publicResolver := func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
	}
	privateResolver := func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("10.0.0.5")}}, nil
	}

	if err := ValidateTargetURLWithResolver(ctx, "https://example.com/api", false, publicResolver); err != nil {
		t.Fatalf("expected public URL to pass, got: %v", err)
	}

	blocked := []string{
		"http://localhost:8080/test",
		"http://127.0.0.1:8080",
		"http://169.254.169.254/latest/meta-data/",
		"http://192.168.1.10/admin",
		"http://postgres:5432",
		"ftp://example.com/file",
	}
	for _, u := range blocked {
		if err := ValidateTargetURLWithResolver(ctx, u, false, publicResolver); err == nil {
			t.Errorf("expected URL %q to be blocked", u)
		}
	}

	// DNS rebinding / hostname resolving to private IP must be blocked
	if err := ValidateTargetURLWithResolver(ctx, "https://internal.example.com", false, privateResolver); err == nil {
		t.Errorf("expected hostname resolving to 10.0.0.5 to be blocked")
	}

	// Explicit dev override allows private targets
	if err := ValidateTargetURLWithResolver(ctx, "http://localhost:8080/health", true, privateResolver); err != nil {
		t.Errorf("expected localhost to pass when allowPrivate=true, got: %v", err)
	}
}

func TestValidateTestInput(t *testing.T) {
	ctx := context.Background()
	lim := Limits{
		MaxRequests:         1000,
		MaxConcurrency:      100,
		DefaultTimeoutMs:    5000,
		MaxTimeoutMs:        30000,
		MaxBodyBytes:        1024,
		AllowPrivateTargets: true,
	}

	out, err := ValidateTestInput(ctx, TestInput{
		URL:         "http://localhost:8080/health",
		Requests:    10,
		Concurrency: 50,
	}, lim)
	if err != nil {
		t.Fatalf("unexpected validation error: %v", err)
	}
	if out.Method != "GET" {
		t.Errorf("expected default method GET, got %s", out.Method)
	}
	if out.Concurrency != 10 {
		t.Errorf("expected concurrency clamped to requests (10), got %d", out.Concurrency)
	}
	if out.TimeoutMs != 5000 {
		t.Errorf("expected default timeout 5000, got %d", out.TimeoutMs)
	}

	if _, err := ValidateTestInput(ctx, TestInput{
		URL:         "http://localhost:8080",
		Method:      "TRACE",
		Requests:    10,
		Concurrency: 2,
	}, lim); err == nil {
		t.Errorf("expected unsupported method TRACE to fail")
	}

	if _, err := ValidateTestInput(ctx, TestInput{
		URL:         "http://localhost:8080",
		Requests:    5000,
		Concurrency: 2,
	}, lim); err == nil {
		t.Errorf("expected requests > MaxRequests to fail")
	}
}
