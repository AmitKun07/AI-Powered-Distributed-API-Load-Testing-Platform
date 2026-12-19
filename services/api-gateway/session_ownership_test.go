package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus"

	"shared/cache"
	"shared/config"
	"shared/contracts"
	"shared/logging"
)

func newIntegrationServer(t *testing.T) *Server {
	t.Helper()
	conn := requireIntegrationDB(t)
	reg := prometheus.NewRegistry()
	return &Server{
		cfg: &config.Config{
			MaxRequests:                  1000,
			MaxConcurrency:               10,
			DefaultTimeoutMs:             5000,
			MaxTimeoutMs:                 30000,
			MaxBodyBytes:                 1024 * 64,
			AllowPrivateTargets:          false,
			FrontendOrigins:              []string{"http://localhost:5173"},
			KafkaJobsTopic:               "loadtest-jobs",
			AnonymousSessionTTLDays:      30,
			CookieName:                   "anonymous_session",
			CookieSecure:                 false,
			CookieSameSite:               "lax",
			AnonymousMaxActiveTests:      1,
			AnonymousMaxTestsPerHour:     10,
			AnonymousMaxBulkTestsPerHour: 3,
			AnonymousMaxRequestsPerTest:  1000,
			AnonymousMaxConcurrency:      10,
			AnonymousMaxTestDurationSecs: 30,
			AnonymousMaxBulkItems:        5,
			AnonymousRateLimitPerMin:     60,
		},
		store:       NewStore(conn),
		rateLimiter: NewSessionRateLimiter(nil, time.Minute),
		log:         logging.New("gw-session-test", "error"),
		metrics:     NewGatewayMetrics(reg),
	}
}

