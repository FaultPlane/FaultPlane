import { NextResponse } from "next/server";
import {
  authorizeBillingBridge,
  type BillingBridgeContext,
  BILLING_FETCH_TIMEOUT_MS,
  buildDaemonHeaders,
  readBodyTextWithLimit,
} from "@/lib/billingServer";
import type { OnboardingLicenseSnapshot } from "@/lib/onboardingLicenseTypes";

export const dynamic = "force-dynamic";

const MAX_ONBOARDING_BODY_BYTES = 64 * 1024;
const VERIFY_TIMEOUT_MS = 4000;
const OPERATOR_ROLES = new Set(["admin", "operator", "owner", "super_admin"]);

type OnboardingActionKind = "verify" | "initialize_hooks" | "revoke";

const ACTION_PATHS: Record<OnboardingActionKind, string> = {
  verify: "/api/onboarding/license/verify",
  initialize_hooks: "/api/onboarding/hooks/initialize",
  revoke: "/api/onboarding/license/revoke",
};

function isPlainRecord(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === "object" && !Array.isArray(value);
}

function timingSafeEqualString(a: string, b: string): boolean {
  const enc = new TextEncoder();
  const ab = enc.encode(a);
  const bb = enc.encode(b);
  if (ab.length !== bb.length || ab.length === 0) return false;
  let diff = 0;
  for (let i = 0; i < ab.length; i++) {
    diff |= ab[i] ^ bb[i];
  }
  return diff === 0;
}

function extractCallerBillingAdminToken(request: Request): string {
  const direct = request.headers.get("x-faultplane-billing-admin-token")?.trim();
  if (direct) return direct;
  const authHeader = request.headers.get("authorization") ?? "";
  const parts = authHeader.trim().split(/\s+/);
  if (parts.length === 2 && parts[0].toLowerCase() === "bearer") {
    return parts[1];
  }
  return "";
}

function expectedRequestOrigin(request: Request): string | null {
  try {
    const parsedUrl = new URL(request.url);
    const forwardedHost = request.headers.get("x-forwarded-host")?.split(",")[0]?.trim();
    const hostHeader = forwardedHost || request.headers.get("host")?.trim();
    const forwardedProto = request.headers.get("x-forwarded-proto")?.split(",")[0]?.trim();
    const protocol = forwardedProto ? `${forwardedProto}:` : parsedUrl.protocol;
    if (hostHeader) {
      return `${protocol}//${hostHeader}`;
    }
    return parsedUrl.origin;
  } catch {
    return null;
  }
}

function hasSameOriginRevokeProtection(request: Request): boolean {
  const configuredToken = process.env.FAULTPLANE_BILLING_ADMIN_TOKEN?.trim() ?? "";
  const callerToken = extractCallerBillingAdminToken(request);
  if (configuredToken && callerToken && timingSafeEqualString(callerToken, configuredToken)) {
    return true;
  }

  const secFetchSite = request.headers.get("sec-fetch-site")?.trim().toLowerCase();
  if (secFetchSite && secFetchSite !== "same-origin" && secFetchSite !== "none") {
    return false;
  }

  const expectedOrigin = expectedRequestOrigin(request);
  if (!expectedOrigin) {
    return false;
  }

  const originHeader = request.headers.get("origin")?.trim();
  if (originHeader) {
    try {
      return new URL(originHeader).origin === expectedOrigin;
    } catch {
      return false;
    }
  }

  const refererHeader = request.headers.get("referer")?.trim();
  if (refererHeader) {
    try {
      return new URL(refererHeader).origin === expectedOrigin;
    } catch {
      return false;
    }
  }

  return false;
}

function isAuthorizedRevokeOperator(
  request: Request,
  auth: Extract<BillingBridgeContext, { authorized: true }>,
): boolean {
  const configuredToken = process.env.FAULTPLANE_BILLING_ADMIN_TOKEN?.trim() ?? "";
  const callerToken = extractCallerBillingAdminToken(request);
  if (configuredToken && callerToken && timingSafeEqualString(callerToken, configuredToken)) {
    return true;
  }

  // Only allow unauthenticated loopback dev mode when no Supabase user session is active.
  if (auth.isLocal && !auth.user) {
    return true;
  }

  if (!auth.user) {
    return false;
  }

  // Check server-controlled Supabase app_metadata roles (never user_metadata).
  const appMeta = isPlainRecord(auth.user.app_metadata) ? auth.user.app_metadata : null;
  if (appMeta) {
    if (typeof appMeta.role === "string" && OPERATOR_ROLES.has(appMeta.role.trim().toLowerCase())) {
      return true;
    }
    if (
      Array.isArray(appMeta.roles) &&
      appMeta.roles.some(
        (role) => typeof role === "string" && OPERATOR_ROLES.has(role.trim().toLowerCase()),
      )
    ) {
      return true;
    }
  }

  const adminUserIds = (
    process.env.FAULTPLANE_ONBOARDING_ADMIN_USER_IDS ??
    process.env.FAULTPLANE_ADMIN_USER_IDS ??
    ""
  )
    .split(",")
    .map((v) => v.trim())
    .filter(Boolean);
  if (adminUserIds.includes(auth.user.id)) {
    return true;
  }

  const adminEmails = (
    process.env.FAULTPLANE_ONBOARDING_ADMIN_EMAILS ??
    process.env.FAULTPLANE_ADMIN_EMAILS ??
    ""
  )
    .split(",")
    .map((v) => v.trim().toLowerCase())
    .filter(Boolean);
  if (auth.user.email && adminEmails.includes(auth.user.email.trim().toLowerCase())) {
    return true;
  }

  return false;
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

  if (!isPlainRecord(payload)) {
    return NextResponse.json(
      { error: "Onboarding license action payload must be a JSON object." },
      { status: 400 },
    );
  }

  if (action === "revoke") {
    if (!hasSameOriginRevokeProtection(request)) {
      return NextResponse.json(
        { error: "Same-origin request verification failed for license revocation." },
        { status: 403, headers: { "Cache-Control": "no-store" } },
      );
    }
    if (!isAuthorizedRevokeOperator(request, auth)) {
      return NextResponse.json(
        { error: "Administrator or operator authorization is required to revoke a corporate license." },
        { status: 403, headers: { "Cache-Control": "no-store" } },
      );
    }
    if (
      payload.license_id !== undefined &&
      (typeof payload.license_id !== "string" || payload.license_id.trim().length === 0)
    ) {
      return NextResponse.json(
        { error: "Revocation license_id must be a non-empty string when provided." },
        { status: 400 },
      );
    }
    if (payload.reason !== undefined && typeof payload.reason !== "string") {
      return NextResponse.json(
        { error: "Revocation reason must be a string when provided." },
        { status: 400 },
      );
    }
  }

  const forwardPayload = payload;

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
