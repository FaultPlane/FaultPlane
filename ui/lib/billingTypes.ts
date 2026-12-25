export type HardwareProfileSummary = {
  active_track: string;
  has_avx512: boolean;
};

export type WireMetricsSummary = {
  ingested_bytes: number;
  egress_bytes: number;
  wire_packets: number;
  inference_loops: number;
  failure_masked_loops: number;
  tool_call_hops: number;
  cas_pointer_swaps: number;
  cas_retries: number;
  average_bytes_per_hop: number;
};

export type CostSummary = {
  rate_usd_per_thousand_loops: number;
  cost_per_million_loops_usd: number;
  total_failure_masked_loops: number;
  gross_metered_usd: number;
  free_included_loops: number;
  billable_loops: number;
  net_billable_usd: number;
  currency: string;
  zero_heap_hot_path: boolean;
};

export type QuotaSummary = {
  plan_tier: string;
  quota_limit_loops: number;
  used_loops: number;
  remaining_loops: number;
  utilization_percent: number;
  hard_cap_enabled: boolean;
  exceeded: boolean;
  status: string;
};

export type LicenseStatus = {
  verified: boolean;
  status: string;
  issuer_key_configured?: boolean;
  pinned_public_key_hash?: string;
  license_id?: string;
  tenant_id?: string;
  organization?: string;
  plan_tier: string;
  quota_loops: number;
  crypto_engine: string;
  hardware_fingerprint: string;
  verified_packets: number;
  expires_at?: string;
  verified_at?: string;
  message: string;
};

export type StripeWebhookRecord = {
  event_id: string;
  event_type: string;
  customer_id?: string;
  amount_usd?: number;
  native_amount?: number;
  currency?: string;
  livemode: boolean;
  duplicate: boolean;
  status: string;
  received_at: string;
};

export type StripeMeterEventPayload = {
  event_name: string;
  identifier: string;
  timestamp: number;
  payload: Record<string, string>;
};

export type StripeIntegrationSnapshot = {
  webhook_secret_configured: boolean;
  verification_scheme: string;
  elements_mode: string;
  customer_id?: string;
  payment_method_status: string;
  subscription_status: string;
  verified_webhooks_count: number;
  last_settled_amount_usd: number;
  recent_webhooks: StripeWebhookRecord[];
  next_meter_event: StripeMeterEventPayload | null;
};

export type AggregateFrame = {
  sequence: number;
  ingested_bytes: number;
  egress_bytes: number;
  wire_packets: number;
  inference_loops: number;
  failure_masked_loops: number;
  tool_call_hops: number;
  observed_at: string;
};

export type TenantLedgerEntry = {
  tenant_id: string;
  ingested_bytes: number;
  egress_bytes: number;
  wire_packets: number;
  inference_loops: number;
  failure_masked_loops: number;
  tool_call_hops: number;
  gross_metered_usd: number;
  last_activity_at?: string;
};

export type MeteredBillingLedger = {
  ledger_id: string;
  generated_at: string;
  data_source: string;
  hardware: HardwareProfileSummary;
  wire_metrics: WireMetricsSummary;
  cost_summary: CostSummary;
  quota: QuotaSummary;
  license: LicenseStatus;
  stripe: StripeIntegrationSnapshot;
  aggregate_frame: AggregateFrame;
  tenants: TenantLedgerEntry[];
  ledger_digest_sha256: string;
};

export type BillingBridgeResponse =
  | {
      connected: true;
      ledger: MeteredBillingLedger;
    }
  | {
      connected: false;
      ledger: null;
      error: string;
    };

export const METERED_RATE_USD_PER_1K_LOOPS = 0.001;
export const FREE_INCLUDED_LOOPS = 10_000;

export function calculateMeteredCostUSD(
  failureMaskedLoops: number,
  ratePer1k = METERED_RATE_USD_PER_1K_LOOPS,
  freeIncludedLoops = FREE_INCLUDED_LOOPS,
): {
  grossUSD: number;
  billableLoops: number;
  netBillableUSD: number;
} {
  const safeLoops = Math.max(0, Math.floor(Number.isFinite(failureMaskedLoops) ? failureMaskedLoops : 0));
  const safeRate = Math.max(0, Number.isFinite(ratePer1k) ? ratePer1k : METERED_RATE_USD_PER_1K_LOOPS);
  const safeFree = Math.max(0, Math.floor(Number.isFinite(freeIncludedLoops) ? freeIncludedLoops : FREE_INCLUDED_LOOPS));
  const grossUSD = (safeLoops / 1000) * safeRate;
  const billableLoops = Math.max(0, safeLoops - safeFree);
  const netBillableUSD = (billableLoops / 1000) * safeRate;
  return { grossUSD, billableLoops, netBillableUSD };
}
