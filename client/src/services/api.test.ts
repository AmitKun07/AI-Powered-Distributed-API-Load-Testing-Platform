import test from "node:test";
import assert from "node:assert/strict";
import { ApiError, cancelTest, createLoadTest, listTests, resolveApiBaseUrl, triggerAIAnalysis } from "./api.ts";

test("resolveApiBaseUrl trims trailing slashes and handles empty values", () => {
  assert.equal(resolveApiBaseUrl("http://localhost:8080/"), "http://localhost:8080");
  assert.equal(resolveApiBaseUrl("  https://api.example.com/// "), "https://api.example.com");
  assert.equal(resolveApiBaseUrl(""), "");
  assert.equal(resolveApiBaseUrl(undefined), "");
});

test("API client handles success and error responses properly", async () => {
  const originalFetch = globalThis.fetch;
  try {
    globalThis.fetch = async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url.endsWith("/api/v1/tests") && init?.method === "POST") {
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
      if (url.includes("/api/v1/tests?")) {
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

    const created = await createLoadTest({
      url: "https://example.com",
      method: "GET",
      requests: 10,
      concurrency: 2,
    });
    assert.equal(created.test_id, "11111111-1111-4111-8111-111111111111");
    assert.equal(created.status, "queued");

    const listed = await listTests({ search: "example", status: "completed", page: 1, limit: 15 });
    assert.equal(listed.total, 0);

    const cancelled = await cancelTest("11111111-1111-4111-8111-111111111111");
    assert.equal(cancelled.cancelled, true);

    await assert.rejects(
      () => triggerAIAnalysis("11111111-1111-4111-8111-111111111111"),
      (err: unknown) => err instanceof ApiError && err.status === 502 && err.message === "Gemini quota exceeded"
    );
  } finally {
    globalThis.fetch = originalFetch;
  }
});

test("API client handles network disconnection and invalid JSON safely", async () => {
  const originalFetch = globalThis.fetch;
  try {
    globalThis.fetch = async () => {
      throw new TypeError("Failed to fetch");
    };
    await assert.rejects(
      () => listTests(),
      (err: unknown) => err instanceof ApiError && err.status === 0 && /Network error/i.test(err.message)
    );

    globalThis.fetch = async () =>
      new Response("<html>not json</html>", { status: 200, headers: { "Content-Type": "text/html" } });
    await assert.rejects(
      () => listTests(),
      (err: unknown) => err instanceof ApiError && /invalid JSON/i.test(err.message)
    );
  } finally {
    globalThis.fetch = originalFetch;
  }
});
