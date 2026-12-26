import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const mocks = vi.hoisted(() => ({
  requireApiUser: vi.fn(),
}));

vi.mock("@/lib/auth/requireAuth", () => ({
  requireApiUser: mocks.requireApiUser,
}));

import { GET } from "./route";
import { POST as postAction } from "../action/route";
import { POST as postStripe } from "../stripe/route";

describe("billing BFF routes", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.stubEnv("NODE_ENV", "development");
    vi.stubEnv("FAULTPLANE_DAEMON_URL", "");
  });

  afterEach(() => {
    vi.unstubAllEnvs();
    vi.unstubAllGlobals();
  });

  it("returns live Go daemon billing ledger on localhost in development", async () => {
    const sampleLedger = {
      ledger_id: "FP-BILL-1",
      wire_metrics: { failure_masked_loops: 12000, ingested_bytes: 4096 },
      cost_summary: { gross_metered_usd: 0.012 },
    };
    const fetchMock = vi.fn().mockResolvedValue(Response.json(sampleLedger));
    vi.stubGlobal("fetch", fetchMock);

    const res = await GET(new Request("http://localhost:3000/api/billing/ledger", {
      headers: { host: "localhost:3000" },
    }));

    expect(res.status).toBe(200);
    expect(fetchMock).toHaveBeenCalledWith(
      "http://127.0.0.1:8080/api/billing/ledger",
      expect.objectContaining({ cache: "no-store" }),
    );
    await expect(res.json()).resolves.toEqual({ connected: true, ledger: sampleLedger });
  });

  it("passes through CSV ledger export when format=csv", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(new Response("section,id_or_tenant\nSUMMARY,FP-BILL-1\n", { status: 200 })),
    );

    const res = await GET(new Request("http://localhost:3000/api/billing/ledger?format=csv", {
      headers: { host: "localhost:3000" },
    }));

    expect(res.status).toBe(200);
    expect(res.headers.get("content-type")).toContain("text/csv");
    await expect(res.text()).resolves.toContain("SUMMARY,FP-BILL-1");
  });

  it("enforces authentication when Supabase auth is configured or proxy headers spoof localhost", async () => {
    mocks.requireApiUser.mockResolvedValue({
      authenticated: false,
      response: Response.json({ error: "Unauthorized" }, { status: 401 }),
    });

    const remoteRes = await GET(new Request("https://faultplane.vercel.app/api/billing/ledger", {
      headers: { host: "faultplane.vercel.app" },
    }));
    expect(remoteRes.status).toBe(401);

    const forwardedSpoofRes = await GET(new Request("http://localhost:3000/api/billing/ledger", {
      headers: { host: "localhost:3000", "x-forwarded-for": "203.0.113.99" },
    }));
    expect(forwardedSpoofRes.status).toBe(401);

    vi.stubEnv("NEXT_PUBLIC_SUPABASE_URL", "https://example.supabase.co");
    vi.stubEnv("NEXT_PUBLIC_SUPABASE_ANON_KEY", "anon-key-test");
    vi.stubEnv("AUTH_COOKIE_ENCRYPTION_KEY", "a".repeat(64));

    const devConfiguredAuthRes = await GET(new Request("http://localhost:3000/api/billing/ledger", {
      headers: { host: "localhost:3000" },
    }));
    expect(devConfiguredAuthRes.status).toBe(401);
  });

  it("reports offline cleanly when remote daemon URL is unset for authenticated user", async () => {
    mocks.requireApiUser.mockResolvedValue({ authenticated: true, user: { id: "user-1" } });

    const res = await GET(new Request("https://faultplane.vercel.app/api/billing/ledger", {
      headers: { host: "faultplane.vercel.app" },
    }));

    expect(res.status).toBe(200);
    await expect(res.json()).resolves.toMatchObject({ connected: false, ledger: null });
  });

  it("rejects missing quota payload and oversized bodies in billing action and stripe bridges", async () => {
    const missingQuota = await postAction(new Request("http://localhost:3000/api/billing/action", {
      method: "POST",
      headers: { host: "localhost:3000", "content-type": "application/json" },
      body: JSON.stringify({ action: "quota" }),
    }));
    expect(missingQuota.status).toBe(400);

    const oversizedAction = await postAction(new Request("http://localhost:3000/api/billing/action", {
      method: "POST",
      headers: { host: "localhost:3000", "content-type": "application/json" },
      body: "x".repeat(70 * 1024),
    }));
    expect(oversizedAction.status).toBe(413);

    const oversizedStripe = await postStripe(new Request("http://localhost:3000/api/billing/stripe", {
      method: "POST",
      headers: { host: "localhost:3000", "content-type": "application/json" },
      body: "y".repeat(1024 * 1024 + 32),
    }));
    expect(oversizedStripe.status).toBe(413);
  });
});
