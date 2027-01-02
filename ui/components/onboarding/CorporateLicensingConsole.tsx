"use client";

import { useCallback, useEffect, useRef, useState, type FormEvent } from "react";
import {
  AlertTriangle,
  CheckCircle2,
  Cpu,
  KeyRound,
  Loader2,
  Lock,
  RefreshCw,
  RotateCcw,
  ShieldAlert,
  ShieldCheck,
  ShieldOff,
  Unlock,
} from "lucide-react";
import {
  validateSignedLicenseKeyFormat,
  type OnboardingLicenseBridgeResponse,
  type OnboardingLicenseSnapshot,
} from "@/lib/onboardingLicenseTypes";

export type CorporateLicensingConsoleProps = {
  defaultOrganization?: string;
  defaultTenantId?: string;
  embeddedInModal?: boolean;
  onVerificationChange?: (snapshot: OnboardingLicenseSnapshot | null) => void;
};

type InputMode = "key_string" | "structured";
type PipelinePhase =
  | "idle"
  | "validating_registration"
  | "verifying_ed25519"
  | "initializing_hooks"
  | "verified"
  | "error"
  | "timeout";

function isAbortError(err: unknown): boolean {
  return Boolean(
    err &&
      typeof err === "object" &&
      "name" in err &&
      (err as { name?: unknown }).name === "AbortError",
  );
}

function extractErrorMessage(err: unknown, fallback: string): string {
  if (err instanceof Error && err.message) {
    return err.message;
  }
  if (err && typeof err === "object" && "message" in err && typeof (err as { message?: unknown }).message === "string") {
    return (err as { message: string }).message || fallback;
  }
  return fallback;
}

function getLicenseBadgeMeta(
  snapshot: OnboardingLicenseSnapshot | null,
  phase: PipelinePhase,
): { label: string; className: string } {
  if (phase === "verifying_ed25519" || phase === "validating_registration" || phase === "initializing_hooks") {
    return {
      label: "VERIFYING ASYNC",
      className:
        "border-blue-200 bg-blue-50 text-blue-800 dark:border-blue-800 dark:bg-blue-950/60 dark:text-blue-200",
    };
  }
  if (phase === "timeout") {
    return {
      label: "VERIFICATION TIMEOUT",
      className:
        "border-amber-300 bg-amber-50 text-amber-900 dark:border-amber-800 dark:bg-amber-950/60 dark:text-amber-200",
    };
  }
  const lic = snapshot?.license;
  const dp = snapshot?.data_plane;
  if (lic?.verified && dp?.hooks_initialized) {
    return {
      label: "VERIFIED · HOOKS ACTIVE",
      className:
        "border-emerald-300 bg-emerald-50 text-emerald-800 dark:border-emerald-800 dark:bg-emerald-950/60 dark:text-emerald-300",
    };
  }
  if (lic?.verified && !dp?.hooks_initialized) {
    return {
      label: "VERIFIED · HOOKS STANDBY",
      className:
        "border-blue-300 bg-blue-50 text-blue-800 dark:border-blue-800 dark:bg-blue-950/60 dark:text-blue-200",
    };
  }
  if (lic?.status === "REVOKED" || lic?.status === "EXPIRED" || phase === "error") {
    return {
      label: `${lic?.status ?? "VERIFICATION FAILED"} · LOCKED`,
      className:
        "border-rose-300 bg-rose-50 text-rose-800 dark:border-rose-800 dark:bg-rose-950/60 dark:text-rose-200",
    };
  }
  return {
    label: "DEPLOYMENT LOCKED",
    className:
      "border-zinc-300 bg-slate-100 text-slate-800 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-200",
  };
}

