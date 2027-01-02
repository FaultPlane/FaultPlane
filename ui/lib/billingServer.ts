import { NextResponse } from "next/server";
import type { User } from "@supabase/supabase-js";
import { isLocalDevelopmentHost } from "@/lib/auth/localDevelopment";
import { requireApiUser } from "@/lib/auth/requireAuth";
import { getSupabaseConfig } from "@/lib/supabase/config";

const LOCAL_DAEMON_ORIGIN = "http://127.0.0.1:8080";
export const BILLING_FETCH_TIMEOUT_MS = 2000;

export type BillingBridgeContext =
  | { authorized: true; daemonOrigin: string | null; isLocal: boolean; user?: User }
  | { authorized: false; response: NextResponse };

function isLoopbackAddress(raw: string): boolean {
  const cleaned = raw.trim().replace(/^\[|\]$/g, "");
  return (
    cleaned === "127.0.0.1" ||
    cleaned === "::1" ||
    cleaned === "::ffff:127.0.0.1" ||
    cleaned === "localhost"
  );
}

function isLoopbackOriginValue(raw: string): boolean {
  try {
    const parsed = new URL(raw);
    return (
      (parsed.protocol === "http:" || parsed.protocol === "https:") &&
      (parsed.hostname === "localhost" ||
        parsed.hostname === "127.0.0.1" ||
        parsed.hostname === "[::1]" ||
        parsed.hostname === "::1")
    );
  } catch {
    return false;
  }
}

function hasUntrustedForwardingHeaders(request: Request): boolean {
  if (request.headers.has("x-forwarded-for")) {
    const xff = request.headers.get("x-forwarded-for") ?? "";
    const hops = xff.split(",").map((h) => h.trim()).filter(Boolean);
    if (hops.length === 0 || hops.some((hop) => !isLoopbackAddress(hop))) {
      return true;
    }
  }
  if (request.headers.has("x-real-ip")) {
    const xRealIp = (request.headers.get("x-real-ip") ?? "").trim();
    if (!xRealIp || !isLoopbackAddress(xRealIp)) {
      return true;
    }
  }
  if (request.headers.has("x-forwarded-host")) {
    const xfh = (request.headers.get("x-forwarded-host") ?? "").trim();
    if (!xfh || !isLocalDevelopmentHost(xfh)) {
      return true;
    }
  }
  if (request.headers.has("forwarded")) {
    return true;
  }
  return false;
}

function isTrustedLoopbackDevRequest(request: Request): boolean {
  if (process.env.NODE_ENV !== "development") return false;
  if (hasUntrustedForwardingHeaders(request)) return false;

  const requestHost = request.headers.get("host");
  if (!isLocalDevelopmentHost(requestHost) || !isLoopbackOriginValue(request.url)) {
    return false;
  }

  const secFetchSite = request.headers.get("sec-fetch-site");
  if (secFetchSite && secFetchSite !== "same-origin" && secFetchSite !== "none") {
    return false;
  }

  const origin = request.headers.get("origin");
  if (request.method !== "GET" && request.method !== "HEAD") {
    if (origin && !isLoopbackOriginValue(origin)) {
      return false;
    }
    const referer = request.headers.get("referer");
    if (referer && !isLoopbackOriginValue(referer)) {
      return false;
    }
  } else if (origin && !isLoopbackOriginValue(origin)) {
    return false;
  }

  return true;
}

export function buildDaemonHeaders(extra: Record<string, string> = {}): Record<string, string> {
  const headers: Record<string, string> = { ...extra };
  const adminToken = process.env.FAULTPLANE_BILLING_ADMIN_TOKEN?.trim();
  if (adminToken) {
    headers["X-FaultPlane-Billing-Admin-Token"] = adminToken;
  }
  return headers;
}

