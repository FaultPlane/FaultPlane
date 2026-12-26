"use client";

import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent } from "react";
import {
  Activity,
  CheckCircle2,
  CreditCard,
  Download,
  FileJson,
  KeyRound,
  Lock,
  RefreshCw,
  Search,
  ShieldAlert,
  ShieldCheck,
  SlidersHorizontal,
  Webhook,
  Zap,
} from "lucide-react";
import {
  calculateMeteredCostUSD,
  FREE_INCLUDED_LOOPS,
  METERED_RATE_USD_PER_1K_LOOPS,
  type BillingBridgeResponse,
  type MeteredBillingLedger,
} from "@/lib/billingTypes";

function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  const idx = Math.min(units.length - 1, Math.floor(Math.log(bytes) / Math.log(1024)));
  const scaled = bytes / 1024 ** idx;
  return `${scaled >= 100 || idx === 0 ? scaled.toFixed(0) : scaled.toFixed(2)} ${units[idx]}`;
}

function formatUSD(amount: number, decimals = 6): string {
  if (!Number.isFinite(amount)) return "$0.000000";
  return `$${amount.toFixed(decimals)}`;
}

function triggerDownload(filename: string, mimeType: string, content: string) {
  const blob = new Blob([content], { type: mimeType });
  const url = URL.createObjectURL(blob);
  const anchor = document.createElement("a");
  anchor.href = url;
  anchor.download = filename;
  document.body.appendChild(anchor);
  anchor.click();
  anchor.remove();
  URL.revokeObjectURL(url);
}

