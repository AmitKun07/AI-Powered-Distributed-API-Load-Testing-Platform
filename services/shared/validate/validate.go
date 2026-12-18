package validate

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"
)

// AllowedMethods lists supported HTTP methods for load tests.
var AllowedMethods = map[string]bool{
	"GET":    true,
	"POST":   true,
	"PUT":    true,
	"PATCH":  true,
	"DELETE": true,
}

// Limits holds configurable request validation constraints.
type Limits struct {
	MaxRequests         int
	MaxConcurrency      int
	DefaultTimeoutMs    int
	MaxTimeoutMs        int
	MaxBodyBytes        int
	MaxHeaders          int
	AllowPrivateTargets bool
}

// TestInput represents the sanitized request payload for creating a load test.
type TestInput struct {
	TestName    string            `json:"test_name"`
	URL         string            `json:"url"`
	Method      string            `json:"method"`
	Headers     map[string]string `json:"headers"`
	Body        string            `json:"body"`
	Requests    int               `json:"requests"`
	Concurrency int               `json:"concurrency"`
	TimeoutMs   int               `json:"timeout_ms"`
}

// ValidateTestInput validates and normalizes a load test creation payload.
func ValidateTestInput(ctx context.Context, in TestInput, lim Limits) (TestInput, error) {
	in.TestName = strings.TrimSpace(in.TestName)
	if len(in.TestName) > 120 {
		return in, fmt.Errorf("test_name must not exceed 120 characters")
	}

	in.URL = strings.TrimSpace(in.URL)
	if err := ValidateTargetURL(ctx, in.URL, lim.AllowPrivateTargets); err != nil {
		return in, err
	}

	if strings.TrimSpace(in.Method) == "" {
		in.Method = "GET"
	} else {
		in.Method = strings.ToUpper(strings.TrimSpace(in.Method))
	}
	if !AllowedMethods[in.Method] {
		return in, fmt.Errorf("unsupported HTTP method %q: allowed GET, POST, PUT, PATCH, DELETE", in.Method)
	}

	if in.Requests <= 0 {
		return in, fmt.Errorf("requests must be greater than 0")
	}
	if lim.MaxRequests > 0 && in.Requests > lim.MaxRequests {
		return in, fmt.Errorf("requests (%d) exceeds maximum allowed (%d)", in.Requests, lim.MaxRequests)
	}

	if in.Concurrency <= 0 {
		return in, fmt.Errorf("concurrency must be greater than 0")
	}
	if lim.MaxConcurrency > 0 && in.Concurrency > lim.MaxConcurrency {
		return in, fmt.Errorf("concurrency (%d) exceeds maximum allowed (%d)", in.Concurrency, lim.MaxConcurrency)
	}
	if in.Concurrency > in.Requests {
		in.Concurrency = in.Requests
	}

	if in.TimeoutMs == 0 {
		in.TimeoutMs = lim.DefaultTimeoutMs
		if in.TimeoutMs <= 0 {
			in.TimeoutMs = 10000
		}
	}
	if in.TimeoutMs < 100 {
		return in, fmt.Errorf("timeout_ms must be at least 100 ms")
	}
	if lim.MaxTimeoutMs > 0 && in.TimeoutMs > lim.MaxTimeoutMs {
		return in, fmt.Errorf("timeout_ms (%d) exceeds maximum allowed (%d)", in.TimeoutMs, lim.MaxTimeoutMs)
	}

	maxBody := lim.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = 1048576
	}
	if len(in.Body) > maxBody {
		return in, fmt.Errorf("request body size (%d bytes) exceeds maximum allowed (%d bytes)", len(in.Body), maxBody)
	}

	maxHeaders := lim.MaxHeaders
	if maxHeaders <= 0 {
		maxHeaders = 50
	}
	if len(in.Headers) > maxHeaders {
		return in, fmt.Errorf("too many headers (%d > %d)", len(in.Headers), maxHeaders)
	}

	cleanHeaders := make(map[string]string, len(in.Headers))
	for k, v := range in.Headers {
		tk := strings.TrimSpace(k)
		if tk == "" {
			return in, fmt.Errorf("header name cannot be empty")
		}
		if strings.ContainsAny(tk, "\r\n:") || strings.ContainsAny(v, "\r\n") {
			return in, fmt.Errorf("invalid characters in header %q", tk)
		}
		if len(tk) > 128 || len(v) > 4096 {
			return in, fmt.Errorf("header %q exceeds length limit", tk)
		}
		cleanHeaders[tk] = v
	}
	in.Headers = cleanHeaders

	return in, nil
}

// ValidateTargetURL checks URL syntax, scheme, host, and SSRF IP restrictions
// including DNS resolution unless allowPrivate is explicitly true.
func ValidateTargetURL(ctx context.Context, rawURL string, allowPrivate bool) error {
	return ValidateTargetURLWithResolver(ctx, rawURL, allowPrivate, net.DefaultResolver.LookupIPAddr)
}