func createCookieSession(t *testing.T, router http.Handler) (string, *http.Cookie) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/session/anonymous", nil)
	req.Header.Set("Origin", "http://localhost:5173")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated && rec.Code != http.StatusOK {
		t.Fatalf("expected session create 200/201, got %d: %s", rec.Code, rec.Body.String())
	}

	var parsed struct {
		Success bool `json:"success"`
		Data    struct {
			SessionID string `json:"sessionId"`
			ExpiresAt string `json:"expiresAt"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &parsed); err != nil {
		t.Fatalf("unmarshal session response: %v", err)
	}
	if !parsed.Success || !contracts.IsValidUUID(parsed.Data.SessionID) {
		t.Fatalf("invalid session response: %+v", parsed)
	}

	cookies := rec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatalf("expected Set-Cookie header on anonymous session creation")
	}
	cookie := cookies[0]
	if !cookie.HttpOnly || cookie.Path != "/" || cookie.Value == "" {
		t.Fatalf("unexpected cookie attributes: %+v", cookie)
	}
	// Ensure raw secret token never appears in JSON body
	if strings.Contains(rec.Body.String(), cookie.Value) {
		t.Fatalf("SECURITY VIOLATION: raw session token leaked in JSON response")
	}
	return parsed.Data.SessionID, cookie
}

func TestIntegration_AnonymousSessionLifecycleAndSecurity(t *testing.T) {
	srv := newIntegrationServer(t)
	router := buildRouter(srv)

	// 1. Create Session A
	sid, cookie := createCookieSession(t, router)
	t.Cleanup(func() {
		_, _ = srv.store.db.Exec(`DELETE FROM anonymous_sessions WHERE id = $1`, sid)
	})

	// 2. Verify token_hash in Postgres differs from cookie value
	var storedHash string
	if err := srv.store.db.QueryRow(`SELECT token_hash FROM anonymous_sessions WHERE id = $1`, sid).Scan(&storedHash); err != nil {
		t.Fatalf("query stored token_hash: %v", err)
	}
	if storedHash == cookie.Value || storedHash != hashSessionToken(cookie.Value) {
		t.Fatalf("token_hash mismatch or plaintext stored")
	}

	// 3. Reusing valid cookie on POST /session/anonymous does NOT generate a duplicate session
	reuseReq := httptest.NewRequest(http.MethodPost, "/api/v1/session/anonymous", nil)
	reuseReq.Header.Set("Origin", "http://localhost:5173")
	reuseReq.AddCookie(cookie)
	reuseRec := httptest.NewRecorder()
	router.ServeHTTP(reuseRec, reuseReq)
	if reuseRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on session reuse, got %d", reuseRec.Code)
	}
	var reuseBody struct {
		Data struct {
			SessionID string `json:"sessionId"`
			Reused    bool   `json:"reused"`
		} `json:"data"`
	}
	_ = json.Unmarshal(reuseRec.Body.Bytes(), &reuseBody)
	if !reuseBody.Data.Reused || reuseBody.Data.SessionID != sid {
		t.Fatalf("expected session reuse for %s, got %+v", sid, reuseBody)
	}

	// 4. GET /api/v1/session returns valid metadata and never token/hash
	getReq := httptest.NewRequest(http.MethodGet, "/api/v1/session", nil)
	getReq.AddCookie(cookie)
	getRec := httptest.NewRecorder()
	router.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on GET /session, got %d", getRec.Code)
	}
	if strings.Contains(getRec.Body.String(), storedHash) || strings.Contains(getRec.Body.String(), cookie.Value) {
		t.Fatalf("GET /session exposed secret or hash")
	}

	// 5. Invalid cookie is rejected with 401
	badReq := httptest.NewRequest(http.MethodGet, "/api/v1/session", nil)
	badReq.AddCookie(&http.Cookie{Name: "anonymous_session", Value: "tampered-invalid-token-value-123456"})
	badRec := httptest.NewRecorder()
	router.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on invalid cookie, got %d", badRec.Code)
	}

	// 6. Expired session is rejected with 401
	_, _ = srv.store.db.Exec(`UPDATE anonymous_sessions SET expires_at = NOW() - interval '1 hour' WHERE id = $1`, sid)
	expReq := httptest.NewRequest(http.MethodGet, "/api/v1/session", nil)
	expReq.AddCookie(cookie)
	expRec := httptest.NewRecorder()
	router.ServeHTTP(expRec, expReq)
	if expRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on expired session, got %d", expRec.Code)
	}

	// Restore expiry and revoke via DELETE /api/v1/session
	_, _ = srv.store.db.Exec(`UPDATE anonymous_sessions SET expires_at = NOW() + interval '1 day' WHERE id = $1`, sid)
	delReq := httptest.NewRequest(http.MethodDelete, "/api/v1/session", nil)
	delReq.Header.Set("Origin", "http://localhost:5173")
	delReq.AddCookie(cookie)
	delRec := httptest.NewRecorder()
	router.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on DELETE /session, got %d", delRec.Code)
	}

	// Subsequent request with revoked cookie fails with 401
	postRevoke := httptest.NewRequest(http.MethodGet, "/api/v1/tests", nil)
	postRevoke.AddCookie(cookie)
	postRevokeRec := httptest.NewRecorder()
	router.ServeHTTP(postRevokeRec, postRevoke)
	if postRevokeRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after session revocation, got %d", postRevokeRec.Code)
	}
}

func TestIntegration_CrossSessionOwnershipIsolation(t *testing.T) {
	srv := newIntegrationServer(t)
	srv.cfg.AnonymousMaxActiveTests = 5
	router := buildRouter(srv)

	sidA, cookieA := createCookieSession(t, router)
	sidB, cookieB := createCookieSession(t, router)
	legacyTestID, _ := contracts.NewUUID()

	t.Cleanup(func() {
		_, _ = srv.store.db.Exec(`DELETE FROM load_tests WHERE session_id IN ($1, $2) OR id = $3`, sidA, sidB, legacyTestID)
		_, _ = srv.store.db.Exec(`DELETE FROM bulk_tests WHERE session_id IN ($1, $2)`, sidA, sidB)
		_, _ = srv.store.db.Exec(`DELETE FROM anonymous_sessions WHERE id IN ($1, $2)`, sidA, sidB)
	})

	// Insert an unowned legacy load test (session_id IS NULL) to verify migration preservation & isolation.
	_, err := srv.store.db.Exec(`
		INSERT INTO load_tests (id, session_id, test_name, url, method, total_requests, concurrency, status)
		VALUES ($1, NULL, 'legacy-unowned', 'https://example.com', 'GET', 10, 1, 'completed')
	`, legacyTestID)
	if err != nil {
		t.Fatalf("insert legacy row: %v", err)
	}

	// Session A creates Test A (and spoofing session_id in body must be ignored!)
	createTest := func(cookie *http.Cookie, name string) string {
		body := `{"test_name":"` + name + `","url":"https://example.com","method":"GET","requests":20,"concurrency":2,"session_id":"` + sidB + `"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/tests", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://localhost:5173")
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("create test %s failed (%d): %s", name, rec.Code, rec.Body.String())
		}
		var out struct {
			TestID string `json:"test_id"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out.TestID
	}

	testA := createTest(cookieA, "Test-A")
	testB := createTest(cookieB, "Test-B")

	// Session A creates Bulk A; Session B creates Bulk B
	createBulk := func(cookie *http.Cookie, name string) string {
		body := `{"name":"` + name + `","tests":[{"url":"https://example.com","method":"GET","requests":10,"concurrency":2}]}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/bulk-tests", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://localhost:5173")
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("create bulk %s failed (%d): %s", name, rec.Code, rec.Body.String())
		}
		var out struct {
			BulkID string `json:"bulk_test_id"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out.BulkID
	}

	bulkA := createBulk(cookieA, "Bulk-A")
	bulkB := createBulk(cookieB, "Bulk-B")

	// Verify DB stored true session A ownership despite spoofed session_id in JSON body
	var ownerA string
	_ = srv.store.db.QueryRow(`SELECT session_id::text FROM load_tests WHERE id = $1`, testA).Scan(&ownerA)
	if ownerA != sidA {
		t.Fatalf("spoofed session_id accepted! expected %s, got %s", sidA, ownerA)
	}

	// Verify positive ownership reads
	assertStatus := func(method, path string, cookie *http.Cookie, expected int) {
		t.Helper()
		req := httptest.NewRequest(method, path, nil)
		if method != http.MethodGet {
			req.Header.Set("Origin", "http://localhost:5173")
		}
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != expected {
			t.Fatalf("%s %s: expected %d, got %d (%s)", method, path, expected, rec.Code, rec.Body.String())
		}
	}

	assertStatus(http.MethodGet, "/api/v1/tests/"+testA, cookieA, http.StatusOK)
	assertStatus(http.MethodGet, "/api/v1/tests/"+testB, cookieB, http.StatusOK)
	assertStatus(http.MethodGet, "/api/v1/bulk-tests/"+bulkA, cookieA, http.StatusOK)
	assertStatus(http.MethodGet, "/api/v1/bulk-tests/"+bulkB, cookieB, http.StatusOK)

	// Cross-session isolation checks (A cannot read/mutate B, B cannot read/mutate A, neither sees legacyTestID)
	crossChecks := []struct {
		method string
		path   string
		cookie *http.Cookie
	}{
		{http.MethodGet, "/api/v1/tests/" + testB, cookieA},
		{http.MethodGet, "/api/v1/tests/" + testB + "/status", cookieA},
		{http.MethodGet, "/api/v1/tests/" + testB + "/results", cookieA},
		{http.MethodGet, "/api/v1/tests/" + testB + "/metrics", cookieA},
		{http.MethodPost, "/api/v1/tests/" + testB + "/cancel", cookieA},
		{http.MethodDelete, "/api/v1/tests/" + testB, cookieA},
		{http.MethodGet, "/api/v1/analyze/" + testB, cookieA},
		{http.MethodPost, "/api/v1/analyze/" + testB, cookieA},
		{http.MethodGet, "/api/v1/bulk-tests/" + bulkB, cookieA},
		{http.MethodPost, "/api/v1/bulk-tests/" + bulkB + "/cancel", cookieA},
		{http.MethodDelete, "/api/v1/bulk-tests/" + bulkB, cookieA},
		// Reverse B -> A
		{http.MethodGet, "/api/v1/tests/" + testA, cookieB},
		{http.MethodGet, "/api/v1/tests/" + testA + "/status", cookieB},
		{http.MethodGet, "/api/v1/tests/" + testA + "/results", cookieB},
		{http.MethodPost, "/api/v1/tests/" + testA + "/cancel", cookieB},
		{http.MethodDelete, "/api/v1/tests/" + testA, cookieB},
		{http.MethodGet, "/api/v1/bulk-tests/" + bulkA, cookieB},
		// Legacy unowned record inaccessible to both
		{http.MethodGet, "/api/v1/tests/" + legacyTestID, cookieA},
		{http.MethodGet, "/api/v1/tests/" + legacyTestID, cookieB},
	}

	for _, tc := range crossChecks {
		assertStatus(tc.method, tc.path, tc.cookie, http.StatusNotFound)
	}

	// List isolation: Session A list never contains testB or legacyTestID
	listReq := httptest.NewRequest(http.MethodGet, "/api/v1/tests?limit=50", nil)
	listReq.AddCookie(cookieA)
	listRec := httptest.NewRecorder()
	router.ServeHTTP(listRec, listReq)
	bodyStr := listRec.Body.String()
	if strings.Contains(bodyStr, testB) || strings.Contains(bodyStr, legacyTestID) {
		t.Fatalf("Session A list leaked foreign/legacy tests: %s", bodyStr)
	}
	if !strings.Contains(bodyStr, testA) {
		t.Fatalf("Session A list missing own testA: %s", bodyStr)
	}
}

func TestIntegration_ConcurrentQuotaAndStaleRecovery(t *testing.T) {
	srv := newIntegrationServer(t)
	srv.cfg.AnonymousMaxActiveTests = 1
	srv.cfg.AnonymousMaxTestsPerHour = 10
	router := buildRouter(srv)

	sid, cookie := createCookieSession(t, router)
	t.Cleanup(func() {
		_, _ = srv.store.db.Exec(`DELETE FROM load_tests WHERE session_id = $1`, sid)
		_, _ = srv.store.db.Exec(`DELETE FROM anonymous_sessions WHERE id = $1`, sid)
	})

	// Launch 5 concurrent test submissions simultaneously against MaxActiveTests=1
	const parallel = 5
	var wg sync.WaitGroup
	codes := make([]int, parallel)
	testIDs := make([]string, parallel)

	for i := 0; i < parallel; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			payload := `{"url":"https://example.com","method":"GET","requests":10,"concurrency":2}`
			req := httptest.NewRequest(http.MethodPost, "/api/v1/tests", bytes.NewBufferString(payload))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", "http://localhost:5173")
			req.AddCookie(cookie)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			codes[idx] = rec.Code
			if rec.Code == http.StatusAccepted {
				var out struct {
					TestID string `json:"test_id"`
				}
				_ = json.Unmarshal(rec.Body.Bytes(), &out)
				testIDs[idx] = out.TestID
			}
		}(i)
	}
	wg.Wait()

	acceptedCount := 0
	quotaRejectedCount := 0
	var activeTestID string
	for i, c := range codes {
		if c == http.StatusAccepted {
			acceptedCount++
			activeTestID = testIDs[i]
		} else if c == http.StatusTooManyRequests {
			quotaRejectedCount++
		} else {
			t.Fatalf("unexpected status code under quota contention: %d", c)
		}
	}
	if acceptedCount != 1 || quotaRejectedCount != parallel-1 {
		t.Fatalf("expected exactly 1 accepted and %d 429 rejected, got accepted=%d rejected=%d", parallel-1, acceptedCount, quotaRejectedCount)
	}

	// Simulate worker crash leaving job 'running' past stale lease (20m old) -> next submission reaps and succeeds!
	_, err := srv.store.db.ExecContext(context.Background(), `
		UPDATE load_tests
		SET status = 'running', claimed_at = NOW() - interval '20 minutes', started_at = NOW() - interval '20 minutes'
		WHERE id = $1
	`, activeTestID)
	if err != nil {
		t.Fatalf("simulate stale running job: %v", err)
	}

	reqRecover := httptest.NewRequest(http.MethodPost, "/api/v1/tests", bytes.NewBufferString(`{"url":"https://example.com","method":"GET","requests":10,"concurrency":2}`))
	reqRecover.Header.Set("Content-Type", "application/json")
	reqRecover.Header.Set("Origin", "http://localhost:5173")
	reqRecover.AddCookie(cookie)
	recRecover := httptest.NewRecorder()
	router.ServeHTTP(recRecover, reqRecover)
	if recRecover.Code != http.StatusAccepted {
		t.Fatalf("expected stale job recovery to free capacity for next submit (202), got %d: %s", recRecover.Code, recRecover.Body.String())
	}

	var reapedStatus string
	_ = srv.store.db.QueryRow(`SELECT status FROM load_tests WHERE id = $1`, activeTestID).Scan(&reapedStatus)
	if reapedStatus != contracts.StatusFailed {
		t.Fatalf("expected stale job marked failed, got %s", reapedStatus)
	}
}

func TestRateLimiterFallbackWhenRedisUnavailable(t *testing.T) {
	rl := NewSessionRateLimiter(&cache.Client{}, time.Minute)
	sid, _ := contracts.NewUUID()
	allowed1, rem1, _ := rl.allowLocal("ratelimit:session:"+sid+":create_test", 2)
	allowed2, rem2, _ := rl.allowLocal("ratelimit:session:"+sid+":create_test", 2)
	allowed3, rem3, _ := rl.allowLocal("ratelimit:session:"+sid+":create_test", 2)
	if !allowed1 || rem1 != 1 || !allowed2 || rem2 != 0 || allowed3 || rem3 != 0 {
		t.Fatalf("unexpected fallback rate limit sequence: (%v,%d) (%v,%d) (%v,%d)", allowed1, rem1, allowed2, rem2, allowed3, rem3)
	}
}

func TestCSRFOriginRejectsUntrustedXForwardedHost(t *testing.T) {
	srv := newTestServer()
	srv.cfg.TrustedProxies = []string{"172.16.0.0/12", "127.0.0.1/32"}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/mutate", srv.RequireCSRFOrigin(), func(c *gin.Context) { c.Status(http.StatusOK) })

	// Direct attacker from untrusted public IP spoofing X-Forwarded-Host + Origin must be rejected (403)
	reqUntrusted := httptest.NewRequest(http.MethodPost, "http://localhost:8080/mutate", nil)
	reqUntrusted.RemoteAddr = "203.0.113.10:44321"
	reqUntrusted.Header.Set("Origin", "https://evil.example")
	reqUntrusted.Header.Set("X-Forwarded-Host", "evil.example")
	reqUntrusted.Header.Set("X-Forwarded-Proto", "https")
	recUntrusted := httptest.NewRecorder()
	r.ServeHTTP(recUntrusted, reqUntrusted)
	if recUntrusted.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when untrusted client spoofs X-Forwarded-Host, got %d", recUntrusted.Code)
	}

	// Trusted Docker proxy forwarding matching frontend host works cleanly
	reqTrusted := httptest.NewRequest(http.MethodPost, "http://gateway:8080/mutate", nil)
	reqTrusted.RemoteAddr = "172.19.0.5:51234"
	reqTrusted.Header.Set("Origin", "https://app.example.com")
	reqTrusted.Header.Set("X-Forwarded-Host", "app.example.com")
	reqTrusted.Header.Set("X-Forwarded-Proto", "https")
	recTrusted := httptest.NewRecorder()
	r.ServeHTTP(recTrusted, reqTrusted)
	if recTrusted.Code != http.StatusOK {
		t.Fatalf("expected 200 when trusted proxy forwards X-Forwarded-Host, got %d", recTrusted.Code)
	}
}

func TestRateLimiterMultiReplicaFallbackAndFailClosed(t *testing.T) {
	reg := prometheus.NewRegistry()
	unavailRedis, _ := cache.NewClient(context.Background(), "redis://127.0.0.1:1/0", nil)
	if unavailRedis != nil {
		defer unavailRedis.Close()
	}

	srv := &Server{
		cfg: &config.Config{
			AnonymousRateLimitPerMin: 9,
			GatewayReplicas:          3,
			RateLimitFailClosed:      false,
		},
		rateLimiter: NewSessionRateLimiter(unavailRedis, time.Minute),
		metrics:     NewGatewayMetrics(reg),
	}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	sid, _ := contracts.NewUUID()
	r.POST("/limited", func(c *gin.Context) {
		c.Set(sessionContextKey, sid)
		c.Next()
	}, srv.RateLimitMiddleware("test_bucket", srv.rateLimitPerMin), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	// 9 / 3 replicas = 3 allowed locally when Redis is unavailable
	for i := 1; i <= 3; i++ {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/limited", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("call %d expected 200, got %d", i, rec.Code)
		}
	}
	rec4 := httptest.NewRecorder()
	r.ServeHTTP(rec4, httptest.NewRequest(http.MethodPost, "/limited", nil))
	if rec4.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 4th call blocked at replica-divided fallback limit (3), got %d", rec4.Code)
	}

	// With RateLimitFailClosed=true, Redis outage returns 503 instead of local fallback
	srv.cfg.RateLimitFailClosed = true
	recClosed := httptest.NewRecorder()
	r.ServeHTTP(recClosed, httptest.NewRequest(http.MethodPost, "/limited", nil))
	if recClosed.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when RateLimitFailClosed=true and Redis down, got %d", recClosed.Code)
	}
}

func TestIntegration_CleanupNeverDeletesSessionWithTests(t *testing.T) {
	srv := newIntegrationServer(t)
	ctx := context.Background()

	// Session 1: expired 10 days ago, NO tests -> should be cleaned up
	emptyRec, _, err := srv.store.CreateAnonymousSession(ctx, 24*time.Hour)
	if err != nil {
		t.Fatalf("create empty session: %v", err)
	}
	_, _ = srv.store.db.ExecContext(ctx, `UPDATE anonymous_sessions SET expires_at = NOW() - interval '10 days' WHERE id = $1`, emptyRec.ID)

	// Session 2: expired 10 days ago, HAS a test -> must NOT be deleted by CleanupExpiredSessions
	ownedRec, _, err := srv.store.CreateAnonymousSession(ctx, 24*time.Hour)
	if err != nil {
		t.Fatalf("create owned session: %v", err)
	}
	testID, _ := contracts.NewUUID()
	t.Cleanup(func() {
		_, _ = srv.store.db.Exec(`DELETE FROM load_tests WHERE id = $1`, testID)
		_, _ = srv.store.db.Exec(`DELETE FROM anonymous_sessions WHERE id IN ($1, $2)`, emptyRec.ID, ownedRec.ID)
	})

	_, err = srv.store.db.ExecContext(ctx, `
		INSERT INTO load_tests (id, session_id, test_name, url, method, total_requests, concurrency, status)
		VALUES ($1, $2, 'history-kept', 'https://example.com', 'GET', 5, 1, 'completed')
	`, testID, ownedRec.ID)
	if err != nil {
		t.Fatalf("insert test for expired session: %v", err)
	}
	_, _ = srv.store.db.ExecContext(ctx, `UPDATE anonymous_sessions SET expires_at = NOW() - interval '10 days' WHERE id = $1`, ownedRec.ID)

	if _, err := srv.store.CleanupExpiredSessions(ctx); err != nil {
		t.Fatalf("CleanupExpiredSessions: %v", err)
	}

	var emptyExists, ownedExists bool
	_ = srv.store.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM anonymous_sessions WHERE id = $1)`, emptyRec.ID).Scan(&emptyExists)
	_ = srv.store.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM anonymous_sessions WHERE id = $1)`, ownedRec.ID).Scan(&ownedExists)
	if emptyExists {
		t.Fatalf("expected stale empty session %s to be deleted", emptyRec.ID)
	}
	if !ownedExists {
		t.Fatalf("expected expired session %s with historical tests to be preserved", ownedRec.ID)
	}
}
