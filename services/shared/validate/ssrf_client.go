package validate

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ErrSSRFBlocked indicates a target URL or resolved IP was rejected by SSRF policy.
var ErrSSRFBlocked = errors.New("blocked by SSRF policy")

// SafeClientOptions configures an SSRF-protected HTTP client and transport.
type SafeClientOptions struct {
	AllowPrivateTargets bool
	MaxRedirects        int
	MaxIdleConns        int
	MaxIdleConnsPerHost int
	DialTimeout         time.Duration
	RequestTimeout      time.Duration
	Resolver            LookupIPFunc
}

// NewSafeTransport constructs an http.Transport whose DialContext resolves DNS
// once, validates every resolved IP against IsRestrictedIP, and dials only the
// validated IP address directly (eliminating DNS rebinding TOCTOU).
func NewSafeTransport(opts SafeClientOptions) *http.Transport {
	resolver := opts.Resolver
	if resolver == nil {
		resolver = net.DefaultResolver.LookupIPAddr
	}
	dialTimeout := opts.DialTimeout
	if dialTimeout <= 0 {
		dialTimeout = 5 * time.Second
	}
	maxIdlePerHost := opts.MaxIdleConnsPerHost
	if maxIdlePerHost <= 0 {
		maxIdlePerHost = 256
	}
	maxIdle := opts.MaxIdleConns
	if maxIdle <= 0 {
		maxIdle = maxIdlePerHost * 2
	}

	baseDialer := &net.Dialer{
		Timeout:   dialTimeout,
		KeepAlive: 30 * time.Second,
	}

	var proxyFunc func(*http.Request) (*url.URL, error)
	if opts.AllowPrivateTargets {
		proxyFunc = http.ProxyFromEnvironment
	}

	return &http.Transport{
		Proxy:                 proxyFunc,
		MaxIdleConns:          maxIdle,
		MaxIdleConnsPerHost:   maxIdlePerHost,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, fmt.Errorf("invalid dial address %q: %w", addr, err)
			}

			if opts.AllowPrivateTargets {
				return baseDialer.DialContext(ctx, network, addr)
			}

			cleanHost := strings.ToLower(strings.Trim(host, "[]"))
			if strings.Contains(cleanHost, "%") {
				return nil, fmt.Errorf("%w: zoned IPv6 host %q is prohibited", ErrSSRFBlocked, host)
			}
			if isBlockedHostname(cleanHost) {
				return nil, fmt.Errorf("%w: host %q is prohibited", ErrSSRFBlocked, cleanHost)
			}
			if altIP, isAlt := parseAlternateIPv4(cleanHost); isAlt {
				if IsRestrictedIP(altIP) {
					return nil, fmt.Errorf("%w: alternate IP encoding %q resolves to restricted address", ErrSSRFBlocked, cleanHost)
				}
				return baseDialer.DialContext(ctx, network, net.JoinHostPort(altIP.String(), port))
			}
			if ip := net.ParseIP(cleanHost); ip != nil {
				if IsRestrictedIP(ip) {
					return nil, fmt.Errorf("%w: IP %q is restricted", ErrSSRFBlocked, ip.String())
				}
				return baseDialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			}

			resolveCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			addrs, err := resolver(resolveCtx, cleanHost)
			cancel()
			if err != nil {
				return nil, fmt.Errorf("dns lookup failed for %q: %w", cleanHost, err)
			}
			if len(addrs) == 0 {
				return nil, fmt.Errorf("no addresses resolved for %q", cleanHost)
			}

			for _, a := range addrs {
				if IsRestrictedIP(a.IP) {
					return nil, fmt.Errorf("%w: host %q resolved to restricted IP", ErrSSRFBlocked, cleanHost)
				}
			}

			var dialErr error
			for _, a := range addrs {
				conn, err := baseDialer.DialContext(ctx, network, net.JoinHostPort(a.IP.String(), port))
				if err == nil {
					return conn, nil
				}
				dialErr = err
			}
			return nil, dialErr
		},
	}
}

// NewSafeHTTPClient builds an http.Client with SSRF-protected DialContext and
// redirect-hop validation.
func NewSafeHTTPClient(opts SafeClientOptions) *http.Client {
	resolver := opts.Resolver
	if resolver == nil {
		resolver = net.DefaultResolver.LookupIPAddr
	}
	maxRedirects := opts.MaxRedirects
	if maxRedirects <= 0 {
		maxRedirects = 5
	}

	return &http.Client{
		Timeout:   opts.RequestTimeout,
		Transport: NewSafeTransport(opts),
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxRedirects {
				return fmt.Errorf("stopped after %d redirects", maxRedirects)
			}
			if err := ValidateTargetURLWithResolver(req.Context(), req.URL.String(), opts.AllowPrivateTargets, resolver); err != nil {
				return fmt.Errorf("%w: redirect target rejected: %v", ErrSSRFBlocked, err)
			}
			if len(via) > 0 {
				prev := via[len(via)-1].URL
				if !strings.EqualFold(prev.Scheme, req.URL.Scheme) || !strings.EqualFold(prev.Host, req.URL.Host) {
					req.Header.Del("Authorization")
					req.Header.Del("Cookie")
				}
			}
			return nil
		},
	}
}

// parseAlternateIPv4 detects single-integer (decimal/hex) or octal/hex dotted IPv4 forms
// such as 2130706433, 0x7f000001, or 0177.0.0.1.
func parseAlternateIPv4(host string) (net.IP, bool) {
	if host == "" {
		return nil, false
	}
	// Single integer form: decimal or 0x hex
	if strings.HasPrefix(host, "0x") || isAllDigits(host) {
		val, err := strconv.ParseUint(host, 0, 32)
		if err == nil {
			return net.IPv4(byte(val>>24), byte(val>>16), byte(val>>8), byte(val)), true
		}
	}
	// Dotted parts where any segment has leading 0 (octal) or 0x (hex)
	parts := strings.Split(host, ".")
	if len(parts) >= 2 && len(parts) <= 4 {
		hasNonDecimal := false
		vals := make([]uint64, len(parts))
		for i, p := range parts {
			if p == "" {
				return nil, false
			}
			if strings.HasPrefix(p, "0x") || (len(p) > 1 && strings.HasPrefix(p, "0")) {
				hasNonDecimal = true
			}
			v, err := strconv.ParseUint(p, 0, 32)
			if err != nil {
				return nil, false
			}
			vals[i] = v
		}
		if hasNonDecimal || len(parts) < 4 {
			var ip32 uint32
			switch len(vals) {
			case 2:
				if vals[0] > 0xff || vals[1] > 0xffffff {
					return nil, false
				}
				ip32 = uint32(vals[0]<<24) | uint32(vals[1])
			case 3:
				if vals[0] > 0xff || vals[1] > 0xff || vals[2] > 0xffff {
					return nil, false
				}
				ip32 = uint32(vals[0]<<24) | uint32(vals[1]<<16) | uint32(vals[2])
			case 4:
				if vals[0] > 0xff || vals[1] > 0xff || vals[2] > 0xff || vals[3] > 0xff {
					return nil, false
				}
				ip32 = uint32(vals[0]<<24) | uint32(vals[1]<<16) | uint32(vals[2]<<8) | uint32(vals[3])
			}
			return net.IPv4(byte(ip32>>24), byte(ip32>>16), byte(ip32>>8), byte(ip32)), true
		}
	}
	return nil, false
}

func isAllDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return len(s) > 0
}
