// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import MeteredBillingLedgerView from "./MeteredBillingLedger";
import type { MeteredBillingLedger } from "@/lib/billingTypes";

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });

const SAMPLE_LEDGER: MeteredBillingLedger = {
  ledger_id: "FP-BILL-20261225",
  generated_at: "2026-12-25T11:15:00.000Z",
  data_source: "Layer 4 Sub-Kernel Atomic CAS Wire Counters",
  hardware: {
    active_track: "Sovereign Fallback (Pure Go Lifecycle Loop)",
    has_avx512: false,
  },
  wire_metrics: {
    ingested_bytes: 32_768,
    egress_bytes: 98_304,
    wire_packets: 64,
    inference_loops: 30_000,
    failure_masked_loops: 25_000,
    tool_call_hops: 75_000,
    cas_pointer_swaps: 14,
    cas_retries: 0,
    average_bytes_per_hop: 1.75,
  },
  cost_summary: {
    rate_usd_per_thousand_loops: 0.001,
    cost_per_million_loops_usd: 1.0,
    total_failure_masked_loops: 25_000,
    gross_metered_usd: 0.025,
    free_included_loops: 10_000,
    billable_loops: 15_000,
    net_billable_usd: 0.015,
    currency: "USD",
    zero_heap_hot_path: true,
  },
  quota: {
    plan_tier: "Shield™ Pro Metered",
    quota_limit_loops: 1_000_000,
    used_loops: 25_000,
    remaining_loops: 975_000,
    utilization_percent: 2.5,
    hard_cap_enabled: false,
    exceeded: false,
    status: "WITHIN_QUOTA",
  },
  license: {
    verified: true,
    status: "ACTIVE_VERIFIED",
    license_id: "LIC-ENT-01",
    tenant_id: "org-finance-prod",
    organization: "Finance AI",
    plan_tier: "Shield™ Pro Metered",
    quota_loops: 1_000_000,
    crypto_engine: "Ed25519 (pkg/crypto.HardwareCryptoEngine)",
    hardware_fingerprint: "abcdef0123456789abcdef0123456789",
    verified_packets: 1,
    message: "Ed25519 license verified cleanly.",
  },
  stripe: {
    webhook_secret_configured: true,
    verification_scheme: "HMAC-SHA256 (Stripe-Signature t/v1)",
    elements_mode: "hmac_verified_ready",
    customer_id: "cus_finance01",
    payment_method_status: "elements_attached_verified",
    subscription_status: "metered_active",
    verified_webhooks_count: 2,
    last_settled_amount_usd: 49.0,
    recent_webhooks: [],
    next_meter_event: {
      event_name: "faultplane_failure_masked_loops",
      identifier: "fp_meter_1_15000",
      timestamp: 1766640000,
      payload: { stripe_customer_id: "cus_finance01", value: "15000" },
    },
  },
  aggregate_frame: {
    sequence: 14,
    ingested_bytes: 32_768,
    egress_bytes: 98_304,
    wire_packets: 64,
    inference_loops: 30_000,
    failure_masked_loops: 25_000,
    tool_call_hops: 75_000,
    observed_at: "2026-12-25T11:15:00.000Z",
  },
  tenants: [
    {
      tenant_id: "org-finance-prod",
      ingested_bytes: 32_768,
      egress_bytes: 98_304,
      wire_packets: 64,
      inference_loops: 30_000,
      failure_masked_loops: 25_000,
      tool_call_hops: 75_000,
      gross_metered_usd: 0.025,
    },
    {
      tenant_id: "org-health-ai",
      ingested_bytes: 1024,
      egress_bytes: 2048,
      wire_packets: 2,
      inference_loops: 500,
      failure_masked_loops: 0,
      tool_call_hops: 500,
      gross_metered_usd: 0,
    },
  ],
  ledger_digest_sha256: "a".repeat(64),
};

let container: HTMLDivElement;
let root: Root;

beforeEach(() => {
  container = document.createElement("div");
  document.body.appendChild(container);
  root = createRoot(container);
});

afterEach(() => {
  vi.useRealTimers();
  act(() => root.unmount());
  container.remove();
  vi.unstubAllGlobals();
});

