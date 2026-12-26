import { NextResponse } from "next/server";
import {
  authorizeBillingBridge,
  BILLING_FETCH_TIMEOUT_MS,
  buildDaemonHeaders,
  readBodyTextWithLimit,
} from "@/lib/billingServer";

export const dynamic = "force-dynamic";

const MAX_STRIPE_WEBHOOK_BYTES = 1024 * 1024;

export async function POST(request: Request) {
  const auth = await authorizeBillingBridge(request);
  if (!auth.authorized) return auth.response;

  if (!auth.daemonOrigin) {
    return NextResponse.json(
      { error: "Connect a FaultPlane Go daemon configured with STRIPE_WEBHOOK_SECRET to verify webhooks." },
      { status: 503, headers: { "Cache-Control": "no-store" } },
    );
  }

  const sig = request.headers.get("stripe-signature") ?? "";
  const bodyResult = await readBodyTextWithLimit(request, MAX_STRIPE_WEBHOOK_BYTES);
  if (!bodyResult.ok) return bodyResult.response;

  const controller = new AbortController();
  const timeout = setTimeout(() => controller.abort(), BILLING_FETCH_TIMEOUT_MS);

  try {
    const response = await fetch(`${auth.daemonOrigin}/api/billing/stripe/webhook`, {
      method: "POST",
      cache: "no-store",
      redirect: "error",
      signal: controller.signal,
      headers: buildDaemonHeaders({
        "Content-Type": "application/json",
        ...(sig ? { "Stripe-Signature": sig } : {}),
      }),
      body: bodyResult.text,
    });

    const data = await response.json().catch(() => null);
    return NextResponse.json(data ?? { error: "Unexpected daemon response." }, {
      status: response.status,
      headers: { "Cache-Control": "no-store" },
    });
  } catch {
    return NextResponse.json(
      { error: "Failed to forward webhook to FaultPlane Go daemon." },
      { status: 503, headers: { "Cache-Control": "no-store" } },
    );
  } finally {
    clearTimeout(timeout);
  }
}