export default function CorporateLicensingConsole({
  defaultOrganization = "",
  defaultTenantId = "",
  embeddedInModal = false,
  onVerificationChange,
}: CorporateLicensingConsoleProps) {
  const [bridge, setBridge] = useState<OnboardingLicenseBridgeResponse | null>(null);
  const [loadingStatus, setLoadingStatus] = useState(true);
  const [inputMode, setInputMode] = useState<InputMode>("key_string");

  // Registration & license key inputs (never holds or accepts a private signing key)
  const [organizationOverride, setOrganizationOverride] = useState<string | null>(null);
  const [tenantIdOverride, setTenantIdOverride] = useState<string | null>(null);
  const organization = organizationOverride ?? defaultOrganization;
  const tenantId = tenantIdOverride ?? defaultTenantId;
  const [licenseId, setLicenseId] = useState("");
  const [signedKeyString, setSignedKeyString] = useState("");
  const [planTier, setPlanTier] = useState("FaultPlane Enterprise Metered");
  const [quotaLoops, setQuotaLoops] = useState("5000000");
  const [expiresAt, setExpiresAt] = useState("2027-12-31T23:59:59Z");
  const [issuedAt, setIssuedAt] = useState("");
  const [hardwareFingerprint, setHardwareFingerprint] = useState("*");
  const [signatureHex, setSignatureHex] = useState("");
  const [autoInitHooks, setAutoInitHooks] = useState(true);

  const [pipelinePhase, setPipelinePhase] = useState<PipelinePhase>("idle");
  const [feedbackError, setFeedbackError] = useState<string>("");
  const [feedbackCode, setFeedbackCode] = useState<string>("");
  const [feedbackSuccess, setFeedbackSuccess] = useState<string>("");
  const [revoking, setRevoking] = useState(false);

  const onVerificationChangeRef = useRef(onVerificationChange);
  useEffect(() => {
    onVerificationChangeRef.current = onVerificationChange;
  }, [onVerificationChange]);
  const requestGenerationRef = useRef(0);
  const statusAbortRef = useRef<AbortController | null>(null);

  const syncSnapshot = useCallback((next: OnboardingLicenseBridgeResponse) => {
    setBridge(next);
    if (next.connected) {
      onVerificationChangeRef.current?.(next.snapshot);
      if (next.snapshot.license.verified && next.snapshot.data_plane.hooks_initialized) {
        setPipelinePhase("verified");
      }
    } else {
      onVerificationChangeRef.current?.(null);
    }
  }, []);

  const fetchStatus = useCallback(
    async (externalSignal?: AbortSignal) => {
      statusAbortRef.current?.abort();
      const controller = new AbortController();
      statusAbortRef.current = controller;
      const gen = ++requestGenerationRef.current;

      const onExternalAbort = () => controller.abort();
      externalSignal?.addEventListener("abort", onExternalAbort, { once: true });

      try {
        const res = await fetch("/api/onboarding/license", {
          cache: "no-store",
          credentials: "same-origin",
          signal: controller.signal,
        });
        if (gen !== requestGenerationRef.current) return;
        if (!res.ok) {
          const errBody = (await res.json().catch(() => null)) as { error?: string } | null;
          syncSnapshot({
            connected: false,
            snapshot: null,
            error: errBody?.error ?? `Licensing status endpoint returned HTTP ${res.status}.`,
          });
          return;
        }
        const data = (await res.json()) as OnboardingLicenseBridgeResponse;
        if (gen !== requestGenerationRef.current) return;
        syncSnapshot(data);
      } catch (err) {
        if (isAbortError(err) || controller.signal.aborted) return;
        if (gen !== requestGenerationRef.current) return;
        syncSnapshot({
          connected: false,
          snapshot: null,
          error: "Could not reach FaultPlane Go daemon licensing controller.",
        });
      } finally {
        externalSignal?.removeEventListener("abort", onExternalAbort);
        if (gen === requestGenerationRef.current) {
          setLoadingStatus(false);
        }
      }
    },
    [syncSnapshot],
  );

  useEffect(() => {
    let active = true;
    const controller = new AbortController();

    async function init() {
      await fetchStatus(controller.signal);
      if (!active) return;
      setLoadingStatus(false);
    }

    void init();
    return () => {
      active = false;
      controller.abort();
      statusAbortRef.current?.abort();
    };
  }, [fetchStatus]);

  async function handleRefreshLockState() {
    setLoadingStatus(true);
    await fetchStatus();
  }

  async function runVerificationFlow() {
    statusAbortRef.current?.abort();
    const mutationGen = ++requestGenerationRef.current;

    setFeedbackError("");
    setFeedbackCode("");
    setFeedbackSuccess("");

    // Step 1: Validate registration fields and key string syntax before touching the daemon
    setPipelinePhase("validating_registration");

    const trimmedOrg = organization.trim();
    const trimmedTenant = tenantId.trim();
    const trimmedLicenseId = licenseId.trim();

    if (!trimmedOrg || !trimmedTenant) {
      setPipelinePhase("error");
      setFeedbackCode("REGISTRATION_INCOMPLETE");
      setFeedbackError(
        "Organization name and Tenant / Workspace ID are required before cryptographic license verification.",
      );
      return;
    }

    if (inputMode === "key_string") {
      const check = validateSignedLicenseKeyFormat(signedKeyString);
      if (!check.validFormat) {
        setPipelinePhase("error");
        setFeedbackCode("MALFORMED_KEY");
        setFeedbackError(check.error ?? "Malformed Ed25519 signed key string.");
        return;
      }
    } else {
      if (!trimmedLicenseId) {
        setPipelinePhase("error");
        setFeedbackCode("REGISTRATION_INCOMPLETE");
        setFeedbackError("License ID is required when verifying structured license claims.");
        return;
      }
      if (!/^[0-9a-fA-F]{128}$/.test(signatureHex.trim())) {
        setPipelinePhase("error");
        setFeedbackCode("INVALID_SIGNATURE_FORMAT");
        setFeedbackError("Ed25519 signature must be a 128-character hexadecimal string (64 bytes).");
        return;
      }
    }

    // Step 2: Asynchronous server-side Ed25519 signature & claims verification (dedicated per-request deadline)
    setPipelinePhase("verifying_ed25519");
    const verifyController = new AbortController();
    const verifyTimer = window.setTimeout(() => verifyController.abort(), 5000);

    try {
      const verifyPayload =
        inputMode === "key_string"
          ? {
              signed_key_string: signedKeyString.trim(),
              organization: trimmedOrg,
              tenant_id: trimmedTenant,
              license_id: trimmedLicenseId || undefined,
              initialize_hooks: false,
            }
          : {
              claims: {
                license_id: trimmedLicenseId,
                tenant_id: trimmedTenant,
                organization: trimmedOrg,
                plan_tier: planTier.trim() || "FaultPlane Enterprise Metered",
                quota_loops: Number(quotaLoops) || 5_000_000,
                issued_at: issuedAt.trim(),
                expires_at: expiresAt.trim(),
                hardware_fingerprint: hardwareFingerprint.trim() || "*",
              },
              signature_hex: signatureHex.trim(),
              organization: trimmedOrg,
              tenant_id: trimmedTenant,
              license_id: trimmedLicenseId,
              initialize_hooks: false,
            };

      const verifyRes = await fetch("/api/onboarding/license", {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        signal: verifyController.signal,
        body: JSON.stringify({ action: "verify", payload: verifyPayload }),
      });

      const verifyData = (await verifyRes.json().catch(() => null)) as
        | (Partial<OnboardingLicenseSnapshot> & { error?: string })
        | null;

      if (verifyRes.status === 408 || verifyRes.status === 504) {
        const msg =
          verifyData?.error ?? "Verification timed out waiting for the Go daemon. Sub-kernel hooks remain locked.";
        syncSnapshot({ connected: false, snapshot: null, error: msg });
        setPipelinePhase("timeout");
        setFeedbackCode("TIMEOUT");
        setFeedbackError(msg);
        void fetchStatus();
        return;
      }

      if (!verifyRes.ok || !verifyData?.license?.verified) {
        if (verifyData?.license && verifyData?.data_plane) {
          syncSnapshot({
            connected: true,
            snapshot: {
              license: verifyData.license,
              data_plane: verifyData.data_plane,
              observed_at: verifyData.observed_at ?? new Date().toISOString(),
            },
          });
        } else {
          syncSnapshot({
            connected: false,
            snapshot: null,
            error: verifyData?.error ?? `License verification failed (HTTP ${verifyRes.status}).`,
          });
        }
        setPipelinePhase("error");
        setFeedbackCode(verifyData?.license?.status ?? `HTTP_${verifyRes.status}`);
        setFeedbackError(
          verifyData?.error ??
            verifyData?.license?.message ??
            `Ed25519 license verification failed (HTTP ${verifyRes.status}). Sub-kernel hooks remain locked.`,
        );
        return;
      }

      if (mutationGen !== requestGenerationRef.current) return;

      // Update intermediate verified snapshot (hooks still locked until step 3 runs)
      let latestSnapshot: OnboardingLicenseSnapshot = {
        license: verifyData.license,
        data_plane: verifyData.data_plane!,
        observed_at: verifyData.observed_at ?? new Date().toISOString(),
      };
      syncSnapshot({ connected: true, snapshot: latestSnapshot });

      if (!autoInitHooks) {
        setPipelinePhase("idle");
        setFeedbackSuccess(
          "Ed25519 license verified. Click 'Initialize Sub-Kernel Hooks' when ready to lift deployment locks.",
        );
        return;
      }

      // Step 3: Initialize sub-kernel data-plane hooks with its own dedicated deadline
      setPipelinePhase("initializing_hooks");
      const initController = new AbortController();
      const initTimer = window.setTimeout(() => initController.abort(), 5000);
      try {
        const initRes = await fetch("/api/onboarding/license", {
          method: "POST",
          credentials: "same-origin",
          headers: { "Content-Type": "application/json" },
          signal: initController.signal,
          body: JSON.stringify({ action: "initialize_hooks", payload: {} }),
        });

        const initData = (await initRes.json().catch(() => null)) as
          | (Partial<OnboardingLicenseSnapshot> & { error?: string })
          | null;

        if (initRes.status === 408 || initRes.status === 504) {
          const msg =
            initData?.error ?? "Sub-kernel hook initialization timed out. Retry initialization cleanly.";
          syncSnapshot({ connected: false, snapshot: null, error: msg });
          setPipelinePhase("timeout");
          setFeedbackCode("TIMEOUT");
          setFeedbackError(msg);
          void fetchStatus();
          return;
        }

        if (!initRes.ok || !initData?.data_plane?.hooks_initialized) {
          if (initData?.license && initData?.data_plane) {
            syncSnapshot({
              connected: true,
              snapshot: {
                license: initData.license,
                data_plane: initData.data_plane,
                observed_at: initData.observed_at ?? new Date().toISOString(),
              },
            });
          } else {
            syncSnapshot({
              connected: false,
              snapshot: null,
              error: initData?.error ?? "Sub-kernel data-plane hooks remained locked after verification.",
            });
          }
          setPipelinePhase("error");
          setFeedbackCode(initData?.data_plane?.lock_reason ?? "DEPLOYMENT_LOCKED");
          setFeedbackError(
            initData?.error ?? "Sub-kernel data-plane hooks remained locked after verification.",
          );
          return;
        }

        latestSnapshot = {
          license: initData.license ?? latestSnapshot.license,
          data_plane: initData.data_plane,
          observed_at: initData.observed_at ?? new Date().toISOString(),
        };
        syncSnapshot({ connected: true, snapshot: latestSnapshot });
        setPipelinePhase("verified");
        setFeedbackSuccess(
          `Verified ${latestSnapshot.license.organization ?? trimmedOrg} (${latestSnapshot.license.license_id}) and initialized ${latestSnapshot.data_plane.hooks.length} sub-kernel data-plane hooks.`,
        );
      } catch (initErr) {
        const timedOut = isAbortError(initErr) || initController.signal.aborted;
        const msg = timedOut
          ? "Sub-kernel hook initialization timed out waiting for the Go daemon. Sub-kernel hooks remain locked; retry initialization."
          : extractErrorMessage(initErr, "Failed to initialize sub-kernel data-plane hooks.");
        syncSnapshot({ connected: false, snapshot: null, error: msg });
        setPipelinePhase(timedOut ? "timeout" : "error");
        setFeedbackCode(timedOut ? "TIMEOUT" : "NETWORK_ERROR");
        setFeedbackError(msg);
        if (timedOut) {
          void fetchStatus();
        }
      } finally {
        window.clearTimeout(initTimer);
      }
    } catch (err) {
      const timedOut = isAbortError(err) || verifyController.signal.aborted;
      const msg = timedOut
        ? "Cryptographic verification timed out waiting for the Go daemon. Sub-kernel hooks remain locked."
        : extractErrorMessage(err, "Failed to complete asynchronous license verification.");
      syncSnapshot({ connected: false, snapshot: null, error: msg });
      if (timedOut) {
        setPipelinePhase("timeout");
        setFeedbackCode("TIMEOUT");
        setFeedbackError(msg);
      } else {
        setPipelinePhase("error");
        setFeedbackCode("NETWORK_ERROR");
        setFeedbackError(msg);
      }
      void fetchStatus();
    } finally {
      window.clearTimeout(verifyTimer);
    }
  }

  async function handleSubmit(event: FormEvent) {
    event.preventDefault();
    await runVerificationFlow();
  }

  async function handleInitializeHooksOnly() {
    statusAbortRef.current?.abort();
    ++requestGenerationRef.current;

    setFeedbackError("");
    setFeedbackCode("");
    setFeedbackSuccess("");
    setPipelinePhase("initializing_hooks");

    const controller = new AbortController();
    const timer = window.setTimeout(() => controller.abort(), 5000);
    try {
      const res = await fetch("/api/onboarding/license", {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        signal: controller.signal,
        body: JSON.stringify({ action: "initialize_hooks", payload: {} }),
      });
      const data = (await res.json().catch(() => null)) as
        | (Partial<OnboardingLicenseSnapshot> & { error?: string })
        | null;

      if (res.status === 408 || res.status === 504) {
        const msg = data?.error ?? "Sub-kernel hook initialization timed out. Retry initialization cleanly.";
        syncSnapshot({ connected: false, snapshot: null, error: msg });
        setPipelinePhase("timeout");
        setFeedbackCode("TIMEOUT");
        setFeedbackError(msg);
        void fetchStatus();
        return;
      }

      if (!res.ok || !data?.data_plane?.hooks_initialized) {
        if (data?.license && data?.data_plane) {
          syncSnapshot({
            connected: true,
            snapshot: {
              license: data.license,
              data_plane: data.data_plane,
              observed_at: data.observed_at ?? new Date().toISOString(),
            },
          });
        } else {
          syncSnapshot({
            connected: false,
            snapshot: null,
            error: data?.error ?? "Sub-kernel hooks remained locked.",
          });
        }
        setPipelinePhase("error");
        setFeedbackCode(data?.data_plane?.lock_reason ?? "DEPLOYMENT_LOCKED");
        setFeedbackError(data?.error ?? "Sub-kernel hooks are locked until a valid Ed25519 license is verified.");
        return;
      }

      syncSnapshot({
        connected: true,
        snapshot: {
          license: data.license!,
          data_plane: data.data_plane,
          observed_at: data.observed_at ?? new Date().toISOString(),
        },
      });
      setPipelinePhase("verified");
      setFeedbackSuccess("Sub-kernel data-plane hooks initialized under verified corporate license.");
    } catch (err) {
      const timedOut = isAbortError(err) || controller.signal.aborted;
      const msg = timedOut
        ? "Sub-kernel hook initialization timed out waiting for the Go daemon. Hooks remain locked."
        : extractErrorMessage(err, "Could not initialize sub-kernel hooks.");
      syncSnapshot({ connected: false, snapshot: null, error: msg });
      setPipelinePhase(timedOut ? "timeout" : "error");
      setFeedbackCode(timedOut ? "TIMEOUT" : "NETWORK_ERROR");
      setFeedbackError(msg);
      if (timedOut) {
        void fetchStatus();
      }
    } finally {
      window.clearTimeout(timer);
    }
  }

  async function handleRevokeActiveLicense() {
    statusAbortRef.current?.abort();
    ++requestGenerationRef.current;

    setRevoking(true);
    setFeedbackError("");
    setFeedbackSuccess("");
    try {
      const activeId = bridge?.connected ? bridge.snapshot.license.license_id : "";
      const res = await fetch("/api/onboarding/license", {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          action: "revoke",
          payload: {
            license_id: activeId || licenseId.trim() || undefined,
            reason: "Revoked via Corporate Licensing Verification Console",
          },
        }),
      });
      const data = (await res.json().catch(() => null)) as
        | (Partial<OnboardingLicenseSnapshot> & { error?: string })
        | null;
      if (!res.ok || !data?.license || !data?.data_plane) {
        setFeedbackError(data?.error ?? "Failed to revoke active corporate license.");
        return;
      }
      syncSnapshot({
        connected: true,
        snapshot: {
          license: data.license,
          data_plane: data.data_plane,
          observed_at: data.observed_at ?? new Date().toISOString(),
        },
      });
      setPipelinePhase("error");
      setFeedbackCode("REVOKED");
      setFeedbackError(data.license.message || "Corporate license revoked and sub-kernel hooks re-locked.");
    } catch (err) {
      setFeedbackError(err instanceof Error ? err.message : "Could not revoke license.");
    } finally {
      setRevoking(false);
    }
  }

  const snapshot = bridge?.connected ? bridge.snapshot : null;
  const license = snapshot?.license ?? null;
  const dataPlane = snapshot?.data_plane ?? null;
  const badge = getLicenseBadgeMeta(snapshot, pipelinePhase);
  const busy =
    pipelinePhase === "validating_registration" ||
    pipelinePhase === "verifying_ed25519" ||
    pipelinePhase === "initializing_hooks";

  const step1Done = pipelinePhase === "verifying_ed25519" || pipelinePhase === "initializing_hooks" || Boolean(license?.verified);
  const step2Done = pipelinePhase === "initializing_hooks" || Boolean(license?.verified);
  const step3Done = Boolean(license?.verified && dataPlane?.hooks_initialized);

  return (
    <section
      aria-labelledby="fp-corp-licensing-heading"
      className={`rounded-2xl border border-zinc-200 bg-white text-slate-900 shadow-sm dark:border-slate-800 dark:bg-slate-900 dark:text-slate-100 ${
        embeddedInModal ? "p-4 sm:p-5" : "p-5 sm:p-6"
      }`}
    >
      {/* Console Header */}
      <div className="flex flex-wrap items-start justify-between gap-3 border-b border-zinc-200 pb-4 dark:border-slate-800">
        <div className="space-y-1">
          <div className="flex flex-wrap items-center gap-2">
            <span className="inline-flex items-center gap-1.5 rounded-full bg-blue-50 px-2.5 py-0.5 text-[11px] font-bold tracking-wide text-blue-700 dark:bg-blue-950/70 dark:text-blue-300">
              <KeyRound size={12} aria-hidden="true" />
              ENTERPRISE DEPLOYMENT LOCK
            </span>
            <span
              className={`inline-flex items-center gap-1.5 rounded-full border px-2.5 py-0.5 font-mono text-[10px] font-bold ${badge.className}`}
            >
              {busy ? (
                <Loader2 size={11} className="animate-spin" aria-hidden="true" />
              ) : step3Done ? (
                <ShieldCheck size={11} aria-hidden="true" />
              ) : (
                <Lock size={11} aria-hidden="true" />
              )}
              {badge.label}
            </span>
          </div>
          <h2 id="fp-corp-licensing-heading" className="text-lg font-bold tracking-tight text-slate-900 dark:text-white">
            Corporate Licensing Verification Console
          </h2>
          <p className="text-xs text-slate-600 dark:text-slate-300">
            Validates Ed25519 signed corporate key strings and registration parameters asynchronously before unlocking sub-kernel data-plane hooks.
          </p>
        </div>

        <button
          type="button"
          onClick={() => void handleRefreshLockState()}
          disabled={loadingStatus || busy}
          className="inline-flex items-center gap-1.5 rounded-lg border border-zinc-300 bg-slate-50 px-3 py-1.5 text-xs font-semibold text-slate-700 transition hover:bg-slate-100 disabled:opacity-50 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-200 dark:hover:bg-slate-700"
        >
          <RefreshCw size={13} className={loadingStatus ? "animate-spin" : ""} aria-hidden="true" />
          {loadingStatus ? "Checking Daemon..." : "Refresh Lock State"}
        </button>
      </div>

      {/* Asynchronous 3-Stage Verification Pipeline */}
      <ol
        aria-label="Asynchronous cryptographic onboarding stages"
        className="mt-4 grid grid-cols-1 gap-2.5 sm:grid-cols-3"
      >
        <li
          className={`rounded-xl border p-3 text-xs transition ${
            pipelinePhase === "validating_registration"
              ? "border-blue-400 bg-blue-50/80 dark:border-blue-600 dark:bg-blue-950/50"
              : step1Done
                ? "border-emerald-300 bg-emerald-50/60 dark:border-emerald-800 dark:bg-emerald-950/40"
                : "border-zinc-200 bg-slate-50/70 dark:border-slate-800 dark:bg-slate-950/60"
          }`}
        >
          <div className="flex items-center justify-between gap-2 font-semibold text-slate-900 dark:text-slate-100">
            <span>1. Registration Claims</span>
            {pipelinePhase === "validating_registration" ? (
              <Loader2 size={13} className="animate-spin text-blue-600 dark:text-blue-400" aria-hidden="true" />
            ) : step1Done ? (
              <CheckCircle2 size={13} className="text-emerald-600 dark:text-emerald-400" aria-hidden="true" />
            ) : (
              <Lock size={13} className="text-slate-400" aria-hidden="true" />
            )}
          </div>
          <p className="mt-1 text-[11px] text-slate-600 dark:text-slate-400">
            Org, tenant workspace, key format &amp; expiration check.
          </p>
        </li>

        <li
          className={`rounded-xl border p-3 text-xs transition ${
            pipelinePhase === "verifying_ed25519"
              ? "border-blue-400 bg-blue-50/80 dark:border-blue-600 dark:bg-blue-950/50"
              : step2Done
                ? "border-emerald-300 bg-emerald-50/60 dark:border-emerald-800 dark:bg-emerald-950/40"
                : "border-zinc-200 bg-slate-50/70 dark:border-slate-800 dark:bg-slate-950/60"
          }`}
        >
          <div className="flex items-center justify-between gap-2 font-semibold text-slate-900 dark:text-slate-100">
            <span>2. Ed25519 Signature</span>
            {pipelinePhase === "verifying_ed25519" ? (
              <Loader2 size={13} className="animate-spin text-blue-600 dark:text-blue-400" aria-hidden="true" />
            ) : step2Done ? (
              <CheckCircle2 size={13} className="text-emerald-600 dark:text-emerald-400" aria-hidden="true" />
            ) : (
              <Lock size={13} className="text-slate-400" aria-hidden="true" />
            )}
          </div>
          <p className="mt-1 text-[11px] text-slate-600 dark:text-slate-400">
            Server-pinned public key verification &amp; revocation check.
          </p>
        </li>

        <li
          className={`rounded-xl border p-3 text-xs transition ${
            pipelinePhase === "initializing_hooks"
              ? "border-blue-400 bg-blue-50/80 dark:border-blue-600 dark:bg-blue-950/50"
              : step3Done
                ? "border-emerald-300 bg-emerald-50/60 dark:border-emerald-800 dark:bg-emerald-950/40"
                : "border-zinc-200 bg-slate-50/70 dark:border-slate-800 dark:bg-slate-950/60"
          }`}
        >
          <div className="flex items-center justify-between gap-2 font-semibold text-slate-900 dark:text-slate-100">
            <span>3. Data-Plane Hooks</span>
            {pipelinePhase === "initializing_hooks" ? (
              <Loader2 size={13} className="animate-spin text-blue-600 dark:text-blue-400" aria-hidden="true" />
            ) : step3Done ? (
              <Unlock size={13} className="text-emerald-600 dark:text-emerald-400" aria-hidden="true" />
            ) : (
              <Lock size={13} className="text-slate-400" aria-hidden="true" />
            )}
          </div>
          <p className="mt-1 text-[11px] text-slate-600 dark:text-slate-400">
            Initialize sub-kernel hooks strictly after cryptographic pass.
          </p>
        </li>
      </ol>

      {/* Honest Offline / Unconfigured Trust Banner */}
      {bridge && !bridge.connected && (
        <div
          role="status"
          className="mt-4 flex flex-wrap items-center justify-between gap-3 rounded-xl border border-amber-300 bg-amber-50 p-3.5 text-xs text-amber-950 dark:border-amber-800 dark:bg-amber-950/40 dark:text-amber-200"
        >
          <div className="flex items-start gap-2">
            <ShieldAlert size={15} className="mt-0.5 shrink-0 text-amber-700 dark:text-amber-300" aria-hidden="true" />
            <div>
              <strong className="block font-semibold">Go Daemon Offline — Sub-Kernel Hooks Remain Locked</strong>
              <span>
                {bridge.error} Enterprise data-plane hooks cannot bypass verification while the daemon is offline.
              </span>
            </div>
          </div>
        </div>
      )}

      {/* Async Verification Error / Timeout Alert */}
      {(pipelinePhase === "error" || pipelinePhase === "timeout") && feedbackError && (
        <div
          role="alert"
          className="mt-4 flex flex-wrap items-start justify-between gap-3 rounded-xl border border-rose-300 bg-rose-50 p-3.5 text-xs text-rose-950 dark:border-rose-800 dark:bg-rose-950/50 dark:text-rose-200"
        >
          <div className="flex items-start gap-2.5">
            <AlertTriangle size={16} className="mt-0.5 shrink-0 text-rose-600 dark:text-rose-400" aria-hidden="true" />
            <div>
              <div className="flex flex-wrap items-center gap-2">
                <strong className="font-semibold">
                  {pipelinePhase === "timeout" ? "Asynchronous Verification Timed Out" : "License Verification Blocked"}
                </strong>
                {feedbackCode && (
                  <code className="rounded bg-rose-100 px-1.5 py-0.5 font-mono text-[10px] font-bold text-rose-800 dark:bg-rose-900/70 dark:text-rose-200">
                    {feedbackCode}
                  </code>
                )}
              </div>
              <p className="mt-1">{feedbackError}</p>
            </div>
          </div>
          <button
            type="button"
            onClick={() => void runVerificationFlow()}
            disabled={busy}
            className="inline-flex items-center gap-1.5 rounded-lg border border-rose-300 bg-white px-3 py-1.5 text-xs font-semibold text-rose-800 hover:bg-rose-100 disabled:opacity-50 dark:border-rose-700 dark:bg-slate-900 dark:text-rose-200 dark:hover:bg-rose-950"
          >
            <RotateCcw size={12} aria-hidden="true" />
            Retry Verification
          </button>
        </div>
      )}

      {/* Verification Success Banner */}
      {feedbackSuccess && license?.verified && (
        <div
          role="status"
          className="mt-4 flex flex-wrap items-center justify-between gap-3 rounded-xl border border-emerald-300 bg-emerald-50 p-3.5 text-xs text-emerald-950 dark:border-emerald-800 dark:bg-emerald-950/50 dark:text-emerald-200"
        >
          <div className="flex items-start gap-2">
            <ShieldCheck size={16} className="mt-0.5 shrink-0 text-emerald-700 dark:text-emerald-300" aria-hidden="true" />
            <div>
              <strong className="block font-semibold">
                {step3Done
                  ? "Corporate Ed25519 License Active"
                  : "Ed25519 License Verified — Hooks Standby"}
              </strong>
              <span>{feedbackSuccess}</span>
            </div>
          </div>
        </div>
      )}

      {/* Main Responsive Two-Column Console */}
      <div className="mt-4 grid grid-cols-1 gap-4 lg:grid-cols-12">
        {/* Left: Registration Parameters & Key Input */}
        <form onSubmit={(e) => void handleSubmit(e)} className="space-y-3 lg:col-span-7">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="text-xs font-semibold text-slate-700 dark:text-slate-200">
              Credential Input Mode
            </span>
            <div className="inline-flex rounded-lg border border-zinc-200 bg-slate-100 p-0.5 dark:border-slate-700 dark:bg-slate-950">
              <button
                type="button"
                onClick={() => setInputMode("key_string")}
                className={`rounded-md px-2.5 py-1 text-[11px] font-semibold transition ${
                  inputMode === "key_string"
                    ? "bg-white text-slate-900 shadow-xs dark:bg-slate-800 dark:text-white"
                    : "text-slate-600 hover:text-slate-900 dark:text-slate-400 dark:hover:text-slate-200"
                }`}
              >
                Signed Key String (FPLIC1)
              </button>
              <button
                type="button"
                onClick={() => setInputMode("structured")}
                className={`rounded-md px-2.5 py-1 text-[11px] font-semibold transition ${
                  inputMode === "structured"
                    ? "bg-white text-slate-900 shadow-xs dark:bg-slate-800 dark:text-white"
                    : "text-slate-600 hover:text-slate-900 dark:text-slate-400 dark:hover:text-slate-200"
                }`}
              >
                Claims + Signature Hex
              </button>
            </div>
          </div>

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <div>
              <label htmlFor="fp-console-org" className="block text-xs font-semibold text-slate-700 dark:text-slate-200">
                Corporate Organization *
              </label>
              <input
                id="fp-console-org"
                type="text"
                value={organization}
                onChange={(e) => setOrganizationOverride(e.target.value)}
                placeholder="Acme Enterprise AI"
                className="mt-1 w-full rounded-lg border border-zinc-300 bg-slate-50 px-3 py-2 text-xs text-slate-900 placeholder:text-slate-400 focus:border-blue-500 focus:outline-none dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100 dark:placeholder:text-slate-500"
              />
            </div>

            <div>
              <label htmlFor="fp-console-tenant" className="block text-xs font-semibold text-slate-700 dark:text-slate-200">
                Tenant / Workspace ID *
              </label>
              <input
                id="fp-console-tenant"
                type="text"
                value={tenantId}
                onChange={(e) => setTenantIdOverride(e.target.value)}
                placeholder="org-acme-prod"
                className="mt-1 w-full rounded-lg border border-zinc-300 bg-slate-50 px-3 py-2 font-mono text-xs text-slate-900 placeholder:text-slate-400 focus:border-blue-500 focus:outline-none dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100 dark:placeholder:text-slate-500"
              />
            </div>
          </div>

          {inputMode === "key_string" ? (
            <div className="space-y-3">
              <div>
                <label htmlFor="fp-console-key-string" className="block text-xs font-semibold text-slate-700 dark:text-slate-200">
                  Corporate Ed25519 Signed Key String (<code>FPLIC1.&lt;claims&gt;.&lt;sig&gt;</code>)
                </label>
                <textarea
                  id="fp-console-key-string"
                  rows={2}
                  value={signedKeyString}
                  onChange={(e) => setSignedKeyString(e.target.value)}
                  placeholder="FPLIC1.eyJsaWNlbnNlX2lkIjoiLi4uIn0.c2lnbmF0dXJlLi4u"
                  className="mt-1 w-full rounded-lg border border-zinc-300 bg-slate-50 px-3 py-2 font-mono text-xs text-slate-900 placeholder:text-slate-400 focus:border-blue-500 focus:outline-none dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100 dark:placeholder:text-slate-500"
                />
              </div>

              <div>
                <label htmlFor="fp-console-license-id-opt" className="block text-xs font-semibold text-slate-700 dark:text-slate-200">
                  Expected License ID (optional cross-check)
                </label>
                <input
                  id="fp-console-license-id-opt"
                  type="text"
                  value={licenseId}
                  onChange={(e) => setLicenseId(e.target.value)}
                  placeholder="LIC-ENT-2026-01"
                  className="mt-1 w-full rounded-lg border border-zinc-300 bg-slate-50 px-3 py-2 font-mono text-xs text-slate-900 placeholder:text-slate-400 focus:border-blue-500 focus:outline-none dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100 dark:placeholder:text-slate-500"
                />
              </div>
            </div>
          ) : (
            <div className="space-y-3">
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <div>
                  <label htmlFor="fp-console-lic-id" className="block text-xs font-semibold text-slate-700 dark:text-slate-200">
                    License ID *
                  </label>
                  <input
                    id="fp-console-lic-id"
                    type="text"
                    value={licenseId}
                    onChange={(e) => setLicenseId(e.target.value)}
                    placeholder="LIC-ENT-2026-01"
                    className="mt-1 w-full rounded-lg border border-zinc-300 bg-slate-50 px-3 py-2 font-mono text-xs text-slate-900 dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
                  />
                </div>
                <div>
                  <label htmlFor="fp-console-tier" className="block text-xs font-semibold text-slate-700 dark:text-slate-200">
                    Plan Tier
                  </label>
                  <input
                    id="fp-console-tier"
                    type="text"
                    value={planTier}
                    onChange={(e) => setPlanTier(e.target.value)}
                    className="mt-1 w-full rounded-lg border border-zinc-300 bg-slate-50 px-3 py-2 text-xs text-slate-900 dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
                  />
                </div>
                <div>
                  <label htmlFor="fp-console-expires" className="block text-xs font-semibold text-slate-700 dark:text-slate-200">
                    Expires At (RFC3339)
                  </label>
                  <input
                    id="fp-console-expires"
                    type="text"
                    value={expiresAt}
                    onChange={(e) => setExpiresAt(e.target.value)}
                    className="mt-1 w-full rounded-lg border border-zinc-300 bg-slate-50 px-3 py-2 font-mono text-xs text-slate-900 dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
                  />
                </div>
                <div>
                  <label htmlFor="fp-console-quota" className="block text-xs font-semibold text-slate-700 dark:text-slate-200">
                    Quota Loops
                  </label>
                  <input
                    id="fp-console-quota"
                    type="text"
                    value={quotaLoops}
                    onChange={(e) => setQuotaLoops(e.target.value)}
                    className="mt-1 w-full rounded-lg border border-zinc-300 bg-slate-50 px-3 py-2 font-mono text-xs text-slate-900 dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
                  />
                </div>
              </div>
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <div>
                  <label htmlFor="fp-console-issued-at" className="block text-xs font-semibold text-slate-700 dark:text-slate-200">
                    Issued At (RFC3339, if signed)
                  </label>
                  <input
                    id="fp-console-issued-at"
                    type="text"
                    value={issuedAt}
                    onChange={(e) => setIssuedAt(e.target.value)}
                    placeholder="2026-12-30T14:53:42Z (optional)"
                    className="mt-1 w-full rounded-lg border border-zinc-300 bg-slate-50 px-3 py-2 font-mono text-xs text-slate-900 placeholder:text-slate-400 dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100 dark:placeholder:text-slate-500"
                  />
                </div>
                <div>
                  <label htmlFor="fp-console-fp" className="block text-xs font-semibold text-slate-700 dark:text-slate-200">
                    Bound Host Fingerprint (or <code>*</code>)
                  </label>
                  <input
                    id="fp-console-fp"
                    type="text"
                    value={hardwareFingerprint}
                    onChange={(e) => setHardwareFingerprint(e.target.value)}
                    className="mt-1 w-full rounded-lg border border-zinc-300 bg-slate-50 px-3 py-2 font-mono text-xs text-slate-900 dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
                  />
                </div>
              </div>
              <div>
                <label htmlFor="fp-console-sig" className="block text-xs font-semibold text-slate-700 dark:text-slate-200">
                  Ed25519 Signature Hex (128 chars) *
                </label>
                <input
                  id="fp-console-sig"
                  type="text"
                  value={signatureHex}
                  onChange={(e) => setSignatureHex(e.target.value)}
                  placeholder="64-byte hex-encoded Ed25519 signature"
                  className="mt-1 w-full rounded-lg border border-zinc-300 bg-slate-50 px-3 py-2 font-mono text-xs text-slate-900 dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
                />
              </div>
            </div>
          )}

          {/* Honest Cryptographic Engine & Trust Disclosure */}
          <div className="rounded-xl border border-zinc-200 bg-slate-50/80 p-3 text-[11px] text-slate-600 dark:border-slate-800 dark:bg-slate-950/70 dark:text-slate-300">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="font-semibold text-slate-800 dark:text-slate-100">
                Server Trust Root ({license?.issuer_key_configured ? "Pinned" : "Unconfigured"})
              </span>
              <code className="font-mono text-[10px] text-blue-700 dark:text-blue-300">
                {license?.issuer_key_configured
                  ? `FAULTPLANE_LICENSE_PUBLIC_KEY · ${license.pinned_public_key_hash ?? "active"}`
                  : "FAULTPLANE_LICENSE_PUBLIC_KEY unset (fail closed)"}
              </code>
            </div>
            <p className="mt-1">
              Verification uses software <code>crypto/ed25519</code> against the server-pinned public key (non-enclave; no hardware attestation claimed, and no private keys exist in browser code).
            </p>
          </div>

          <label className="flex items-center gap-2 text-xs text-slate-700 dark:text-slate-300">
            <input
              type="checkbox"
              checked={autoInitHooks}
              onChange={(e) => setAutoInitHooks(e.target.checked)}
              className="rounded border-zinc-300 accent-blue-600"
            />
            <span>Automatically initialize sub-kernel data-plane hooks once signature verifies</span>
          </label>

          <div className="flex flex-wrap items-center gap-2.5 pt-1">
            <button
              type="submit"
              disabled={busy}
              className="fp-cta-solid inline-flex items-center gap-2 rounded-xl bg-blue-600 px-4 py-2 text-xs font-semibold shadow-xs transition hover:bg-blue-700 disabled:opacity-60"
            >
              {busy ? (
                <Loader2 size={14} className="animate-spin" aria-hidden="true" />
              ) : (
                <ShieldCheck size={14} aria-hidden="true" />
              )}
              {busy ? "Verifying Corporate License..." : "Verify License & Unlock Hooks"}
            </button>

            {license?.verified && !dataPlane?.hooks_initialized && (
              <button
                type="button"
                onClick={() => void handleInitializeHooksOnly()}
                disabled={busy}
                className="fp-cta-solid inline-flex items-center gap-1.5 rounded-xl bg-emerald-600 px-3.5 py-2 text-xs font-semibold transition hover:bg-emerald-700 disabled:opacity-50"
              >
                <Unlock size={13} aria-hidden="true" />
                Initialize Sub-Kernel Hooks
              </button>
            )}

            {license?.verified && (
              <button
                type="button"
                onClick={() => void handleRevokeActiveLicense()}
                disabled={busy || revoking}
                className="inline-flex items-center gap-1.5 rounded-xl border border-rose-300 bg-rose-50 px-3 py-2 text-xs font-semibold text-rose-800 transition hover:bg-rose-100 disabled:opacity-50 dark:border-rose-800 dark:bg-rose-950/50 dark:text-rose-200 dark:hover:bg-rose-900/50"
              >
                <ShieldOff size={13} aria-hidden="true" />
                {revoking ? "Revoking..." : "Revoke License"}
              </button>
            )}
          </div>
        </form>

        {/* Right: Sub-Kernel Data-Plane Deployment Lock Status */}
        <div className="space-y-3 rounded-xl border border-zinc-200 bg-slate-50/70 p-4 dark:border-slate-800 dark:bg-slate-950/70 lg:col-span-5">
          <div className="flex items-center justify-between gap-2">
            <div className="flex items-center gap-2">
              <Cpu size={15} className={step3Done ? "text-emerald-600 dark:text-emerald-400" : "text-slate-500"} aria-hidden="true" />
              <h3 className="text-sm font-semibold text-slate-900 dark:text-white">
                Sub-Kernel Data-Plane Locks
              </h3>
            </div>
            <span className="font-mono text-[10px] font-bold text-slate-500 dark:text-slate-400">
              {dataPlane?.runtime_platform ?? "host/pending"}
            </span>
          </div>

          <dl className="grid grid-cols-2 gap-2 rounded-lg border border-zinc-200 bg-white p-3 text-[11px] dark:border-slate-800 dark:bg-slate-900">
            <div>
              <dt className="text-slate-500 dark:text-slate-400">Lock Gate</dt>
              <dd className={`mt-0.5 font-mono font-bold ${step3Done ? "text-emerald-700 dark:text-emerald-400" : "text-rose-700 dark:text-rose-300"}`}>
                {step3Done ? "UNLOCKED" : "LOCKED"}
              </dd>
            </div>
            <div>
              <dt className="text-slate-500 dark:text-slate-400">License State</dt>
              <dd className="mt-0.5 truncate font-mono font-semibold text-slate-900 dark:text-slate-100">
                {license?.status ?? "UNPROVISIONED"}
              </dd>
            </div>
            <div>
              <dt className="text-slate-500 dark:text-slate-400">Node Fingerprint</dt>
              <dd className="mt-0.5 truncate font-mono text-blue-700 dark:text-blue-300">
                {license?.hardware_fingerprint ?? "Pending daemon"}
              </dd>
            </div>
            <div>
              <dt className="text-slate-500 dark:text-slate-400">Crypto Engine</dt>
              <dd className="mt-0.5 truncate font-mono text-slate-700 dark:text-slate-200">
                Software Ed25519
              </dd>
            </div>
          </dl>

          <ul className="space-y-2" aria-label="Sub-kernel hook deployment states">
            {(dataPlane?.hooks ?? [
              {
                id: "l4_cas_wire_tap",
                name: "Layer 4 CAS Wire Metering & Shunt Guard",
                subsystem: "go_l4_dataplane",
                initialized: false,
                locked: true,
                status: "LOCKED",
                note: "Blocked until corporate Ed25519 license verifies.",
              },
              {
                id: "ebpf_sockmap_failover",
                name: "Sub-Kernel Sockmap Fast-Failover Hook",
                subsystem: "ebpf_sockmap",
                initialized: false,
                locked: true,
                status: "LOCKED",
                note: "Blocked until corporate Ed25519 license verifies.",
              },
              {
                id: "checkpoint_ring_guard",
                name: "Volatile Context Ring-Buffer Guard",
                subsystem: "checkpoint_dataplane",
                initialized: false,
                locked: true,
                status: "LOCKED",
                note: "Blocked until corporate Ed25519 license verifies.",
              },
            ]).map((hook) => (
              <li
                key={hook.id}
                className="rounded-lg border border-zinc-200 bg-white p-2.5 text-xs dark:border-slate-800 dark:bg-slate-900"
              >
                <div className="flex items-center justify-between gap-2">
                  <span className="font-semibold text-slate-900 dark:text-slate-100">{hook.name}</span>
                  <span
                    className={`shrink-0 rounded-full px-2 py-0.5 font-mono text-[10px] font-bold ${
                      hook.initialized
                        ? "bg-emerald-50 text-emerald-700 dark:bg-emerald-950/60 dark:text-emerald-300"
                        : "bg-slate-100 text-slate-700 dark:bg-slate-800 dark:text-slate-300"
                    }`}
                  >
                    {hook.status}
                  </span>
                </div>
                <p className="mt-1 text-[11px] text-slate-500 dark:text-slate-400">{hook.note}</p>
              </li>
            ))}
          </ul>

          {dataPlane?.recent_events && dataPlane.recent_events.length > 0 && (
            <div className="border-t border-zinc-200 pt-2.5 dark:border-slate-800">
              <p className="text-[11px] font-semibold text-slate-600 dark:text-slate-300">
                Recent Lock Audit Events
              </p>
              <ul className="mt-1.5 space-y-1">
                {dataPlane.recent_events.slice(0, 3).map((ev, index) => (
                  <li key={`${ev.timestamp}-${index}`} className="font-mono text-[10px] text-slate-500 dark:text-slate-400">
                    [{ev.outcome}] {ev.reason}
                  </li>
                ))}
              </ul>
            </div>
          )}
        </div>
      </div>
    </section>
  );
}