describe("MeteredBillingLedgerView", () => {
  it("renders live Layer 4 metered telemetry, Stripe readiness, Ed25519 license state, and filters tenants", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(Response.json({ connected: true, ledger: SAMPLE_LEDGER })),
    );

    await act(async () => {
      root.render(<MeteredBillingLedgerView />);
      await Promise.resolve();
    });

    expect(container.textContent).toContain("Go Daemon Connected");
    expect(container.textContent).toContain("25,000");
    expect(container.textContent).toContain("$0.025000");
    expect(container.textContent).toContain("HMAC-SHA256 READY");
    expect(container.textContent).toContain("ACTIVE_VERIFIED");
    expect(container.textContent).toContain("org-finance-prod");
    expect(container.textContent).toContain("org-health-ai");

    const filterInput = container.querySelector<HTMLInputElement>('input[aria-label="Filter tenant ledger"]');
    expect(filterInput).not.toBeNull();
    const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")?.set;
    await act(async () => {
      setter?.call(filterInput, "finance");
      filterInput?.dispatchEvent(new Event("input", { bubbles: true }));
    });

    expect(container.textContent).toContain("org-finance-prod");
    expect(container.textContent).not.toContain("org-health-ai");
  });

  it("renders an honest disconnected notice without fake revenue when daemon is offline", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(
        Response.json({ connected: false, ledger: null, error: "Could not reach local daemon." }),
      ),
    );

    await act(async () => {
      root.render(<MeteredBillingLedgerView />);
      await Promise.resolve();
    });

    expect(container.textContent).toContain("Daemon Offline");
    expect(container.textContent).toContain("Live daemon counters unavailable");
    expect(container.textContent).toContain("Zero fabricated billing revenue is displayed.");
  });

  it("preserves dirty quota edits across 4s polls, clamps aria-valuenow, and omits client public_key_hex", async () => {
    vi.useFakeTimers();
    const overQuotaLedger: MeteredBillingLedger = {
      ...SAMPLE_LEDGER,
      quota: {
        ...SAMPLE_LEDGER.quota,
        quota_limit_loops: 10_000,
        used_loops: 25_000,
        exceeded: true,
        status: "OVERAGE_SOFT_WARN",
      },
      license: {
        ...SAMPLE_LEDGER.license,
        issuer_key_configured: true,
        pinned_public_key_hash: "a1b2c3d4e5f60708",
      },
    };
    const fetchMock = vi.fn().mockResolvedValue(Response.json({ connected: true, ledger: overQuotaLedger }));
    vi.stubGlobal("fetch", fetchMock);

    await act(async () => {
      root.render(<MeteredBillingLedgerView />);
      await Promise.resolve();
    });

    // Progressbar clamps aria-valuenow <= aria-valuemax when over soft quota
    const progressbar = container.querySelector<HTMLElement>('[role="progressbar"]');
    expect(progressbar?.getAttribute("aria-valuemax")).toBe("10000");
    expect(progressbar?.getAttribute("aria-valuenow")).toBe("10000");

    // Edit quota input (dirty form state must survive 4s poll)
    const quotaInput = container.querySelector<HTMLInputElement>("#fp-quota-limit");
    expect(quotaInput?.value).toBe("10000");
    const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")?.set;
    await act(async () => {
      setter?.call(quotaInput, "4200000");
      quotaInput?.dispatchEvent(new Event("input", { bubbles: true }));
    });
    expect(quotaInput?.value).toBe("4200000");

    await act(async () => {
      await vi.advanceTimersByTimeAsync(4100);
    });
    expect(quotaInput?.value).toBe("4200000");

    // Open license verifier form -> accessible labels exist, public_key_hex field is gone
    const licenseToggle = Array.from(container.querySelectorAll("button")).find((btn) =>
      btn.textContent?.includes("Verify Signed Ed25519 License"),
    );
    await act(async () => {
      licenseToggle?.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    expect(container.querySelector("#fp-lic-id")).not.toBeNull();
    expect(container.querySelector('label[for="fp-lic-sig"]')).not.toBeNull();
    expect(container.textContent).toContain("FAULTPLANE_LICENSE_PUBLIC_KEY");
    expect(container.querySelector('input[placeholder*="Public Key"]')).toBeNull();

    vi.useRealTimers();
  });
});
