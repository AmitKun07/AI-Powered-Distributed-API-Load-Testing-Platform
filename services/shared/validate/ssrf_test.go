package validate

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSSRF_BlockedURLsAndEncodings(t *testing.T) {
	ctx := context.Background()
	publicResolver := func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
	}

	blocked := []string{
		"http://127.0.0.1",
		"http://127.0.0.1:8080/health",
		"http://localhost/admin",
		"http://sub.localhost/api",
		"http://169.254.169.254/latest/meta-data/",
		"http://10.0.0.1/",
		"http://172.16.0.5/",
		"http://192.168.1.1/",
		"http://100.64.0.1/",
		"http://[::1]:8080/",
		"http://[fe80::1]/",
		"http://[fc00::1]/",
		"http://[::ffff:127.0.0.1]/",
		"http://[::ffff:169.254.169.254]/",
		"http://[::ffff:10.0.0.1]/",
		"http://2130706433/",
		"http://0x7f000001/",
		"http://0177.0.0.1/",
		"http://127.1/",
		"http://user:pass@example.com/",
		"file:///etc/passwd",
		"gopher://example.com:70/",
		"http://[fe80::1%25eth0]/",
		"not a url",
	}

	for _, raw := range blocked {
		if err := ValidateTargetURLWithResolver(ctx, raw, false, publicResolver); err == nil {
			t.Errorf("expected SSRF URL %q to be rejected", raw)
		}
	}
}

func TestSSRF_DNSFailureRejected(t *testing.T) {
	failingResolver := func(context.Context, string) ([]net.IPAddr, error) {
		return nil, errors.New("dns NXDOMAIN")
	}
	if err := ValidateTargetURLWithResolver(context.Background(), "https://nonexistent.example.invalid", false, failingResolver); err == nil {
		t.Fatalf("expected DNS failure to fail validation")
	}
}

func TestSSRF_RedirectToPrivateOrLocalhostBlocked(t *testing.T) {
	// Internal server on 127.0.0.1 representing protected service
	internalTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("secret"))
	}))
	defer internalTarget.Close()

	// Redirector server that redirects to localhost/127.0.0.1
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, internalTarget.URL, http.StatusFound)
	}))
	defer redirector.Close()

	// Simulate redirector having a public hostname, while AllowPrivateTargets is false
	// Validate CheckRedirect directly via client with resolver pointing public.example -> 127.0.0.1 blocked at dial,
	// AND test CheckRedirect rejecting redirect to 127.0.0.1 even if initial host were allowed.
	client := NewSafeHTTPClient(SafeClientOptions{
		AllowPrivateTargets: false,
		MaxRedirects:        5,
		RequestTimeout:      3 * time.Second,
	})

	// Direct call to redirector (127.0.0.1) is blocked by DialContext
	_, err := client.Get(redirector.URL)
	if !errors.Is(err, ErrSSRFBlocked) {
		t.Fatalf("expected ErrSSRFBlocked for direct loopback request, got %v", err)
	}

	// Test CheckRedirect independently: simulate hop from https://public.example -> http://127.0.0.1
	reqRedirect, _ := http.NewRequest(http.MethodGet, internalTarget.URL, nil)
	prevReq, _ := http.NewRequest(http.MethodGet, "https://public.example/start", nil)
	prevReq.Header.Set("Authorization", "Bearer top-secret")
	if err := client.CheckRedirect(reqRedirect, []*http.Request{prevReq}); !errors.Is(err, ErrSSRFBlocked) {
		t.Fatalf("expected CheckRedirect to block redirect to 127.0.0.1 with ErrSSRFBlocked, got %v", err)
	}
}

func TestSSRF_RedirectChainLimitEnforced(t *testing.T) {
	publicResolver := func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
	}
	client := NewSafeHTTPClient(SafeClientOptions{
		AllowPrivateTargets: false,
		MaxRedirects:        3,
		Resolver:            publicResolver,
	})

	via := make([]*http.Request, 3)
	for i := range via {
		via[i], _ = http.NewRequest(http.MethodGet, "https://example.com/hop", nil)
	}
	nextReq, _ := http.NewRequest(http.MethodGet, "https://example.com/hop4", nil)
	err := client.CheckRedirect(nextReq, via)
	if err == nil || !strings.Contains(err.Error(), "redirects") {
		t.Fatalf("expected max redirect error, got %v", err)
	}
}

func TestSSRF_DNSRebindingSimulationBlockedAtDialTime(t *testing.T) {
	// Simulate an attacker DNS server that returns a public IP on lookup #1
	// (e.g. during pre-flight validation) and switches to 127.0.0.1 on lookup #2 (dial time).
	var calls atomic.Int32
	rebindingResolver := func(context.Context, string) ([]net.IPAddr, error) {
		n := calls.Add(1)
		if n == 1 {
			return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
		}
		return []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}}, nil
	}

	// Step 1: Pre-flight validation passes on lookup #1 (93.184.216.34)
	if err := ValidateTargetURLWithResolver(context.Background(), "http://rebind.attacker.test:8080/", false, rebindingResolver); err != nil {
		t.Fatalf("expected pre-flight lookup #1 to pass, got %v", err)
	}

	// Step 2: SafeHTTPClient DialContext performs lookup #2 and MUST block 127.0.0.1 at connection time!
	client := NewSafeHTTPClient(SafeClientOptions{
		AllowPrivateTargets: false,
		RequestTimeout:      2 * time.Second,
		Resolver:            rebindingResolver,
	})
	_, err := client.Get("http://rebind.attacker.test:8080/")
	if !errors.Is(err, ErrSSRFBlocked) {
		t.Fatalf("expected DNS rebinding attempt to be blocked with ErrSSRFBlocked at dial time, got %v", err)
	}
}
