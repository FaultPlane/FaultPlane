import { NextResponse } from "next/server";
import { authorizeBillingBridge, BILLING_FETCH_TIMEOUT_MS } from "@/lib/billingServer";

export const dynamic = "force-dynamic";

type BillingActionKind = "quota" | "ingest" | "license";

const ACTION_PATHS: Record<BillingActionKind, string> = {
  quota: "/api/billing/quota",
  ingest: "/api/billing/ingest",
  license: "/api/billing/license/verify",
};

export async function POST(request: Request) {
  const auth = await authorizeBillingBridge(request);
  if (!auth.authorized) return auth.response;

  if (!auth.daemonOrigin) {
    return NextResponse.json(
      { error: "Connect a FaultPlane Go daemon to mutate quotas or verify licenses." },
      { status: 503, headers: { "Cache-Control": "no-store" } },
    );
  }

  let body: unknown;
  try {
    body = await request.json();
  } catch {
    return NextResponse.json({ error: "Invalid JSON payload." }, { status: 400 });
  }

  if (!body || typeof body !== "object" || Array.isArray(body)) {
    return NextResponse.json({ error: "Request body must be a JSON object." }, { status: 400 });
  }

  const { action, payload } = body as { action?: unknown; payload?: unknown };
  if (action !== "quota" && action !== "ingest" && action !== "license") {
    return NextResponse.json({ error: "Unsupported billing action." }, { status: 400 });
  }

  const controller = new AbortController();
  const timeout = setTimeout(() => controller.abort(), BILLING_FETCH_TIMEOUT_MS);

  try {
    const response = await fetch(`${auth.daemonOrigin}${ACTION_PATHS[action]}`, {
      method: "POST",
      cache: "no-store",
      redirect: "error",
      signal: controller.signal,
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload ?? {}),
    });

    const data = await response.json().catch(() => null);
    return NextResponse.json(data ?? { error: "Unexpected daemon response." }, {
      status: response.status,
      headers: { "Cache-Control": "no-store" },
    });
  } catch {
    return NextResponse.json(
      { error: "Failed to reach FaultPlane Go daemon." },
      { status: 503, headers: { "Cache-Control": "no-store" } },
    );
  } finally {
    clearTimeout(timeout);
  }
}
