package main

import (
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
)

// RequireAnonymousSession validates the HttpOnly anonymous session cookie, verifies
// the SHA-256 token hash in PostgreSQL, enforces expiration/revocation, and populates
// anonymous_session_id in the Gin request context.
func (s *Server) RequireAnonymousSession() gin.HandlerFunc {
	return func(c *gin.Context) {
		if s.store == nil || s.store.db == nil {
			writeAPIError(c, http.StatusServiceUnavailable, "SESSION_UNAVAILABLE", "Database unavailable for session verification")
			c.Abort()
			return
		}

		cookieName, _, _, _ := s.cookieSettings()
		rawCookie, err := c.Cookie(cookieName)
		if err != nil || strings.TrimSpace(rawCookie) == "" {
			code, msg := sessionErrorCode(errSessionMissing)
			writeAPIError(c, http.StatusUnauthorized, code, msg)
			c.Abort()
			return
		}

		rec, valErr := s.store.ValidateSessionToken(c.Request.Context(), rawCookie)
		if valErr != nil {
			if errors.Is(valErr, errSessionInvalid) || errors.Is(valErr, errSessionExpired) || errors.Is(valErr, errSessionRevoked) {
				s.clearSessionCookie(c.Writer)
				code, msg := sessionErrorCode(valErr)
				writeAPIError(c, http.StatusUnauthorized, code, msg)
				c.Abort()
				return
			}
			s.log.Error("session middleware db error", "error", valErr.Error())
			writeAPIError(c, http.StatusInternalServerError, "SESSION_CHECK_FAILED", "Unable to verify anonymous session")
			c.Abort()
			return
		}

		c.Set(sessionContextKey, rec.ID)
		c.Next()
	}
}

// RequireCSRFOrigin protects cookie-authenticated state-changing endpoints against CSRF
// by verifying browser Fetch metadata and Origin/Referer headers against allowed origins.
func (s *Server) RequireCSRFOrigin() gin.HandlerFunc {
	return func(c *gin.Context) {
		switch c.Request.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			c.Next()
			return
		}

		// Block explicit browser cross-site fetches immediately.
		fetchSite := strings.ToLower(strings.TrimSpace(c.GetHeader("Sec-Fetch-Site")))
		if fetchSite == "cross-site" {
			writeAPIError(c, http.StatusForbidden, "CSRF_ORIGIN_MISMATCH", "Cross-site state-changing requests are forbidden")
			c.Abort()
			return
		}

		allowed := s.allowedOriginSet(c.Request)

		if origin := strings.TrimSpace(c.GetHeader("Origin")); origin != "" {
			normOrigin, ok := normalizeOrigin(origin)
			if !ok || !allowed[normOrigin] {
				writeAPIError(c, http.StatusForbidden, "CSRF_ORIGIN_MISMATCH", "Request origin is not permitted")
				c.Abort()
				return
			}
			c.Next()
			return
		}

		if referer := strings.TrimSpace(c.GetHeader("Referer")); referer != "" {
			normRef, ok := normalizeOrigin(referer)
			if !ok || !allowed[normRef] {
				writeAPIError(c, http.StatusForbidden, "CSRF_ORIGIN_MISMATCH", "Request referer is not permitted")
				c.Abort()
				return
			}
			c.Next()
			return
		}

		c.Next()
	}
}

func (s *Server) allowedOriginSet(r *http.Request) map[string]bool {
	allowed := map[string]bool{}
	if s != nil && s.cfg != nil {
		for _, o := range s.cfg.FrontendOrigins {
			if norm, ok := normalizeOrigin(o); ok {
				allowed[norm] = true
			}
		}
	}

	proto := "http"
	if r.TLS != nil {
		proto = "https"
	}
	if r.Host != "" {
		allowed[proto+"://"+strings.ToLower(r.Host)] = true
	}

	if s.isTrustedProxy(r.RemoteAddr) {
		if xfProto := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0]); xfProto != "" {
			lp := strings.ToLower(xfProto)
			if lp == "http" || lp == "https" {
				proto = lp
			}
		}
		if r.Host != "" {
			allowed[proto+"://"+strings.ToLower(r.Host)] = true
		}
		if xfHost := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Host"), ",")[0]); xfHost != "" {
			allowed[proto+"://"+strings.ToLower(xfHost)] = true
		}
	}
	return allowed
}

func (s *Server) isTrustedProxy(remoteAddr string) bool {
	if s == nil || s.cfg == nil || len(s.cfg.TrustedProxies) == 0 {
		return false
	}
	host := strings.TrimSpace(remoteAddr)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	for _, entry := range s.cfg.TrustedProxies {
		entry = strings.TrimSpace(entry)
		if entry == "" || strings.EqualFold(entry, "none") {
			continue
		}
		if _, cidr, err := net.ParseCIDR(entry); err == nil {
			if cidr.Contains(ip) {
				return true
			}
		} else if parsed := net.ParseIP(entry); parsed != nil && parsed.Equal(ip) {
			return true
		}
	}
	return false
}

func normalizeOrigin(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", false
	}
	return scheme + "://" + strings.ToLower(u.Host), true
}
