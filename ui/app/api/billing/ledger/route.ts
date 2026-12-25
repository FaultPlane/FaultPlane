import { NextResponse } from "next/server";
import {
  authorizeBillingBridge,
  BILLING_FETCH_TIMEOUT_MS,
  buildDaemonHeaders,
} from "@/lib/billingServer";
import type { MeteredBillingLedger } from "@/lib/billingTypes";

export const dynamic = "force-dynamic";

export async function GET(request: Request) {
  const auth = await authorizeBillingBridge(request);
  if (!auth.authorized) return auth.response;

  if (!auth.daemonOrigin) {
    return NextResponse.json(
      {
        connected: false,
        ledger: null,
        error: "No live FaultPlane Go daemon endpoint is configured (set FAULTPLANE_DAEMON_URL or run locally).",
      },
      { headers: { "Cache-Control": "no-store" } },
    );
  }

  const format = new URL(request.url).searchParams.get("format");
  const controller = new AbortController();
  const timeout = setTimeout(() => controller.abort(), BILLING_FETCH_TIMEOUT_MS);

  try {
    const query = format === "csv" ? "?format=csv" : "";
    const headers = buildDaemonHeaders();
    const response = await fetch(`${auth.daemonOrigin}/api/billing/ledger${query}`, {
      cache: "no-store",
      redirect: "error",
      signal: controller.signal,
      ...(Object.keys(headers).length > 0 ? { headers } : {}),
    });

    if (!response.ok) {
      return NextResponse.json(
        {
          connected: false,
          ledger: null,
          error: `Go daemon billing ledger returned HTTP ${response.status}.`,
        },
        { headers: { "Cache-Control": "no-store" } },
      );
    }

    if (format === "csv") {
      const csvText = await response.text();
      return new NextResponse(csvText, {
        status: 200,
        headers: {
          "Content-Type": "text/csv; charset=utf-8",
          "Content-Disposition": 'attachment; filename="faultplane-metered-ledger.csv"',
          "Cache-Control": "no-store",
        },
      });
    }

    const ledger = (await response.json()) as MeteredBillingLedger;
    return NextResponse.json(
      { connected: true, ledger },
      { headers: { "Cache-Control": "no-store" } },
    );
  } catch {
    return NextResponse.json(
      {
        connected: false,
        ledger: null,
        error: controller.signal.aborted
          ? "Go daemon billing ledger request timed out."
          : "Could not reach the configured FaultPlane Go daemon endpoint.",
      },
      { headers: { "Cache-Control": "no-store" } },
    );
  } finally {
    clearTimeout(timeout);
  }
}
