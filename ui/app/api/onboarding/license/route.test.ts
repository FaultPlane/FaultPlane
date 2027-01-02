import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const mocks = vi.hoisted(() => ({
  requireApiUser: vi.fn(),
}));

vi.mock("@/lib/auth/requireAuth", () => ({
  requireApiUser: mocks.requireApiUser,
}));

import { GET, POST } from "./route";

function makeUser(overrides: Record<string, unknown> = {}) {
  return {
    id: "user-123",
    email: "engineer@example.com",
    app_metadata: {},
    user_metadata: {},
    aud: "authenticated",
    created_at: "2026-01-01T00:00:00Z",
    ...overrides,
  };
}

describe("onboarding Ed25519 license BFF route", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.stubEnv("NODE_ENV", "development");
    vi.stubEnv("FAULTPLANE_DAEMON_URL", "");
  });

  afterEach(() => {
    vi.unstubAllEnvs();
    vi.unstubAllGlobals();
  });

  it("fetches onboarding license & hook lock state on localhost", async () => {
    const sampleSnapshot = {
      license: { verified: false, status: "UNPROVISIONED_FREE_CORE", issuer_key_configured: true },
      data_plane: { deployment_locked: true, hooks_initialized: false, hooks: [] },
      observed_at: "2026-12-30T15:00:00Z",
    };
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(Response.json(sampleSnapshot)));

    const res = await GET(
      new Request("http://localhost:3000/api/onboarding/license", {
        headers: { host: "localhost:3000" },
      }),
    );

    expect(res.status).toBe(200);
    await expect(res.json()).resolves.toEqual({ connected: true, snapshot: sampleSnapshot });
  });

  it("forwards verify and initialize_hooks payloads cleanly and rejects unsupported/oversized requests", async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      Response.json({
        license: { verified: true, status: "ACTIVE_VERIFIED" },
        data_plane: { deployment_locked: false, hooks_initialized: true, hooks: [] },
      }),
    );
    vi.stubGlobal("fetch", fetchMock);

    const verifyPayload = {
      signed_key_string: "FPLIC1.e30.c2ln",
      organization: "Acme",
      tenant_id: "t-1",
    };
    const res = await POST(
      new Request("http://localhost:3000/api/onboarding/license", {
        method: "POST",
        headers: { host: "localhost:3000", "content-type": "application/json" },
        body: JSON.stringify({
          action: "verify",
          payload: verifyPayload,
        }),
      }),
    );
    expect(res.status).toBe(200);
    expect(fetchMock).toHaveBeenCalledWith(
      "http://127.0.0.1:8080/api/onboarding/license/verify",
      expect.objectContaining({
        method: "POST",
        body: JSON.stringify(verifyPayload),
      }),
    );

    const initRes = await POST(
      new Request("http://localhost:3000/api/onboarding/license", {
        method: "POST",
        headers: { host: "localhost:3000", "content-type": "application/json" },
        body: JSON.stringify({ action: "initialize_hooks", payload: {} }),
      }),
    );
    expect(initRes.status).toBe(200);
    expect(fetchMock).toHaveBeenCalledWith(
      "http://127.0.0.1:8080/api/onboarding/hooks/initialize",
      expect.objectContaining({
        method: "POST",
        body: JSON.stringify({}),
      }),
    );

    const badAction = await POST(
      new Request("http://localhost:3000/api/onboarding/license", {
        method: "POST",
        headers: { host: "localhost:3000", "content-type": "application/json" },
        body: JSON.stringify({ action: "bypass_locks" }),
      }),
    );
    expect(badAction.status).toBe(400);

    const oversized = await POST(
      new Request("http://localhost:3000/api/onboarding/license", {
        method: "POST",
        headers: { host: "localhost:3000", "content-type": "application/json" },
        body: "a".repeat(70 * 1024),
      }),
    );
    expect(oversized.status).toBe(413);
  });

  it("returns 504 timeout cleanly when daemon aborts during async verification", async () => {
    const abortErr = new DOMException("The operation was aborted", "AbortError");
    vi.stubGlobal("fetch", vi.fn().mockRejectedValue(abortErr));

    const res = await POST(
      new Request("http://localhost:3000/api/onboarding/license", {
        method: "POST",
        headers: { host: "localhost:3000", "content-type": "application/json" },
        body: JSON.stringify({ action: "initialize_hooks", payload: {} }),
      }),
    );

    expect(res.status).toBe(504);
    await expect(res.json()).resolves.toMatchObject({
      error: expect.stringContaining("timed out"),
    });
  });

  it("enforces authentication outside localhost and rejects spoofed loopback origins or empty forwarding headers", async () => {
    mocks.requireApiUser.mockResolvedValue({
      authenticated: false,
      response: Response.json({ error: "Unauthorized" }, { status: 401 }),
    });

    const remoteRes = await GET(
      new Request("https://faultplane.vercel.app/api/onboarding/license", {
        headers: { host: "faultplane.vercel.app" },
      }),
    );
    expect(remoteRes.status).toBe(401);

    const wildcardOriginRes = await POST(
      new Request("http://localhost:3000/api/onboarding/license", {
        method: "POST",
        headers: {
          host: "localhost:3000",
          origin: "http://0.0.0.0:3000",
          "content-type": "application/json",
        },
        body: JSON.stringify({ action: "initialize_hooks", payload: {} }),
      }),
    );
    expect(wildcardOriginRes.status).toBe(401);

    const emptyForwardingRes = await POST(
      new Request("http://localhost:3000/api/onboarding/license", {
        method: "POST",
        headers: {
          host: "localhost:3000",
          "x-forwarded-for": "",
          "content-type": "application/json",
        },
        body: JSON.stringify({ action: "initialize_hooks", payload: {} }),
      }),
    );
    expect(emptyForwardingRes.status).toBe(401);
  });

  it("requires admin or operator authorization for revoke and rejects non-object revoke payloads", async () => {
    vi.stubEnv("FAULTPLANE_DAEMON_URL", "https://daemon.faultplane.internal");
    vi.stubEnv("FAULTPLANE_BILLING_ADMIN_TOKEN", "shared-secret");

    // Non-object revoke payload is rejected with 400 (never coerced into {})
    const malformedRevoke = await POST(
      new Request("http://localhost:3000/api/onboarding/license", {
        method: "POST",
        headers: {
          host: "localhost:3000",
          origin: "http://localhost:3000",
          "content-type": "application/json",
        },
        body: JSON.stringify({ action: "revoke", payload: null }),
      }),
    );
    expect(malformedRevoke.status).toBe(400);

    // Cookie-authenticated operator without same-origin Origin/Referer fails CSRF check (403)
    mocks.requireApiUser.mockResolvedValueOnce({
      authenticated: true,
      user: makeUser({ app_metadata: { role: "operator" } }),
    });
    const fetchMock = vi.fn().mockResolvedValue(
      Response.json({
        license: { verified: false, status: "REVOKED" },
        data_plane: { deployment_locked: true, hooks_initialized: false, hooks: [] },
      }),
    );
    vi.stubGlobal("fetch", fetchMock);

    const missingOriginRevoke = await POST(
      new Request("https://faultplane.vercel.app/api/onboarding/license", {
        method: "POST",
        headers: { host: "faultplane.vercel.app", "content-type": "application/json" },
        body: JSON.stringify({ action: "revoke", payload: { license_id: "LIC-1" } }),
      }),
    );
    expect(missingOriginRevoke.status).toBe(403);
    expect(fetchMock).not.toHaveBeenCalled();

    // Cross-site Origin fails CSRF check even for an operator cookie session
    mocks.requireApiUser.mockResolvedValueOnce({
      authenticated: true,
      user: makeUser({ app_metadata: { role: "operator" } }),
    });
    const crossSiteRevoke = await POST(
      new Request("https://faultplane.vercel.app/api/onboarding/license", {
        method: "POST",
        headers: {
          host: "faultplane.vercel.app",
          origin: "https://evil.example",
          "sec-fetch-site": "cross-site",
          "content-type": "application/json",
        },
        body: JSON.stringify({ action: "revoke", payload: { license_id: "LIC-1" } }),
      }),
    );
    expect(crossSiteRevoke.status).toBe(403);
    expect(fetchMock).not.toHaveBeenCalled();

    // Authenticated non-admin Supabase user gets 403 Forbidden (even if user_metadata claims admin)
    mocks.requireApiUser.mockResolvedValueOnce({
      authenticated: true,
      user: makeUser({ user_metadata: { role: "admin" }, app_metadata: { role: "member" } }),
    });
    const forbiddenRevoke = await POST(
      new Request("https://faultplane.vercel.app/api/onboarding/license", {
        method: "POST",
        headers: {
          host: "faultplane.vercel.app",
          origin: "https://faultplane.vercel.app",
          "sec-fetch-site": "same-origin",
          "content-type": "application/json",
        },
        body: JSON.stringify({ action: "revoke", payload: { license_id: "LIC-1", reason: "test" } }),
      }),
    );
    expect(forbiddenRevoke.status).toBe(403);
    expect(fetchMock).not.toHaveBeenCalled();

    // Server-controlled app_metadata operator role with matching same-origin Origin succeeds
    mocks.requireApiUser.mockResolvedValueOnce({
      authenticated: true,
      user: makeUser({ app_metadata: { role: "operator" } }),
    });
    const allowedRevoke = await POST(
      new Request("https://faultplane.vercel.app/api/onboarding/license", {
        method: "POST",
        headers: {
          host: "faultplane.vercel.app",
          origin: "https://faultplane.vercel.app",
          "sec-fetch-site": "same-origin",
          "content-type": "application/json",
        },
        body: JSON.stringify({ action: "revoke", payload: { license_id: "LIC-1", reason: "rotation" } }),
      }),
    );
    expect(allowedRevoke.status).toBe(200);
    expect(fetchMock).toHaveBeenCalledWith(
      "https://daemon.faultplane.internal/api/onboarding/license/revoke",
      expect.objectContaining({
        method: "POST",
        body: JSON.stringify({ license_id: "LIC-1", reason: "rotation" }),
      }),
    );
  });
});
