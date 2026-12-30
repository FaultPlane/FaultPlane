import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const mocks = vi.hoisted(() => ({
  requireApiUser: vi.fn(),
}));

vi.mock("@/lib/auth/requireAuth", () => ({
  requireApiUser: mocks.requireApiUser,
}));

import { GET, POST } from "./route";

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

    const res = await POST(
      new Request("http://localhost:3000/api/onboarding/license", {
        method: "POST",
        headers: { host: "localhost:3000", "content-type": "application/json" },
        body: JSON.stringify({
          action: "verify",
          payload: { signed_key_string: "FPLIC1.e30.c2ln", organization: "Acme", tenant_id: "t-1" },
        }),
      }),
    );
    expect(res.status).toBe(200);
    expect(fetchMock).toHaveBeenCalledWith(
      "http://127.0.0.1:8080/api/onboarding/license/verify",
      expect.objectContaining({ method: "POST" }),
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

  it("enforces authentication outside localhost development", async () => {
    mocks.requireApiUser.mockResolvedValue({
      authenticated: false,
      response: Response.json({ error: "Unauthorized" }, { status: 401 }),
    });

    const res = await GET(
      new Request("https://faultplane.vercel.app/api/onboarding/license", {
        headers: { host: "faultplane.vercel.app" },
      }),
    );
    expect(res.status).toBe(401);
  });
});
