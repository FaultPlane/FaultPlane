import { NextResponse } from "next/server";
import {
  authorizeBillingBridge,
  BILLING_FETCH_TIMEOUT_MS,
  buildDaemonHeaders,
  readBodyTextWithLimit,
} from "@/lib/billingServer";

export const dynamic = "force-dynamic";

type BillingActionKind = "quota" | "ingest" | "license";

const MAX_ACTION_BODY_BYTES = 64 * 1024;

const ACTION_PATHS: Record<BillingActionKind, string> = {
  quota: "/api/billing/quota",
  ingest: "/api/billing/ingest",
  license: "/api/billing/license/verify",
};

function isPlainRecord(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === "object" && !Array.isArray(value);
}

export async function POST(request: Request) {
  const auth = await authorizeBillingBridge(request);
  if (!auth.authorized) return auth.response;

  if (!auth.daemonOrigin) {
    return NextResponse.json(
      { error: "Connect a FaultPlane Go daemon to mutate quotas or verify licenses." },
      { status: 503, headers: { "Cache-Control": "no-store" } },
    );
  }

  const bodyResult = await readBodyTextWithLimit(request, MAX_ACTION_BODY_BYTES);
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
  if (action !== "quota" && action !== "ingest" && action !== "license") {
    return NextResponse.json({ error: "Unsupported billing action." }, { status: 400 });
  }

  if (!isPlainRecord(payload)) {
    return NextResponse.json({ error: "Billing action payload must be a JSON object." }, { status: 400 });
  }

  if (action === "quota") {
    const quotaLimit = payload.quota_limit_loops;
    const hardCap = payload.hard_cap_enabled;
    if (
      typeof quotaLimit !== "number" ||
      !Number.isInteger(quotaLimit) ||
      quotaLimit < 0 ||
      quotaLimit > 1_000_000_000 ||
      typeof hardCap !== "boolean"
    ) {
      return NextResponse.json(
        { error: "Quota update requires integer quota_limit_loops (0 - 1,000,000,000) and boolean hard_cap_enabled." },
        { status: 400 },
      );
    }
  }

  const controller = new AbortController();
  const timeout = setTimeout(() => controller.abort(), BILLING_FETCH_TIMEOUT_MS);

  try {
    const response = await fetch(`${auth.daemonOrigin}${ACTION_PATHS[action]}`, {
      method: "POST",
      cache: "no-store",
      redirect: "error",
      signal: controller.signal,
      headers: buildDaemonHeaders({ "Content-Type": "application/json" }),
      body: JSON.stringify(payload),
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