export async function readBodyTextWithLimit(
  request: Request,
  maxBytes: number,
): Promise<{ ok: true; text: string } | { ok: false; response: NextResponse }> {
  const contentLengthHeader = request.headers.get("content-length");
  if (contentLengthHeader) {
    const declared = Number(contentLengthHeader);
    if (Number.isFinite(declared) && declared > maxBytes) {
      return {
        ok: false,
        response: NextResponse.json(
          { error: `Payload exceeds maximum size of ${maxBytes} bytes.` },
          { status: 413, headers: { "Cache-Control": "no-store" } },
        ),
      };
    }
  }

  if (!request.body) {
    return { ok: true, text: "" };
  }

  const reader = request.body.getReader();
  const chunks: Uint8Array[] = [];
  let total = 0;

  try {
    while (true) {
      const { done, value } = await reader.read();
      if (done) break;
      if (!value) continue;
      total += value.byteLength;
      if (total > maxBytes) {
        await reader.cancel().catch(() => {});
        return {
          ok: false,
          response: NextResponse.json(
            { error: `Payload exceeds maximum size of ${maxBytes} bytes.` },
            { status: 413, headers: { "Cache-Control": "no-store" } },
          ),
        };
      }
      chunks.push(value);
    }
  } catch {
    return {
      ok: false,
      response: NextResponse.json(
        { error: "Failed to read request body." },
        { status: 400, headers: { "Cache-Control": "no-store" } },
      ),
    };
  }

  const combined = new Uint8Array(total);
  let offset = 0;
  for (const chunk of chunks) {
    combined.set(chunk, offset);
    offset += chunk.byteLength;
  }

  return { ok: true, text: new TextDecoder().decode(combined) };
}

function isBillingSupabaseConfigured(): boolean {
  try {
    getSupabaseConfig({
      NEXT_PUBLIC_SUPABASE_URL: process.env.NEXT_PUBLIC_SUPABASE_URL,
      NEXT_PUBLIC_SUPABASE_ANON_KEY: process.env.NEXT_PUBLIC_SUPABASE_ANON_KEY,
    });
    return true;
  } catch {
    return false;
  }
}

export async function authorizeBillingBridge(request: Request): Promise<BillingBridgeContext> {
  // Always enforce Supabase session verification whenever Supabase auth is configured,
  // preventing Host-header spoofing from bypassing authentication in development.
  if (isBillingSupabaseConfigured() || !isTrustedLoopbackDevRequest(request)) {
    let authResult: Awaited<ReturnType<typeof requireApiUser>>;
    try {
      authResult = await requireApiUser();
    } catch {
      return {
        authorized: false,
        response: NextResponse.json(
          { error: "Authentication service is not configured." },
          { status: 503, headers: { "Cache-Control": "no-store" } },
        ),
      };
    }

    if (!authResult.authenticated) {
      return { authorized: false, response: authResult.response };
    }

    const configuredDaemon = process.env.FAULTPLANE_DAEMON_URL?.trim();
    let safeOrigin: string | null = null;
    if (configuredDaemon) {
      try {
        const parsed = new URL(configuredDaemon);
        if (parsed.protocol === "https:" || parsed.protocol === "http:") {
          safeOrigin = parsed.origin;
        }
      } catch {
        safeOrigin = null;
      }
    }

    return {
      authorized: true,
      daemonOrigin: safeOrigin,
      isLocal: isTrustedLoopbackDevRequest(request),
      user: authResult.user,
    };
  }

  const configured = process.env.FAULTPLANE_DAEMON_URL?.trim();
  let safeDevOrigin = LOCAL_DAEMON_ORIGIN;
  if (configured && configured.length > 0) {
    try {
      const parsed = new URL(configured);
      if (parsed.protocol === "https:" || parsed.protocol === "http:") {
        safeDevOrigin = parsed.origin;
      }
    } catch {
      safeDevOrigin = LOCAL_DAEMON_ORIGIN;
    }
  }

  return {
    authorized: true,
    daemonOrigin: safeDevOrigin,
    isLocal: true,
  };
}
