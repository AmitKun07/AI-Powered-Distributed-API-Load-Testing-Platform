import test from "node:test";
import assert from "node:assert/strict";
import {
  ApiError,
  cancelTest,
  createBulkTest,
  createLoadTest,
  deleteTest,
  ensureAnonymousSession,
  listBulkTests,
  listTests,
  resetSessionClientStateForTests,
  resolveApiBaseUrl,
  subscribeSessionEvents,
  triggerAIAnalysis,
} from "./api.ts";

test("resolveApiBaseUrl trims trailing slashes and handles empty values", () => {
  assert.equal(resolveApiBaseUrl("http://localhost:8080/"), "http://localhost:8080");
  assert.equal(resolveApiBaseUrl("  https://api.example.com/// "), "https://api.example.com");
  assert.equal(resolveApiBaseUrl(""), "");
  assert.equal(resolveApiBaseUrl(undefined), "");
});

test("ensureAnonymousSession reuses valid session and deduplicates concurrent bootstrap", async () => {
  const originalFetch = globalThis.fetch;
  resetSessionClientStateForTests();
  try {
    let getCount = 0;
    let postCount = 0;
    globalThis.fetch = async (input: RequestInfo | URL, init?: RequestInit) => {
      assert.equal(init?.credentials, "include");
      const url = String(input);
      if (url.endsWith("/api/v1/session") && (!init?.method || init.method === "GET")) {
        getCount += 1;
        return new Response(
          JSON.stringify({ success: false, error: { code: "SESSION_MISSING", message: "missing" } }),
          { status: 401, headers: { "Content-Type": "application/json" } }
        );
      }
      if (url.endsWith("/api/v1/session/anonymous") && init?.method === "POST") {
        postCount += 1;
        return new Response(
          JSON.stringify({
            success: true,
            data: { sessionId: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", expiresAt: "2027-01-01T00:00:00Z" },
          }),
          { status: 201, headers: { "Content-Type": "application/json" } }
        );
      }
      return new Response("unexpected", { status: 500 });
    };

    const [s1, s2] = await Promise.all([ensureAnonymousSession(), ensureAnonymousSession()]);
    assert.equal(s1.sessionId, "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa");
    assert.equal(s2.sessionId, s1.sessionId);
    assert.equal(getCount, 1);
    assert.equal(postCount, 1);
  } finally {
    resetSessionClientStateForTests();
    globalThis.fetch = originalFetch;
  }
});

test("API client sends cookies, supports bulk/delete, and handles expired session recovery cleanly without looping", async () => {
  const originalFetch = globalThis.fetch;
  resetSessionClientStateForTests();
  try {
    const notices: string[] = [];
    const unsub = subscribeSessionEvents((msg) => {
      if (msg) notices.push(msg);
    });

    let listAttempt = 0;
    globalThis.fetch = async (input: RequestInfo | URL, init?: RequestInit) => {
      assert.equal(init?.credentials, "include");
      const url = String(input);

      if (url.endsWith("/api/v1/session/anonymous") && init?.method === "POST") {
        return new Response(
          JSON.stringify({
            success: true,
            data: { sessionId: "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb", expiresAt: "2027-01-01T00:00:00Z" },
          }),
          { status: 201, headers: { "Content-Type": "application/json" } }
        );
      }
      if (url.includes("/api/v1/tests?") || url.endsWith("/api/v1/tests")) {
        if (init?.method === "POST") {
          return new Response(
            JSON.stringify({
              test_id: "11111111-1111-4111-8111-111111111111",
              status: "queued",
              message: "Load test queued",
              created_at: "2026-01-01T00:00:00Z",
            }),
            { status: 202, headers: { "Content-Type": "application/json" } }
          );
        }
        listAttempt += 1;
        if (listAttempt === 1) {
          return new Response(
            JSON.stringify({ success: false, error: { code: "SESSION_EXPIRED", message: "Expired" } }),
            { status: 401, headers: { "Content-Type": "application/json" } }
          );
        }
        return new Response(
          JSON.stringify({ items: [], total: 0, page: 1, limit: 15, total_pages: 1 }),
          { status: 200, headers: { "Content-Type": "application/json" } }
        );
      }
      if (url.endsWith("/api/v1/tests/11111111-1111-4111-8111-111111111111") && init?.method === "DELETE") {
        return new Response(JSON.stringify({ deleted: true, test_id: "11111111-1111-4111-8111-111111111111" }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.endsWith("/api/v1/bulk-tests") && init?.method === "POST") {
        return new Response(
          JSON.stringify({
            bulk_test_id: "22222222-2222-4222-8222-222222222222",
            name: "Suite",
            status: "queued",
            total_items: 1,
            test_ids: ["11111111-1111-4111-8111-111111111111"],
            created_at: "2026-01-01T00:00:00Z",
          }),
          { status: 202, headers: { "Content-Type": "application/json" } }
        );
      }
      if (url.includes("/api/v1/bulk-tests")) {
        return new Response(
          JSON.stringify({ items: [], total: 0, page: 1, limit: 15, total_pages: 1 }),
          { status: 200, headers: { "Content-Type": "application/json" } }
        );
      }
      if (url.endsWith("/cancel") && init?.method === "POST") {
        return new Response(
          JSON.stringify({ test_id: "11111111-1111-4111-8111-111111111111", status: "cancelled", cancelled: true }),
          { status: 200, headers: { "Content-Type": "application/json" } }
        );
      }
      return new Response(JSON.stringify({ error: "Gemini quota exceeded" }), {
        status: 502,
        headers: { "Content-Type": "application/json" },
      });
    };

    const listed = await listTests({ search: "example", status: "completed", page: 1, limit: 15 });
    assert.equal(listed.total, 0);
    assert.equal(listAttempt, 2);
    assert.equal(notices.length, 1);

    const created = await createLoadTest({
      url: "https://example.com",
      method: "GET",
      requests: 10,
      concurrency: 2,
    });
    assert.equal(created.test_id, "11111111-1111-4111-8111-111111111111");

    const bulk = await createBulkTest({
      name: "Suite",
      tests: [{ url: "https://example.com", method: "GET", requests: 10, concurrency: 2 }],
    });
    assert.equal(bulk.bulk_test_id, "22222222-2222-4222-8222-222222222222");

    const bulkList = await listBulkTests();
    assert.equal(bulkList.total, 0);

    const cancelled = await cancelTest("11111111-1111-4111-8111-111111111111");
    assert.equal(cancelled.cancelled, true);

    const deleted = await deleteTest("11111111-1111-4111-8111-111111111111");
    assert.equal(deleted.deleted, true);

    await assert.rejects(
      () => triggerAIAnalysis("11111111-1111-4111-8111-111111111111"),
      (err: unknown) => err instanceof ApiError && err.status === 502 && err.message === "Gemini quota exceeded"
    );

    unsub();
  } finally {
    resetSessionClientStateForTests();
    globalThis.fetch = originalFetch;
  }
});

test("API client handles network disconnection, invalid JSON, and backend outage without loops", async () => {
  const originalFetch = globalThis.fetch;
  resetSessionClientStateForTests();
  try {
    globalThis.fetch = async () => {
      throw new TypeError("Failed to fetch");
    };
    await assert.rejects(
      () => listTests(),
      (err: unknown) => err instanceof ApiError && err.status === 0 && /Network error/i.test(err.message)
    );

    // Persistent 401 should attempt recovery once and then throw instead of looping forever.
    let calls = 0;
    globalThis.fetch = async () => {
      calls += 1;
      return new Response(
        JSON.stringify({ success: false, error: { code: "SESSION_INVALID", message: "Invalid" } }),
        { status: 401, headers: { "Content-Type": "application/json" } }
      );
    };
    await assert.rejects(
      () => listTests(),
      (err: unknown) => err instanceof ApiError && err.status === 401
    );
    assert.equal(calls, 2);

    globalThis.fetch = async () =>
      new Response("<html>not json</html>", { status: 200, headers: { "Content-Type": "text/html" } });
    await assert.rejects(
      () => listTests(),
      (err: unknown) => err instanceof ApiError && /invalid JSON/i.test(err.message)
    );
  } finally {
    resetSessionClientStateForTests();
    globalThis.fetch = originalFetch;
  }
});