export default function MeteredBillingLedgerView() {
  const [bridge, setBridge] = useState<BillingBridgeResponse | null>(null);
  const [refreshing, setRefreshing] = useState(false);
  const [tenantFilter, setTenantFilter] = useState("");
  const [actionNotice, setActionNotice] = useState<{ kind: "ok" | "error"; text: string } | null>(null);

  // Quota form state synced only when operator opens/edits or explicitly initializes
  const [quotaInput, setQuotaInput] = useState("1000000");
  const [hardCapInput, setHardCapInput] = useState(false);
  const quotaFormDirtyRef = useRef(false);
  const [savingQuota, setSavingQuota] = useState(false);
  const [ingestingBurst, setIngestingBurst] = useState(false);

  // Interactive consumption estimator ($0.001 / 1,000 failure-masked loops)
  const [plannedLoops, setPlannedLoops] = useState(250_000);

  // Ed25519 License verifier state
  const [showLicenseVerifier, setShowLicenseVerifier] = useState(false);
  const [licID, setLicID] = useState("");
  const [licTenant, setLicTenant] = useState("");
  const [licOrg, setLicOrg] = useState("");
  const [licQuota, setLicQuota] = useState("5000000");
  const [licExpires, setLicExpires] = useState("2027-12-31T23:59:59Z");
  const [licSig, setLicSig] = useState("");
  const [verifyingLicense, setVerifyingLicense] = useState(false);

  // Stripe Webhook verification tester state
  const [showStripeForm, setShowStripeForm] = useState(false);
  const [stripePayloadText, setStripePayloadText] = useState(
    '{\n  "id": "evt_test_1",\n  "type": "payment_intent.succeeded",\n  "livemode": false,\n  "data": {\n    "object": {\n      "id": "pi_test_1",\n      "customer": "cus_enterprise_01",\n      "amount_received": 2500,\n      "currency": "usd",\n      "status": "succeeded"\n    }\n  }\n}',
  );
  const [stripeSigHeader, setStripeSigHeader] = useState("");
  const [sendingWebhook, setSendingWebhook] = useState(false);

  const fetchLedger = useCallback(async (signal?: AbortSignal): Promise<BillingBridgeResponse> => {
    const res = await fetch("/api/billing/ledger", {
      cache: "no-store",
      credentials: "same-origin",
      signal,
    });
    if (!res.ok) {
      return {
        connected: false,
        ledger: null,
        error: `Billing bridge returned HTTP ${res.status}.`,
      };
    }
    return (await res.json()) as BillingBridgeResponse;
  }, []);

  useEffect(() => {
    let active = true;
    const controller = new AbortController();

    async function poll() {
      try {
        const next = await fetchLedger(controller.signal);
        if (!active) return;
        setBridge(next);
        if (next.connected && !quotaFormDirtyRef.current) {
          setQuotaInput(String(next.ledger.quota.quota_limit_loops));
          setHardCapInput(next.ledger.quota.hard_cap_enabled);
        }
      } catch (err) {
        if (!active || (err instanceof Error && err.name === "AbortError")) return;
        setBridge({
          connected: false,
          ledger: null,
          error: err instanceof Error ? err.message : "Could not load billing ledger.",
        });
      }
    }

    void poll();
    const timer = window.setInterval(() => void poll(), 4000);
    return () => {
      active = false;
      controller.abort();
      window.clearInterval(timer);
    };
  }, [fetchLedger]);

  const handleManualSync = async () => {
    setRefreshing(true);
    try {
      const next = await fetchLedger();
      setBridge(next);
      if (next.connected) {
        quotaFormDirtyRef.current = false;
        setQuotaInput(String(next.ledger.quota.quota_limit_loops));
        setHardCapInput(next.ledger.quota.hard_cap_enabled);
        setActionNotice({ kind: "ok", text: "Synchronized Layer 4 CAS counters from Go daemon." });
      }
    } catch (err) {
      setActionNotice({
        kind: "error",
        text: err instanceof Error ? err.message : "Failed to refresh ledger.",
      });
    } finally {
      setRefreshing(false);
    }
  };

  const ledger: MeteredBillingLedger | null = bridge?.connected ? bridge.ledger : null;
  const connected = Boolean(bridge?.connected && ledger);

  const filteredTenants = useMemo(() => {
    if (!ledger) return [];
    const q = tenantFilter.trim().toLowerCase();
    if (!q) return ledger.tenants;
    return ledger.tenants.filter((t) => t.tenant_id.toLowerCase().includes(q));
  }, [ledger, tenantFilter]);

  const estimator = useMemo(
    () =>
      calculateMeteredCostUSD(
        plannedLoops,
        ledger?.cost_summary.rate_usd_per_thousand_loops ?? METERED_RATE_USD_PER_1K_LOOPS,
        ledger?.cost_summary.free_included_loops ?? FREE_INCLUDED_LOOPS,
      ),
    [plannedLoops, ledger],
  );

  const handleUpdateQuota = async (event: FormEvent) => {
    event.preventDefault();
    const parsedQuota = Number(quotaInput);
    if (!Number.isInteger(parsedQuota) || parsedQuota < 0 || parsedQuota > 1_000_000_000) {
      setActionNotice({ kind: "error", text: "Enter a valid non-negative loop quota (0 - 1,000,000,000)." });
      return;
    }

    setSavingQuota(true);
    setActionNotice(null);
    try {
      const res = await fetch("/api/billing/action", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        credentials: "same-origin",
        body: JSON.stringify({
          action: "quota",
          payload: {
            quota_limit_loops: parsedQuota,
            hard_cap_enabled: hardCapInput,
          },
        }),
      });
      const data = (await res.json()) as { ledger?: MeteredBillingLedger; error?: string };
      if (!res.ok || !data.ledger) {
        setActionNotice({ kind: "error", text: data.error ?? "Failed to update quota policy." });
        return;
      }
      quotaFormDirtyRef.current = false;
      setQuotaInput(String(data.ledger.quota.quota_limit_loops));
      setHardCapInput(data.ledger.quota.hard_cap_enabled);
      setBridge({ connected: true, ledger: data.ledger });
      setActionNotice({
        kind: "ok",
        text: `Updated workspace quota to ${parsedQuota.toLocaleString("en-US")} loops via CAS pointer swap.`,
      });
    } catch (err) {
      setActionNotice({ kind: "error", text: err instanceof Error ? err.message : "Failed to update quota." });
    } finally {
      setSavingQuota(false);
    }
  };

  const handleRecordTestBurst = async () => {
    setIngestingBurst(true);
    setActionNotice(null);
    try {
      const res = await fetch("/api/billing/action", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        credentials: "same-origin",
        body: JSON.stringify({
          action: "ingest",
          payload: {
            tenant_id: "default-workspace",
            ingress_bytes: 16_384,
            egress_bytes: 65_536,
            wire_packets: 12,
            inference_loops: 1_250,
            failure_masked_loops: 1_000,
            tool_call_hops: 3_500,
          },
        }),
      });
      const data = (await res.json()) as MeteredBillingLedger & { error?: string };
      if (!res.ok) {
        setActionNotice({
          kind: "error",
          text: data.error ?? `Ingestion rejected (HTTP ${res.status}).`,
        });
        return;
      }
      setBridge({ connected: true, ledger: data });
      setActionNotice({
        kind: "ok",
        text: "Recorded 1,000 failure-masked loops ($0.001000 metered) on Layer 4 CAS wire counters.",
      });
    } catch (err) {
      setActionNotice({ kind: "error", text: err instanceof Error ? err.message : "Burst ingestion failed." });
    } finally {
      setIngestingBurst(false);
    }
  };

  const handleVerifyLicense = async (event: FormEvent) => {
    event.preventDefault();
    setVerifyingLicense(true);
    setActionNotice(null);
    try {
      const res = await fetch("/api/billing/action", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        credentials: "same-origin",
        body: JSON.stringify({
          action: "license",
          payload: {
            claims: {
              license_id: licID.trim(),
              tenant_id: licTenant.trim(),
              organization: licOrg.trim(),
              plan_tier: "FaultPlane Enterprise Metered",
              quota_loops: Number(licQuota) || 1_000_000,
              expires_at: licExpires.trim(),
              hardware_fingerprint: ledger?.license.hardware_fingerprint ?? "*",
            },
            signature_hex: licSig.trim(),
          },
        }),
      });
      const data = (await res.json()) as { ledger?: MeteredBillingLedger; error?: string };
      if (!res.ok || !data.ledger) {
        setActionNotice({ kind: "error", text: data.error ?? "Ed25519 license verification failed." });
        return;
      }
      quotaFormDirtyRef.current = false;
      setQuotaInput(String(data.ledger.quota.quota_limit_loops));
      setHardCapInput(data.ledger.quota.hard_cap_enabled);
      setBridge({ connected: true, ledger: data.ledger });
      setActionNotice({ kind: "ok", text: "Ed25519 hardware-bound license verified via HardwareCryptoEngine." });
    } catch (err) {
      setActionNotice({ kind: "error", text: err instanceof Error ? err.message : "Verification error." });
    } finally {
      setVerifyingLicense(false);
    }
  };

  const handleSendStripeWebhook = async (event: FormEvent) => {
    event.preventDefault();
    setSendingWebhook(true);
    setActionNotice(null);
    try {
      const res = await fetch("/api/billing/stripe", {
        method: "POST",
        credentials: "same-origin",
        headers: {
          "Content-Type": "application/json",
          ...(stripeSigHeader.trim() ? { "Stripe-Signature": stripeSigHeader.trim() } : {}),
        },
        body: stripePayloadText,
      });
      const data = (await res.json()) as { received?: boolean; error?: string; event?: { event_id: string } };
      if (!res.ok || !data.received) {
        setActionNotice({ kind: "error", text: data.error ?? `Webhook verification failed (HTTP ${res.status}).` });
        return;
      }
      const next = await fetchLedger();
      setBridge(next);
      setActionNotice({
        kind: "ok",
        text: `Stripe webhook ${data.event?.event_id ?? ""} HMAC-SHA256 verified and reconciled.`,
      });
    } catch (err) {
      setActionNotice({ kind: "error", text: err instanceof Error ? err.message : "Stripe webhook dispatch failed." });
    } finally {
      setSendingWebhook(false);
    }
  };

  const handleExportCSV = async () => {
    if (!connected || !ledger) {
      setActionNotice({
        kind: "error",
        text: "Connect the Go daemon first to export a live Layer 4 consumption CSV ledger.",
      });
      return;
    }
    try {
      const res = await fetch("/api/billing/ledger?format=csv", {
        cache: "no-store",
        credentials: "same-origin",
      });
      if (!res.ok) throw new Error(`CSV export failed (HTTP ${res.status}).`);
      const text = await res.text();
      triggerDownload(`faultplane-metered-ledger-${ledger.ledger_id}.csv`, "text/csv;charset=utf-8", text);
      setActionNotice({ kind: "ok", text: `Exported ${ledger.ledger_id}.csv with SHA-256 ledger digest.` });
    } catch (err) {
      setActionNotice({ kind: "error", text: err instanceof Error ? err.message : "CSV export failed." });
    }
  };

  const handleExportJSON = () => {
    if (!ledger) {
      setActionNotice({
        kind: "error",
        text: "Connect the Go daemon first to export a digest-signed JSON accounting ledger.",
      });
      return;
    }
    triggerDownload(
      `faultplane-metered-ledger-${ledger.ledger_id}.json`,
      "application/json",
      JSON.stringify(ledger, null, 2),
    );
    setActionNotice({ kind: "ok", text: `Exported signed JSON ledger ${ledger.ledger_id}.` });
  };

  const usedLoops = ledger?.quota.used_loops ?? 0;
  const quotaLimit = ledger?.quota.quota_limit_loops ?? 1_000_000;
  const quotaPercent = quotaLimit > 0 ? Math.min(100, (usedLoops / quotaLimit) * 100) : 0;

  return (
    <section
      aria-labelledby="fp-metered-ledger-title"
      className="mx-auto mt-6 w-full max-w-4xl space-y-6 px-4 pb-12"
    >
      {/* Header & Runtime Connection Banner */}
      <div className="rounded-2xl border border-zinc-200 bg-white p-6 shadow-sm dark:border-slate-800 dark:bg-slate-900">
        <div className="flex flex-wrap items-start justify-between gap-4">
          <div className="space-y-1.5">
            <div className="flex flex-wrap items-center gap-2">
              <span className="inline-flex items-center gap-1.5 rounded-full border border-blue-200 bg-blue-50 px-2.5 py-0.5 text-[11px] font-bold tracking-wider text-blue-700 dark:border-blue-900 dark:bg-blue-950/60 dark:text-blue-300">
                <Zap size={12} aria-hidden="true" />
                LAYER 4 ATOMIC CAS METERING
              </span>
              <span
                className={`inline-flex items-center gap-1.5 rounded-full border px-2.5 py-0.5 text-[11px] font-semibold ${
                  connected
                    ? "border-emerald-200 bg-emerald-50 text-emerald-800 dark:border-emerald-900 dark:bg-emerald-950/60 dark:text-emerald-300"
                    : "border-amber-200 bg-amber-50 text-amber-800 dark:border-amber-900 dark:bg-amber-950/60 dark:text-amber-300"
                }`}
              >
                <span
                  aria-hidden="true"
                  className={`h-1.5 w-1.5 rounded-full ${connected ? "bg-emerald-500" : "bg-amber-500"}`}
                />
                {connected ? "Go Daemon Connected" : "Daemon Offline (Preview / Estimator)"}
              </span>
            </div>

            <h2
              id="fp-metered-ledger-title"
              className="text-xl font-bold tracking-tight text-slate-900 dark:text-slate-100"
            >
              Consumption-Based Metered Billing Ledger
            </h2>
            <p className="text-sm text-slate-600 dark:text-slate-300">
              Lock-free Compare-And-Swap Layer 4 data counters metered at{" "}
              <strong className="font-semibold text-slate-900 dark:text-white">
                $0.001 per 1,000 failure-masked inference loops
              </strong>
              , anchored with Stripe HMAC-SHA256 webhooks and Ed25519 license verification.
            </p>
          </div>

          <div className="flex flex-wrap items-center gap-2">
            <button
              type="button"
              onClick={() => void handleManualSync()}
              disabled={refreshing}
              className="inline-flex items-center gap-1.5 rounded-lg border border-zinc-200 bg-slate-50 px-3 py-1.5 text-xs font-semibold text-slate-700 transition hover:bg-slate-100 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-200 dark:hover:bg-slate-700"
            >
              <RefreshCw size={13} className={refreshing ? "animate-spin" : ""} aria-hidden="true" />
              Sync Counters
            </button>
            <button
              type="button"
              onClick={() => void handleExportCSV()}
              className="inline-flex items-center gap-1.5 rounded-lg border border-zinc-200 bg-white px-3 py-1.5 text-xs font-semibold text-slate-700 transition hover:bg-slate-50 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-200 dark:hover:bg-slate-800"
            >
              <Download size={13} aria-hidden="true" />
              Export CSV
            </button>
            <button
              type="button"
              onClick={handleExportJSON}
              className="inline-flex items-center gap-1.5 rounded-lg bg-blue-600 px-3 py-1.5 text-xs font-semibold text-white transition hover:bg-blue-700"
            >
              <FileJson size={13} aria-hidden="true" />
              Signed JSON
            </button>
          </div>
        </div>

        {!connected && (
          <div
            role="status"
            className="mt-4 rounded-xl border border-amber-200 bg-amber-50/70 p-3.5 text-xs text-amber-900 dark:border-amber-900/70 dark:bg-amber-950/40 dark:text-amber-200"
          >
            <strong>Live daemon counters unavailable:</strong>{" "}
            {bridge && !bridge.connected ? bridge.error : "Checking http://127.0.0.1:8080/api/billing/ledger..."}{" "}
            Start the daemon with <code className="rounded bg-black/10 px-1.5 py-0.5 font-mono">go run ./cmd/daemon</code>{" "}
            to stream real wire bytes and lock-free CAS loop aggregations. Zero fabricated billing revenue is displayed.
          </div>
        )}

        {actionNotice && (
          <div
            role={actionNotice.kind === "error" ? "alert" : "status"}
            className={`mt-4 rounded-xl border px-3.5 py-2.5 text-xs font-medium ${
              actionNotice.kind === "ok"
                ? "border-emerald-200 bg-emerald-50 text-emerald-800 dark:border-emerald-900 dark:bg-emerald-950/50 dark:text-emerald-200"
                : "border-rose-200 bg-rose-50 text-rose-800 dark:border-rose-900 dark:bg-rose-950/50 dark:text-rose-200"
            }`}
          >
            {actionNotice.text}
          </div>
        )}

        {/* 4 Top-Level Measured Wire KPI Cards */}
        <div className="mt-6 grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
          <div className="rounded-xl border border-zinc-200 bg-slate-50/70 p-4 dark:border-slate-800 dark:bg-slate-950/60">
            <div className="flex items-center justify-between text-xs font-medium text-slate-500 dark:text-slate-400">
              <span>Wire Ingested / Egress</span>
              <Activity size={14} className="text-blue-600 dark:text-blue-400" aria-hidden="true" />
            </div>
            <p className="mt-2 font-mono text-xl font-bold text-slate-900 dark:text-white">
              {ledger ? formatBytes(ledger.wire_metrics.ingested_bytes + ledger.wire_metrics.egress_bytes) : "—"}
            </p>
            <p className="mt-1 font-mono text-[11px] text-slate-500 dark:text-slate-400">
              {ledger ? `${ledger.wire_metrics.wire_packets.toLocaleString("en-US")} L4 packets` : "Awaiting daemon"}
            </p>
          </div>

          <div className="rounded-xl border border-zinc-200 bg-slate-50/70 p-4 dark:border-slate-800 dark:bg-slate-950/60">
            <div className="flex items-center justify-between text-xs font-medium text-slate-500 dark:text-slate-400">
              <span>Failure-Masked Loops</span>
              <ShieldCheck size={14} className="text-emerald-600 dark:text-emerald-400" aria-hidden="true" />
            </div>
            <p className="mt-2 font-mono text-xl font-bold text-slate-900 dark:text-white">
              {ledger ? ledger.wire_metrics.failure_masked_loops.toLocaleString("en-US") : "—"}
            </p>
            <p className="mt-1 font-mono text-[11px] text-slate-500 dark:text-slate-400">
              {ledger ? `${ledger.wire_metrics.tool_call_hops.toLocaleString("en-US")} tool hops` : "Rate: $0.001 / 1k"}
            </p>
          </div>

          <div className="rounded-xl border border-zinc-200 bg-slate-50/70 p-4 dark:border-slate-800 dark:bg-slate-950/60">
            <div className="flex items-center justify-between text-xs font-medium text-slate-500 dark:text-slate-400">
              <span>Lock-Free CAS Swaps</span>
              <Zap size={14} className="text-violet-600 dark:text-violet-400" aria-hidden="true" />
            </div>
            <p className="mt-2 font-mono text-xl font-bold text-slate-900 dark:text-white">
              {ledger ? ledger.wire_metrics.cas_pointer_swaps.toLocaleString("en-US") : "—"}
            </p>
            <p className="mt-1 font-mono text-[11px] text-emerald-700 dark:text-emerald-400">
              {ledger?.cost_summary.zero_heap_hot_path ? "0 Heap Allocs Hot-Path" : "64B Padded Atomics"}
            </p>
          </div>

          <div className="rounded-xl border border-zinc-200 bg-slate-50/70 p-4 dark:border-slate-800 dark:bg-slate-950/60">
            <div className="flex items-center justify-between text-xs font-medium text-slate-500 dark:text-slate-400">
              <span>Token Capital Metered</span>
              <CreditCard size={14} className="text-blue-600 dark:text-blue-400" aria-hidden="true" />
            </div>
            <p className="mt-2 font-mono text-xl font-bold text-slate-900 dark:text-white">
              {ledger ? formatUSD(ledger.cost_summary.gross_metered_usd) : "—"}
            </p>
            <p className="mt-1 font-mono text-[11px] text-slate-500 dark:text-slate-400">
              {ledger
                ? `Net billable (>10k): ${formatUSD(ledger.cost_summary.net_billable_usd)}`
                : "USD @ $0.001 / 1k loops"}
            </p>
          </div>
        </div>
      </div>

      {/* Quota Governance & Metered L4 Test Control */}
      <div className="grid gap-6 lg:grid-cols-2">
        <div className="rounded-2xl border border-zinc-200 bg-white p-6 shadow-sm dark:border-slate-800 dark:bg-slate-900">
          <div className="flex items-center justify-between">
            <div className="flex items-center gap-2">
              <SlidersHorizontal size={16} className="text-blue-600 dark:text-blue-400" aria-hidden="true" />
              <h3 className="text-base font-semibold text-slate-900 dark:text-white">
                Enterprise Quota & Hard-Cap Guard
              </h3>
            </div>
            <span className="rounded-full border border-zinc-200 bg-slate-100 px-2.5 py-0.5 font-mono text-[10px] font-bold text-slate-700 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-300">
              {ledger?.quota.status ?? "OFFLINE"}
            </span>
          </div>

          <div className="mt-4">
            <div className="flex justify-between text-xs text-slate-600 dark:text-slate-300">
              <span>Failure-Masked Loop Quota</span>
              <span className="font-mono font-semibold">
                {usedLoops.toLocaleString("en-US")} / {quotaLimit.toLocaleString("en-US")}
              </span>
            </div>
            <div
              role="progressbar"
              aria-label="Failure-masked inference loop quota"
              aria-valuemin={0}
              aria-valuemax={Math.max(1, quotaLimit)}
              aria-valuenow={Math.min(Math.max(0, usedLoops), Math.max(1, quotaLimit))}
              className="mt-2 h-2.5 overflow-hidden rounded-full bg-slate-100 dark:bg-slate-800"
            >
              <div
                className={`h-full rounded-full transition-[width] ${
                  ledger?.quota.exceeded ? "bg-rose-600" : quotaPercent >= 80 ? "bg-amber-500" : "bg-blue-600"
                }`}
                style={{ width: `${quotaPercent}%` }}
              />
            </div>
          </div>

          <form onSubmit={(e) => void handleUpdateQuota(e)} className="mt-5 space-y-3">
            <div>
              <label htmlFor="fp-quota-limit" className="block text-xs font-semibold text-slate-700 dark:text-slate-200">
                Quota Limit (Failure-Masked Loops)
              </label>
              <input
                id="fp-quota-limit"
                type="number"
                min={0}
                max={1_000_000_000}
                value={quotaInput}
                onChange={(e) => {
                  quotaFormDirtyRef.current = true;
                  setQuotaInput(e.target.value);
                }}
                className="mt-1.5 w-full rounded-lg border border-zinc-300 bg-white px-3 py-1.5 font-mono text-xs text-slate-900 dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
              />
            </div>

            <label className="flex items-center gap-2 text-xs text-slate-700 dark:text-slate-300">
              <input
                type="checkbox"
                checked={hardCapInput}
                onChange={(e) => {
                  quotaFormDirtyRef.current = true;
                  setHardCapInput(e.target.checked);
                }}
                className="rounded border-zinc-300"
              />
              <span>Enforce Hard Cap in L4 Gateway (HTTP 429 on /v1/* once reached)</span>
            </label>

            <div className="flex flex-wrap gap-2 pt-1">
              <button
                type="submit"
                disabled={!connected || savingQuota}
                className="rounded-lg bg-blue-600 px-3.5 py-1.5 text-xs font-semibold text-white transition hover:bg-blue-700 disabled:opacity-50"
              >
                {savingQuota ? "Swapping Policy..." : "Apply CAS Quota Policy"}
              </button>
              <button
                type="button"
                disabled={!connected || ingestingBurst}
                onClick={() => void handleRecordTestBurst()}
                className="rounded-lg border border-zinc-300 bg-white px-3.5 py-1.5 text-xs font-semibold text-slate-700 transition hover:bg-slate-50 disabled:opacity-50 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-200 dark:hover:bg-slate-700"
              >
                {ingestingBurst ? "Recording..." : "Test +1,000 Loop Burst ($0.001)"}
              </button>
            </div>
          </form>
        </div>

        {/* Consumption Rate Estimator ($0.001 per 1,000 failure-masked loops) */}
        <div className="rounded-2xl border border-zinc-200 bg-white p-6 shadow-sm dark:border-slate-800 dark:bg-slate-900">
          <div className="flex items-center justify-between gap-2">
            <h3 className="text-base font-semibold text-slate-900 dark:text-white">
              Metered Token Capital Calculator
            </h3>
            <span className="shrink-0 whitespace-nowrap rounded-full bg-blue-50 px-2.5 py-0.5 font-mono text-[11px] font-bold text-blue-700 dark:bg-blue-950/60 dark:text-blue-300">
              $0.001 / 1k Loops
            </span>
          </div>
          <p className="mt-1 text-xs text-slate-500 dark:text-slate-400">
            Verify exact consumption-based accounting across autonomous agent workloads.
          </p>

          <div className="mt-4">
            <label htmlFor="fp-loop-estimator" className="block text-xs font-semibold text-slate-700 dark:text-slate-200">
              Failure-Masked Inference Loops:{" "}
              <output htmlFor="fp-loop-estimator" className="font-mono text-blue-700 dark:text-blue-300">
                {plannedLoops.toLocaleString("en-US")}
              </output>
            </label>
            <input
              id="fp-loop-estimator"
              type="range"
              min={1_000}
              max={10_000_000}
              step={10_000}
              value={plannedLoops}
              onChange={(e) => setPlannedLoops(Number(e.target.value))}
              className="mt-2.5 w-full accent-blue-600"
            />
            <div className="mt-1 flex justify-between font-mono text-[10px] text-slate-400">
              <span>1,000 loops</span>
              <span>10,000,000 loops</span>
            </div>
          </div>

          <div className="mt-4 grid grid-cols-2 gap-3 rounded-xl border border-zinc-200 bg-slate-50/70 p-4 dark:border-slate-800 dark:bg-slate-950/60">
            <div>
              <span className="text-[11px] text-slate-500 dark:text-slate-400">Gross Metered Charge</span>
              <p className="mt-0.5 font-mono text-lg font-bold text-slate-900 dark:text-white">
                {formatUSD(estimator.grossUSD, 4)}
              </p>
            </div>
            <div>
              <span className="text-[11px] text-slate-500 dark:text-slate-400">Net After 10k Free Quota</span>
              <p className="mt-0.5 font-mono text-lg font-bold text-emerald-700 dark:text-emerald-400">
                {formatUSD(estimator.netBillableUSD, 4)}
              </p>
            </div>
          </div>
          <p className="mt-3 font-mono text-[11px] text-slate-500 dark:text-slate-400">
            Formula: ({plannedLoops.toLocaleString("en-US")} / 1,000) &times; $0.001 = {formatUSD(estimator.grossUSD, 4)} USD
          </p>
        </div>
      </div>

      {/* Stripe Elements & Webhook Verification + Hardware Ed25519 License Panel */}
      <div className="grid gap-6 lg:grid-cols-2">
        {/* Stripe Elements Webhooks */}
        <div className="rounded-2xl border border-zinc-200 bg-white p-6 shadow-sm dark:border-slate-800 dark:bg-slate-900">
          <div className="flex items-center justify-between gap-2">
            <div className="flex items-center gap-2">
              <Webhook size={16} className="text-violet-600 dark:text-violet-400" aria-hidden="true" />
              <h3 className="text-base font-semibold text-slate-900 dark:text-white">
                Stripe Elements &amp; Webhook Settlement
              </h3>
            </div>
            <span
              className={`shrink-0 whitespace-nowrap rounded-full border px-2.5 py-0.5 text-[10px] font-bold ${
                ledger?.stripe.webhook_secret_configured
                  ? "border-emerald-200 bg-emerald-50 text-emerald-800 dark:border-emerald-900 dark:bg-emerald-950/60 dark:text-emerald-300"
                  : "border-zinc-200 bg-slate-100 text-slate-700 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-300"
              }`}
            >
              {ledger?.stripe.webhook_secret_configured ? "HMAC-SHA256 READY" : "SECRET NOT CONFIGURED"}
            </span>
          </div>

          <dl className="mt-4 space-y-2 text-xs">
            <div className="flex justify-between">
              <dt className="text-slate-500 dark:text-slate-400">Verification Scheme</dt>
              <dd className="font-mono text-slate-900 dark:text-slate-200">
                {ledger?.stripe.verification_scheme ?? "HMAC-SHA256 (Stripe-Signature t/v1)"}
              </dd>
            </div>
            <div className="flex justify-between">
              <dt className="text-slate-500 dark:text-slate-400">Subscription / Elements</dt>
              <dd className="font-mono text-slate-900 dark:text-slate-200">
                {ledger?.stripe.subscription_status ?? "free_core_unmetered"} ({ledger?.stripe.payment_method_status ?? "unattached"})
              </dd>
            </div>
            <div className="flex justify-between">
              <dt className="text-slate-500 dark:text-slate-400">Verified Webhooks</dt>
              <dd className="font-mono font-bold text-slate-900 dark:text-slate-200">
                {ledger?.stripe.verified_webhooks_count ?? 0}
              </dd>
            </div>
            <div className="flex justify-between">
              <dt className="text-slate-500 dark:text-slate-400">Billing Meter Event</dt>
              <dd className="font-mono text-blue-700 dark:text-blue-300">
                {ledger?.stripe.next_meter_event?.event_name ?? "faultplane_failure_masked_loops"}
              </dd>
            </div>
          </dl>

          <button
            type="button"
            onClick={() => setShowStripeForm((v) => !v)}
            className="mt-4 inline-flex items-center gap-1.5 rounded-lg border border-zinc-200 bg-slate-50 px-3 py-1.5 text-xs font-semibold text-slate-700 hover:bg-slate-100 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-200 dark:hover:bg-slate-700"
          >
            {showStripeForm ? "Hide Webhook Verifier" : "Verify Signed Stripe Webhook"}
          </button>

          {showStripeForm && (
            <form onSubmit={(e) => void handleSendStripeWebhook(e)} className="mt-4 space-y-2.5 border-t border-zinc-200 pt-4 dark:border-slate-800">
              <div>
                <label htmlFor="fp-stripe-sig" className="block text-[11px] font-semibold text-slate-600 dark:text-slate-300">
                  Stripe-Signature Header (<code>t=...,v1=...</code>)
                </label>
                <input
                  id="fp-stripe-sig"
                  type="text"
                  value={stripeSigHeader}
                  onChange={(e) => setStripeSigHeader(e.target.value)}
                  placeholder="t=1766640000,v1=..."
                  className="mt-1 w-full rounded-lg border border-zinc-300 bg-white px-2.5 py-1.5 font-mono text-[11px] dark:border-slate-700 dark:bg-slate-950"
                />
              </div>
              <div>
                <label htmlFor="fp-stripe-body" className="block text-[11px] font-semibold text-slate-600 dark:text-slate-300">
                  Raw Event JSON
                </label>
                <textarea
                  id="fp-stripe-body"
                  rows={8}
                  value={stripePayloadText}
                  onChange={(e) => setStripePayloadText(e.target.value)}
                  className="mt-1 w-full rounded-lg border border-zinc-300 bg-white px-2.5 py-1.5 font-mono text-[11px] dark:border-slate-700 dark:bg-slate-950"
                />
              </div>
              <button
                type="submit"
                disabled={!connected || sendingWebhook}
                className="rounded-lg bg-violet-600 px-3 py-1.5 text-xs font-semibold text-white hover:bg-violet-700 disabled:opacity-50"
              >
                {sendingWebhook ? "Verifying HMAC..." : "Verify & Reconcile Webhook"}
              </button>
            </form>
          )}
        </div>

        {/* Hardware-Verified Cryptographic License Panel */}
        <div className="rounded-2xl border border-zinc-200 bg-white p-6 shadow-sm dark:border-slate-800 dark:bg-slate-900">
          <div className="flex items-center justify-between gap-2">
            <div className="flex items-center gap-2">
              <KeyRound size={16} className="text-emerald-600 dark:text-emerald-400" aria-hidden="true" />
              <h3 className="text-base font-semibold text-slate-900 dark:text-white">
                Hardware Cryptographic License Check
              </h3>
            </div>
            <span
              className={`shrink-0 whitespace-nowrap rounded-full border px-2.5 py-0.5 text-[10px] font-bold ${
                ledger?.license.verified
                  ? "border-emerald-200 bg-emerald-50 text-emerald-800 dark:border-emerald-900 dark:bg-emerald-950/60 dark:text-emerald-300"
                  : "border-zinc-200 bg-slate-100 text-slate-700 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-300"
              }`}
            >
              {ledger?.license.status ?? "UNPROVISIONED"}
            </span>
          </div>

          <dl className="mt-4 space-y-2 text-xs">
            <div className="flex justify-between gap-2">
              <dt className="text-slate-500 dark:text-slate-400">Crypto Engine</dt>
              <dd className="font-mono text-slate-900 dark:text-slate-200">
                {ledger?.license.crypto_engine ?? "Ed25519 (pkg/crypto.HardwareCryptoEngine)"}
              </dd>
            </div>
            <div className="flex justify-between gap-2">
              <dt className="text-slate-500 dark:text-slate-400">CPU Vector Track</dt>
              <dd className="font-mono text-slate-900 dark:text-slate-200">
                {ledger?.hardware.active_track ?? "Awaiting runtime probe"}
              </dd>
            </div>
            <div className="flex justify-between gap-2">
              <dt className="text-slate-500 dark:text-slate-400">Hardware Fingerprint</dt>
              <dd className="font-mono text-blue-700 dark:text-blue-300">
                {ledger?.license.hardware_fingerprint ?? "Pending daemon"}
              </dd>
            </div>
            <div className="flex justify-between gap-2">
              <dt className="text-slate-500 dark:text-slate-400">Verified Envelopes</dt>
              <dd className="font-mono font-bold text-slate-900 dark:text-slate-200">
                {ledger?.license.verified_packets ?? 0}
              </dd>
            </div>
          </dl>

          <button
            type="button"
            onClick={() => setShowLicenseVerifier((v) => !v)}
            className="mt-4 inline-flex items-center gap-1.5 rounded-lg border border-zinc-200 bg-slate-50 px-3 py-1.5 text-xs font-semibold text-slate-700 hover:bg-slate-100 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-200 dark:hover:bg-slate-700"
          >
            <Lock size={12} aria-hidden="true" />
            {showLicenseVerifier ? "Hide License Verifier" : "Verify Signed Ed25519 License"}
          </button>

          {showLicenseVerifier && (
            <form onSubmit={(e) => void handleVerifyLicense(e)} className="mt-4 space-y-2.5 border-t border-zinc-200 pt-4 dark:border-slate-800">
              <p className="rounded-lg border border-zinc-200 bg-slate-50 px-2.5 py-1.5 font-mono text-[11px] text-slate-600 dark:border-slate-800 dark:bg-slate-950 dark:text-slate-300">
                {ledger?.license.issuer_key_configured
                  ? `Trust Root: Server-pinned FAULTPLANE_LICENSE_PUBLIC_KEY (${ledger.license.pinned_public_key_hash ?? "configured"})`
                  : "Trust Root: Server FAULTPLANE_LICENSE_PUBLIC_KEY is unset (verification fails closed)."}
              </p>
              <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                <div>
                  <label htmlFor="fp-lic-id" className="block text-[11px] font-semibold text-slate-600 dark:text-slate-300">
                    License ID
                  </label>
                  <input
                    id="fp-lic-id"
                    type="text"
                    placeholder="LIC-ENT-2026-01"
                    value={licID}
                    onChange={(e) => setLicID(e.target.value)}
                    className="mt-1 min-w-0 w-full rounded-lg border border-zinc-300 bg-white px-2.5 py-1.5 font-mono text-[11px] dark:border-slate-700 dark:bg-slate-950"
                  />
                </div>
                <div>
                  <label htmlFor="fp-lic-tenant" className="block text-[11px] font-semibold text-slate-600 dark:text-slate-300">
                    Tenant ID
                  </label>
                  <input
                    id="fp-lic-tenant"
                    type="text"
                    placeholder="org-acme"
                    value={licTenant}
                    onChange={(e) => setLicTenant(e.target.value)}
                    className="mt-1 min-w-0 w-full rounded-lg border border-zinc-300 bg-white px-2.5 py-1.5 font-mono text-[11px] dark:border-slate-700 dark:bg-slate-950"
                  />
                </div>
                <div>
                  <label htmlFor="fp-lic-org" className="block text-[11px] font-semibold text-slate-600 dark:text-slate-300">
                    Organization
                  </label>
                  <input
                    id="fp-lic-org"
                    type="text"
                    placeholder="Acme Corp"
                    value={licOrg}
                    onChange={(e) => setLicOrg(e.target.value)}
                    className="mt-1 min-w-0 w-full rounded-lg border border-zinc-300 bg-white px-2.5 py-1.5 font-mono text-[11px] dark:border-slate-700 dark:bg-slate-950"
                  />
                </div>
                <div>
                  <label htmlFor="fp-lic-expires" className="block text-[11px] font-semibold text-slate-600 dark:text-slate-300">
                    Expires (RFC3339)
                  </label>
                  <input
                    id="fp-lic-expires"
                    type="text"
                    placeholder="2027-12-31T23:59:59Z"
                    value={licExpires}
                    onChange={(e) => setLicExpires(e.target.value)}
                    className="mt-1 min-w-0 w-full rounded-lg border border-zinc-300 bg-white px-2.5 py-1.5 font-mono text-[11px] dark:border-slate-700 dark:bg-slate-950"
                  />
                </div>
              </div>
              <div>
                <label htmlFor="fp-lic-quota" className="block text-[11px] font-semibold text-slate-600 dark:text-slate-300">
                  Licensed Quota Loops
                </label>
                <input
                  id="fp-lic-quota"
                  type="text"
                  placeholder="5000000"
                  value={licQuota}
                  onChange={(e) => setLicQuota(e.target.value)}
                  className="mt-1 w-full rounded-lg border border-zinc-300 bg-white px-2.5 py-1.5 font-mono text-[11px] dark:border-slate-700 dark:bg-slate-950"
                />
              </div>
              <div>
                <label htmlFor="fp-lic-sig" className="block text-[11px] font-semibold text-slate-600 dark:text-slate-300">
                  Ed25519 Signature (128 hex chars)
                </label>
                <input
                  id="fp-lic-sig"
                  type="text"
                  placeholder="128 hex characters"
                  value={licSig}
                  onChange={(e) => setLicSig(e.target.value)}
                  className="mt-1 w-full rounded-lg border border-zinc-300 bg-white px-2.5 py-1.5 font-mono text-[11px] dark:border-slate-700 dark:bg-slate-950"
                />
              </div>
              <button
                type="submit"
                disabled={!connected || verifyingLicense}
                className="rounded-lg bg-emerald-600 px-3 py-1.5 text-xs font-semibold text-white hover:bg-emerald-700 disabled:opacity-50"
              >
                {verifyingLicense ? "Verifying Signature..." : "Verify License Signature"}
              </button>
            </form>
          )}
        </div>
      </div>

      {/* Multi-Tenant Accounting Ledger Table */}
      <div className="overflow-hidden rounded-2xl border border-zinc-200 bg-white shadow-sm dark:border-slate-800 dark:bg-slate-900">
        <div className="flex flex-wrap items-center justify-between gap-3 border-b border-zinc-200 px-6 py-4 dark:border-slate-800">
          <div>
            <h3 className="text-sm font-semibold text-slate-900 dark:text-white">
              Tenant Consumption Accounting Ledger
            </h3>
            <p className="text-xs text-slate-500 dark:text-slate-400">
              {ledger ? `${ledger.tenants.length} active metered tenant(s)` : "Waiting for Go daemon consumption stream"}
            </p>
          </div>
          <label className="flex items-center gap-2 rounded-lg border border-zinc-200 bg-slate-50 px-3 py-1.5 text-xs dark:border-slate-700 dark:bg-slate-950">
            <Search size={13} className="text-slate-400" aria-hidden="true" />
            <input
              type="search"
              value={tenantFilter}
              onChange={(e) => setTenantFilter(e.target.value)}
              placeholder="Filter tenant..."
              aria-label="Filter tenant ledger"
              className="bg-transparent text-xs text-slate-800 focus:outline-none dark:text-slate-200"
            />
          </label>
        </div>

        <div className="overflow-x-auto">
          <table className="w-full text-left text-xs">
            <thead className="border-b border-zinc-200 bg-slate-50 text-slate-600 dark:border-slate-800 dark:bg-slate-950/60 dark:text-slate-400">
              <tr>
                <th className="px-5 py-3 font-semibold">Tenant Workspace</th>
                <th className="px-4 py-3 font-semibold">Ingested</th>
                <th className="px-4 py-3 font-semibold">Egress</th>
                <th className="px-4 py-3 font-semibold">Failure-Masked Loops</th>
                <th className="px-4 py-3 font-semibold">Tool Hops</th>
                <th className="px-5 py-3 font-semibold text-right">Metered USD</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-zinc-100 font-mono dark:divide-slate-800">
              {filteredTenants.length === 0 ? (
                <tr>
                  <td colSpan={6} className="px-5 py-8 text-center font-sans text-xs text-slate-500 dark:text-slate-400">
                    {connected
                      ? "No Layer 4 metered tenant traffic recorded yet in this daemon session."
                      : "Start the local Go daemon to populate per-tenant consumption rows."}
                  </td>
                </tr>
              ) : (
                filteredTenants.map((tenant) => (
                  <tr key={tenant.tenant_id} className="hover:bg-slate-50/60 dark:hover:bg-slate-800/40">
                    <td className="px-5 py-3 font-semibold text-slate-900 dark:text-white">{tenant.tenant_id}</td>
                    <td className="px-4 py-3 text-slate-600 dark:text-slate-300">{formatBytes(tenant.ingested_bytes)}</td>
                    <td className="px-4 py-3 text-slate-600 dark:text-slate-300">{formatBytes(tenant.egress_bytes)}</td>
                    <td className="px-4 py-3 font-semibold text-blue-700 dark:text-blue-300">
                      {tenant.failure_masked_loops.toLocaleString("en-US")}
                    </td>
                    <td className="px-4 py-3 text-slate-600 dark:text-slate-300">
                      {tenant.tool_call_hops.toLocaleString("en-US")}
                    </td>
                    <td className="px-5 py-3 text-right font-bold text-emerald-700 dark:text-emerald-400">
                      {formatUSD(tenant.gross_metered_usd)}
                    </td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>

        {/* Ledger Integrity Footer */}
        <div className="flex flex-wrap items-center justify-between gap-2 border-t border-zinc-200 bg-slate-50/70 px-6 py-3 text-[11px] text-slate-500 dark:border-slate-800 dark:bg-slate-950/60 dark:text-slate-400">
          <div className="flex items-center gap-1.5">
            {ledger?.license.verified ? (
              <CheckCircle2 size={13} className="text-emerald-600" aria-hidden="true" />
            ) : (
              <ShieldAlert size={13} className="text-amber-600" aria-hidden="true" />
            )}
            <span>
              SHA-256 Digest:{" "}
              <code className="font-mono text-slate-800 dark:text-slate-200">
                {ledger?.ledger_digest_sha256 ?? "Pending live daemon ledger snapshot"}
              </code>
            </span>
          </div>
          {ledger && (
            <span className="font-mono">
              {ledger.ledger_id} &middot; {new Date(ledger.generated_at).toLocaleTimeString()}
            </span>
          )}
        </div>
      </div>
    </section>
  );
}
