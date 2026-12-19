package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"shared/config"
	"shared/contracts"
)

const (
	sessionContextKey = "anonymous_session_id"
	sessionTokenBytes = 32
)

var (
	errSessionMissing = errors.New("session cookie missing")
	errSessionInvalid = errors.New("session invalid")
	errSessionExpired = errors.New("session expired")
	errSessionRevoked = errors.New("session revoked")
)

type AnonymousSession struct {
	ID         string     `json:"id"`
	TokenHash  string     `json:"-"`
	CreatedAt  time.Time  `json:"created_at"`
	ExpiresAt  time.Time  `json:"expires_at"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
	LastSeenAt *time.Time `json:"last_seen_at,omitempty"`
}

func generateSessionToken() (rawToken string, tokenHash string, err error) {
	buf := make([]byte, sessionTokenBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", "", err
	}
	rawToken = base64.RawURLEncoding.EncodeToString(buf)
	tokenHash = hashSessionToken(rawToken)
	return rawToken, tokenHash, nil
}

func hashSessionToken(rawToken string) string {
	sum := sha256.Sum256([]byte(rawToken))
	return hex.EncodeToString(sum[:])
}

func constantTimeHashEqual(a, b string) bool {
	if len(a) != len(b) || len(a) == 0 {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func parseCookieSameSite(mode string) http.SameSite {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "strict":
		return http.SameSiteStrictMode
	case "none":
		return http.SameSiteNoneMode
	default:
		return http.SameSiteLaxMode
	}
}

func (s *Server) cookieSettings() (name string, secure bool, sameSite http.SameSite, ttl time.Duration) {
	name = "anonymous_session"
	secure = true
	sameSite = http.SameSiteLaxMode
	ttl = 30 * 24 * time.Hour

	if s != nil && s.cfg != nil {
		if strings.TrimSpace(s.cfg.CookieName) != "" {
			name = strings.TrimSpace(s.cfg.CookieName)
		}
		secure = s.cfg.CookieSecure
		sameSite = parseCookieSameSite(s.cfg.CookieSameSite)
		if s.cfg.AnonymousSessionTTLDays > 0 {
			ttl = time.Duration(s.cfg.AnonymousSessionTTLDays) * 24 * time.Hour
		}
	}
	return name, secure, sameSite, ttl
}

func (s *Server) setSessionCookie(w http.ResponseWriter, rawToken string, expiresAt time.Time) {
	name, secure, sameSite, _ := s.cookieSettings()
	maxAge := int(time.Until(expiresAt).Seconds())
	if maxAge < 0 {
		maxAge = 0
	}
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    rawToken,
		Path:     "/",
		Expires:  expiresAt.UTC(),
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   secure,
		SameSite: sameSite,
	})
}

func (s *Server) clearSessionCookie(w http.ResponseWriter) {
	name, secure, sameSite, _ := s.cookieSettings()
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    "",
		Path:     "/",
		Expires:  time.Unix(0, 0).UTC(),
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   secure,
		SameSite: sameSite,
	})
}

func (st *Store) CreateAnonymousSession(ctx context.Context, ttl time.Duration) (*AnonymousSession, string, error) {
	id, err := contracts.NewUUID()
	if err != nil {
		return nil, "", err
	}
	rawToken, tokenHash, err := generateSessionToken()
	if err != nil {
		return nil, "", err
	}

	now := time.Now().UTC()
	expiresAt := now.Add(ttl)

	_, err = st.db.ExecContext(ctx, `
		INSERT INTO anonymous_sessions (id, token_hash, created_at, expires_at, last_seen_at)
		VALUES ($1, $2, $3, $4, $3)
	`, id, tokenHash, now, expiresAt)
	if err != nil {
		return nil, "", err
	}

	return &AnonymousSession{
		ID:         id,
		TokenHash:  tokenHash,
		CreatedAt:  now,
		ExpiresAt:  expiresAt,
		LastSeenAt: &now,
	}, rawToken, nil
}

func (st *Store) ValidateSessionToken(ctx context.Context, rawToken string) (*AnonymousSession, error) {
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" || len(rawToken) < 16 {
		return nil, errSessionInvalid
	}
	if st == nil || st.db == nil {
		return nil, errors.New("database unavailable")
	}

	candidateHash := hashSessionToken(rawToken)
	var rec AnonymousSession
	var revokedAt, lastSeenAt sql.NullTime
	err := st.db.QueryRowContext(ctx, `
		SELECT id::text, token_hash, created_at, expires_at, revoked_at, last_seen_at
		FROM anonymous_sessions
		WHERE token_hash = $1
	`, candidateHash).Scan(
		&rec.ID, &rec.TokenHash, &rec.CreatedAt, &rec.ExpiresAt, &revokedAt, &lastSeenAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errSessionInvalid
	}
	if err != nil {
		return nil, err
	}

	if !constantTimeHashEqual(rec.TokenHash, candidateHash) {
		return nil, errSessionInvalid
	}
	if revokedAt.Valid {
		t := revokedAt.Time
		rec.RevokedAt = &t
		return nil, errSessionRevoked
	}
	if !rec.ExpiresAt.After(time.Now().UTC()) {
		return nil, errSessionExpired
	}
	if lastSeenAt.Valid {
		t := lastSeenAt.Time
		rec.LastSeenAt = &t
	}

	// Avoid write amplification on every status poll; refresh last_seen_at every 5 minutes.
	if rec.LastSeenAt == nil || time.Since(*rec.LastSeenAt) > 5*time.Minute {
		now := time.Now().UTC()
		_, _ = st.db.ExecContext(ctx, `UPDATE anonymous_sessions SET last_seen_at = $2 WHERE id = $1`, rec.ID, now)
		rec.LastSeenAt = &now
	}

	return &rec, nil
}

func (st *Store) RevokeSession(ctx context.Context, sessionID string) (bool, error) {
	res, err := st.db.ExecContext(ctx, `
		UPDATE anonymous_sessions
		SET revoked_at = COALESCE(revoked_at, NOW())
		WHERE id = $1 AND revoked_at IS NULL
	`, sessionID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// CleanupExpiredSessions deletes old expired or revoked sessions that do not own
// historical load tests or bulk tests, keeping test history intact.
func (st *Store) CleanupExpiredSessions(ctx context.Context) (int64, error) {
	if st == nil || st.db == nil {
		return 0, nil
	}
	res, err := st.db.ExecContext(ctx, `
		DELETE FROM anonymous_sessions s
		WHERE (s.expires_at < NOW() - interval '7 days' OR (s.revoked_at IS NOT NULL AND s.revoked_at < NOW() - interval '7 days'))
		  AND NOT EXISTS (SELECT 1 FROM load_tests lt WHERE lt.session_id = s.id)
		  AND NOT EXISTS (SELECT 1 FROM bulk_tests bt WHERE bt.session_id = s.id)
	`)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *Server) RunSessionCleanup(ctx context.Context) {
	ticker := time.NewTicker(1 * time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if deleted, err := s.store.CleanupExpiredSessions(ctx); err != nil && ctx.Err() == nil {
				s.log.Warn("expired session cleanup warning", "error", err.Error())
			} else if deleted > 0 {
				s.log.Info("cleaned up stale empty sessions", "count", deleted)
			}
		}
	}
}

func sessionErrorCode(err error) (string, string) {
	switch {
	case errors.Is(err, errSessionMissing):
		return "SESSION_MISSING", "Anonymous session cookie is missing"
	case errors.Is(err, errSessionExpired):
		return "SESSION_EXPIRED", "Your anonymous session has expired"
	case errors.Is(err, errSessionRevoked):
		return "SESSION_REVOKED", "Your anonymous session was revoked"
	default:
		return "SESSION_INVALID", "Your anonymous session is invalid or no longer available"
	}
}

// CreateAnonymousSession handles POST /api/v1/session/anonymous.
// If the browser already holds a valid active session cookie, it is reused without
// issuing duplicate sessions; otherwise a new cryptographic session & HttpOnly cookie are issued.
func (s *Server) CreateAnonymousSession(c *gin.Context) {
	if s.store == nil || s.store.db == nil {
		writeAPIError(c, http.StatusServiceUnavailable, "SESSION_UNAVAILABLE", "Session store unavailable")
		return
	}

	cookieName, _, _, ttl := s.cookieSettings()
	if rawCookie, err := c.Cookie(cookieName); err == nil && strings.TrimSpace(rawCookie) != "" {
		existing, valErr := s.store.ValidateSessionToken(c.Request.Context(), rawCookie)
		if valErr == nil && existing != nil {
			s.setSessionCookie(c.Writer, rawCookie, existing.ExpiresAt)
			c.JSON(http.StatusOK, gin.H{
				"success": true,
				"data": gin.H{
					"sessionId": existing.ID,
					"expiresAt": existing.ExpiresAt.UTC().Format(time.RFC3339),
					"reused":    true,
				},
			})
			return
		}
	}

	rec, rawToken, err := s.store.CreateAnonymousSession(c.Request.Context(), ttl)
	if err != nil {
		s.log.Error("failed to create anonymous session", "error", err.Error())
		writeAPIError(c, http.StatusInternalServerError, "SESSION_CREATE_FAILED", "Failed to initialize anonymous session")
		return
	}

	s.setSessionCookie(c.Writer, rawToken, rec.ExpiresAt)
	c.JSON(http.StatusCreated, gin.H{
		"success": true,
		"data": gin.H{
			"sessionId": rec.ID,
			"expiresAt": rec.ExpiresAt.UTC().Format(time.RFC3339),
			"reused":    false,
		},
	})
}

// GetSession handles GET /api/v1/session.
func (s *Server) GetSession(c *gin.Context) {
	if s.store == nil || s.store.db == nil {
		writeAPIError(c, http.StatusServiceUnavailable, "SESSION_UNAVAILABLE", "Session store unavailable")
		return
	}
	cookieName, _, _, _ := s.cookieSettings()
	rawCookie, err := c.Cookie(cookieName)
	if err != nil || strings.TrimSpace(rawCookie) == "" {
		code, msg := sessionErrorCode(errSessionMissing)
		writeAPIError(c, http.StatusUnauthorized, code, msg)
		return
	}

	rec, valErr := s.store.ValidateSessionToken(c.Request.Context(), rawCookie)
	if valErr != nil {
		if errors.Is(valErr, errSessionInvalid) || errors.Is(valErr, errSessionExpired) || errors.Is(valErr, errSessionRevoked) {
			s.clearSessionCookie(c.Writer)
			code, msg := sessionErrorCode(valErr)
			writeAPIError(c, http.StatusUnauthorized, code, msg)
			return
		}
		s.log.Error("session validation failed", "error", valErr.Error())
		writeAPIError(c, http.StatusInternalServerError, "SESSION_CHECK_FAILED", "Failed to verify anonymous session")
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"valid":      true,
			"sessionId":  rec.ID,
			"createdAt":  rec.CreatedAt.UTC().Format(time.RFC3339),
			"expiresAt":  rec.ExpiresAt.UTC().Format(time.RFC3339),
			"lastSeenAt": formatOptTime(rec.LastSeenAt),
		},
	})
}

// DeleteSession handles DELETE /api/v1/session.
// Revokes the current anonymous session without deleting historical test data.
func (s *Server) DeleteSession(c *gin.Context) {
	cookieName, _, _, _ := s.cookieSettings()
	rawCookie, err := c.Cookie(cookieName)
	if err != nil || strings.TrimSpace(rawCookie) == "" {
		s.clearSessionCookie(c.Writer)
		c.JSON(http.StatusOK, gin.H{
			"success": true,
			"data":    gin.H{"revoked": false},
		})
		return
	}

	revoked := false
	if s.store != nil && s.store.db != nil {
		if rec, valErr := s.store.ValidateSessionToken(c.Request.Context(), rawCookie); valErr == nil && rec != nil {
			revoked, _ = s.store.RevokeSession(c.Request.Context(), rec.ID)
		}
	}
	s.clearSessionCookie(c.Writer)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    gin.H{"revoked": revoked},
	})
}

func formatOptTime(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func writeAPIError(c *gin.Context, status int, code, message string) {
	c.JSON(status, gin.H{
		"success": false,
		"error": gin.H{
			"code":    code,
			"message": message,
		},
	})
}

// sessionIDFromContext retrieves the validated anonymous_session_id set by RequireAnonymousSession.
func sessionIDFromContext(c *gin.Context) (string, bool) {
	if c == nil {
		return "", false
	}
	val, exists := c.Get(sessionContextKey)
	if !exists {
		return "", false
	}
	id, ok := val.(string)
	if !ok || !contracts.IsValidUUID(id) {
		return "", false
	}
	return id, true
}

func ensureConfigDefaults(cfg *config.Config) *config.Config {
	if cfg == nil {
		return &config.Config{}
	}
	return cfg
}