// LookupIPFunc abstracts DNS resolution for deterministic SSRF unit testing.
type LookupIPFunc func(ctx context.Context, host string) ([]net.IPAddr, error)

// ValidateTargetURLWithResolver validates URL safety using the supplied DNS resolver.
func ValidateTargetURLWithResolver(ctx context.Context, rawURL string, allowPrivate bool, lookup LookupIPFunc) error {
	if rawURL == "" {
		return fmt.Errorf("url is required")
	}
	if len(rawURL) > 2048 {
		return fmt.Errorf("url exceeds maximum length of 2048 characters")
	}
	parsed, err := url.ParseRequestURI(rawURL)
	if err != nil {
		return fmt.Errorf("invalid url format: %w", err)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("unsupported url scheme %q: only http and https are allowed", parsed.Scheme)
	}
	if parsed.User != nil {
		return fmt.Errorf("url must not contain embedded credentials")
	}

	hostname := strings.ToLower(parsed.Hostname())
	if hostname == "" {
		return fmt.Errorf("url must include a valid host")
	}

	if allowPrivate {
		return nil
	}

	if strings.Contains(hostname, "%") {
		return fmt.Errorf("target host %q contains prohibited zone identifier", hostname)
	}

	if isBlockedHostname(hostname) {
		return fmt.Errorf("target host %q is blocked by SSRF policy", hostname)
	}

	if altIP, isAlt := parseAlternateIPv4(hostname); isAlt {
		if IsRestrictedIP(altIP) {
			return fmt.Errorf("target IP %q is in a restricted/private range", altIP.String())
		}
		return fmt.Errorf("non-canonical IP encoding %q is not permitted", hostname)
	}

	if ip := net.ParseIP(hostname); ip != nil {
		if IsRestrictedIP(ip) {
			return fmt.Errorf("target IP %q is in a restricted/private range", ip.String())
		}
		return nil
	}

	resolveCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	addrs, err := lookup(resolveCtx, hostname)
	if err != nil {
		return fmt.Errorf("failed to resolve target host %q", hostname)
	}
	if len(addrs) == 0 {
		return fmt.Errorf("target host %q resolved to no addresses", hostname)
	}
	for _, addr := range addrs {
		if IsRestrictedIP(addr.IP) {
			return fmt.Errorf("target host %q resolves to restricted IP range", hostname)
		}
	}
	return nil
}

func isBlockedHostname(hostname string) bool {
	if hostname == "localhost" ||
		strings.HasSuffix(hostname, ".localhost") ||
		strings.HasSuffix(hostname, ".local") ||
		strings.HasSuffix(hostname, ".internal") ||
		hostname == "metadata.google.internal" ||
		hostname == "metadata" {
		return true
	}
	// Internal docker-compose service hostnames without a dot
	switch hostname {
	case "postgres", "redis", "kafka", "zookeeper", "gateway", "worker", "metrics-processor", "ai-analyzer", "prometheus", "grafana":
		return true
	}
	return false
}

// IsRestrictedIP returns true for loopback, private RFC1918/RFC4193, link-local,
// cloud metadata, multicast, or unspecified IP addresses.
func IsRestrictedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip4 := ip.To4(); ip4 != nil {
		ip = ip4
	}
	if ip.IsLoopback() ||
		ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() ||
		ip.IsInterfaceLocalMulticast() ||
		ip.IsUnspecified() {
		return true
	}

	// Carrier-grade NAT 100.64.0.0/10 (RFC 6598) and metadata 169.254.169.254
	if ip4 := ip.To4(); ip4 != nil {
		if ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127 {
			return true
		}
		if ip4[0] == 0 {
			return true
		}
		if ip4[0] == 169 && ip4[1] == 254 {
			return true
		}
		// Benchmark testing 198.18.0.0/15
		if ip4[0] == 198 && (ip4[1] == 18 || ip4[1] == 19) {
			return true
		}
		return false
	}

	// IPv6 NAT64 (64:ff9b::/96), Teredo (2001::/32), Documentation (2001:db8::/32), 6to4 (2002::/16)
	if ip16 := ip.To16(); ip16 != nil {
		if ip16[0] == 0x00 && ip16[1] == 0x64 && ip16[2] == 0xff && ip16[3] == 0x9b {
			return true
		}
		if ip16[0] == 0x20 && ip16[1] == 0x01 && ip16[2] == 0x00 && ip16[3] == 0x00 {
			return true
		}
		if ip16[0] == 0x20 && ip16[1] == 0x01 && ip16[2] == 0x0d && ip16[3] == 0xb8 {
			return true
		}
		if ip16[0] == 0x20 && ip16[1] == 0x02 {
			return true
		}
	}
	return false
}
