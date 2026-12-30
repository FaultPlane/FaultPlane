import { NextResponse } from "next/server";
import {
  authorizeBillingBridge,
  BILLING_FETCH_TIMEOUT_MS,
  buildDaemonHeaders,
  readBodyTextWithLimit,
} from "@/lib/billingServer";
import type { OnboardingLicenseSnapshot } from "@/lib/onboardingLicenseTypes";

export const dynamic = "force-dynamic";

const MAX_ONBOARDING_BODY_BYTES = 64 * 1024;
const VERIFY_TIMEOUT_MS = 4000;

type OnboardingActionKind = "verify" | "initialize_hooks" | "revoke";

const ACTION_PATHS: Record<OnboardingActionKind, string> = {
  verify: "/api/onboarding/license/verify",
  initialize_hooks: "/api/onboarding/hooks/initialize",
  revoke: "/api/onboarding/license/revoke",
};

function isPlainRecord(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === "object" && !Array.isArray(value);
}

export async function GET(request: Request) {
  const auth = await authorizeBillingBridge(request);
  if (!auth.authorized) return auth.response;

  if (!auth.daemonOrigin) {
    return NextResponse.json(
      {
        connected: false,
        snapshot: null,
        error: "No FaultPlane Go daemon endpoint is configured (set FAULTPLANE_DAEMON_URL or run locally).",
      },
      { headers: { "Cache-Control": "no-store" } },
    );
  }

  const controller = new AbortController();
  const timeout = setTimeout(() => controller.abort(), BILLING_FETCH_TIMEOUT_MS);

  try {
    const headers = buildDaemonHeaders();
    const response = await fetch(`${auth.daemonOrigin}/api/onboarding/license/status`, {
      cache: "no-store",
      redirect: "error",
      signal: controller.signal,
      ...(Object.keys(headers).length > 0 ? { headers } : {}),
    });

    if (!response.ok) {
      return NextResponse.json(
        {
          connected: false,
          snapshot: null,
          error: `Go daemon onboarding license endpoint returned HTTP ${response.status}.`,
        },
        { headers: { "Cache-Control": "no-store" } },
      );
    }

    const snapshot = (await response.json()) as OnboardingLicenseSnapshot;
    return NextResponse.json(
      { connected: true, snapshot },
      { headers: { "Cache-Control": "no-store" } },
    );
  } catch (err) {
    const timedOut = controller.signal.aborted || (err instanceof Error && err.name === "AbortError");
    return NextResponse.json(
      {
        connected: false,
        snapshot: null,
        error: timedOut
          ? "Timed out waiting for FaultPlane Go daemon license status."
          : "Could not reach the configured FaultPlane Go daemon endpoint.",
      },
      { headers: { "Cache-Control": "no-store" } },
    );
  } finally {
    clearTimeout(timeout);
  }
}

export async function POST(request: Request) {
  const auth = await authorizeBillingBridge(request);
  if (!auth.authorized) return auth.response;

  if (!auth.daemonOrigin) {
    return NextResponse.json(
      { error: "Connect a FaultPlane Go daemon before verifying corporate Ed25519 licenses." },
      { status: 503, headers: { "Cache-Control": "no-store" } },
    );
  }

  const bodyResult = await readBodyTextWithLimit(request, MAX_ONBOARDING_BODY_BYTES);
  if (!bodyResult.ok) return bodyResult.response;

  let body: unknown;
  try {
    body = JSON.parse(bodyResult.text);
  } catch {
    return NextResponse.json({ error: "Invalid JSON payload." }, { status: 400 });
  }

  if (!isPlainRecord(body)) {
    return NextResponse.json({ error: "Request body must be a JSON object." }, { status: 400 });
  }

  const { action, payload } = body;
  if (action !== "verify" && action !== "initialize_hooks" && action !== "revoke") {
    return NextResponse.json({ error: "Unsupported onboarding license action." }, { status: 400 });
  }

  if (action === "verify" && !isPlainRecord(payload)) {
    return NextResponse.json({ error: "License verification payload must be a JSON object." }, { status: 400 });
  }

  const forwardPayload = isPlainRecord(payload) ? payload : {};

  const controller = new AbortController();
  const timeout = setTimeout(() => controller.abort(), VERIFY_TIMEOUT_MS);

  try {
    const response = await fetch(`${auth.daemonOrigin}${ACTION_PATHS[action]}`, {
      method: "POST",
      cache: "no-store",
      redirect: "error",
      signal: controller.signal,
      headers: buildDaemonHeaders({ "Content-Type": "application/json" }),
      body: JSON.stringify(forwardPayload),
    });

    const data = await response.json().catch(() => null);
    return NextResponse.json(data ?? { error: "Unexpected daemon response." }, {
      status: response.status,
      headers: { "Cache-Control": "no-store" },
    });
  } catch (err) {
    const timedOut = controller.signal.aborted || (err instanceof Error && err.name === "AbortError");
    return NextResponse.json(
      {
        error: timedOut
          ? "Verification timed out while waiting for the Go daemon. Sub-kernel hooks remain locked; retry when ready."
          : "Failed to reach FaultPlane Go daemon for license verification.",
      },
      { status: timedOut ? 504 : 503, headers: { "Cache-Control": "no-store" } },
    );
  } finally {
    clearTimeout(timeout);
  }
}
