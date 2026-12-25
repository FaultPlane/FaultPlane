import { NextResponse } from "next/server";
import { isLocalDevelopmentHost } from "@/lib/auth/localDevelopment";
import { requireApiUser } from "@/lib/auth/requireAuth";

const LOCAL_DAEMON_ORIGIN = "http://127.0.0.1:8080";
export const BILLING_FETCH_TIMEOUT_MS = 2000;

export type BillingBridgeContext =
  | { authorized: true; daemonOrigin: string | null; isLocal: boolean }
  | { authorized: false; response: NextResponse };

export async function authorizeBillingBridge(request: Request): Promise<BillingBridgeContext> {
  const requestHost = request.headers.get("host") ?? new URL(request.url).host;
  const localDev = isLocalDevelopmentHost(requestHost);

  if (localDev) {
    const configured = process.env.FAULTPLANE_DAEMON_URL?.trim();
    return {
      authorized: true,
      daemonOrigin: configured && configured.length > 0 ? configured.replace(/\/+$/, "") : LOCAL_DAEMON_ORIGIN,
      isLocal: true,
    };
  }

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
    isLocal: false,
  };
}
