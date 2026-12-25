import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const mocks = vi.hoisted(() => ({
  requireApiUser: vi.fn(),
}));

vi.mock("@/lib/auth/requireAuth", () => ({
  requireApiUser: mocks.requireApiUser,
}));

import { GET } from "./route";

describe("billing ledger BFF route", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.stubEnv("NODE_ENV", "development");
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

  it("enforces authentication outside localhost development", async () => {
    mocks.requireApiUser.mockResolvedValue({
      authenticated: false,
      response: Response.json({ error: "Unauthorized" }, { status: 401 }),
    });

    const res = await GET(new Request("https://faultplane.vercel.app/api/billing/ledger", {
      headers: { host: "faultplane.vercel.app" },
    }));

    expect(res.status).toBe(401);
  });

  it("reports offline cleanly when remote daemon URL is unset for authenticated user", async () => {
    mocks.requireApiUser.mockResolvedValue({ authenticated: true, user: { id: "user-1" } });

    const res = await GET(new Request("https://faultplane.vercel.app/api/billing/ledger", {
      headers: { host: "faultplane.vercel.app" },
    }));

    expect(res.status).toBe(200);
    await expect(res.json()).resolves.toMatchObject({ connected: false, ledger: null });
  });
});
