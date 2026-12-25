// SPDX-License-Identifier: Apache-2.0

package billing

import (
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// WireMetricsSummary reports real Layer 4 sub-kernel atomic counters collected on the wire.
type WireMetricsSummary struct {
	IngestedBytes      uint64  `json:"ingested_bytes"`
	EgressBytes        uint64  `json:"egress_bytes"`
	WirePackets        uint64  `json:"wire_packets"`
	InferenceLoops     uint64  `json:"inference_loops"`
	FailureMaskedLoops uint64  `json:"failure_masked_loops"`
	ToolCallHops       uint64  `json:"tool_call_hops"`
	CASPointerSwaps    uint64  `json:"cas_pointer_swaps"`
	CASRetries         uint64  `json:"cas_retries"`
	AverageBytesPerHop float64 `json:"average_bytes_per_hop"`
}

// CostSummary details exact token capital and failure-masked consumption economics.
type CostSummary struct {
	RateUSDPerThousandLoops float64 `json:"rate_usd_per_thousand_loops"`
	CostPerMillionLoopsUSD  float64 `json:"cost_per_million_loops_usd"`
	TotalFailureMaskedLoops uint64  `json:"total_failure_masked_loops"`
	GrossMeteredUSD         float64 `json:"gross_metered_usd"`
	FreeIncludedLoops       uint64  `json:"free_included_loops"`
	BillableLoops           uint64  `json:"billable_loops"`
	NetBillableUSD          float64 `json:"net_billable_usd"`
	Currency                string  `json:"currency"`
	ZeroHeapHotPath         bool    `json:"zero_heap_hot_path"`
}

// QuotaSummary exposes enterprise quota bounds and live enforcement status.
type QuotaSummary struct {
	PlanTier           string  `json:"plan_tier"`
	QuotaLimitLoops    uint64  `json:"quota_limit_loops"`
	UsedLoops          uint64  `json:"used_loops"`
	RemainingLoops     uint64  `json:"remaining_loops"`
	UtilizationPercent float64 `json:"utilization_percent"`
	HardCapEnabled     bool    `json:"hard_cap_enabled"`
	Exceeded           bool    `json:"exceeded"`
	Status             string  `json:"status"`
}

// TenantLedgerEntry breaks down metered consumption for one tenant workspace.
type TenantLedgerEntry struct {
	TenantID           string    `json:"tenant_id"`
	IngestedBytes      uint64    `json:"ingested_bytes"`
	EgressBytes        uint64    `json:"egress_bytes"`
	WirePackets        uint64    `json:"wire_packets"`
	InferenceLoops     uint64    `json:"inference_loops"`
	FailureMaskedLoops uint64    `json:"failure_masked_loops"`
	ToolCallHops       uint64    `json:"tool_call_hops"`
	GrossMeteredUSD    float64   `json:"gross_metered_usd"`
	LastActivityAt     time.Time `json:"last_activity_at,omitempty"`
}

// HardwareProfileSummary reflects honest runtime CPU profile attached to billing telemetry.
type HardwareProfileSummary struct {
	ActiveTrack string `json:"active_track"`
	HasAVX512   bool   `json:"has_avx512"`
}

// LedgerResponse is the authoritative exportable Consumption-Based Metered Billing Ledger.
type LedgerResponse struct {
	LedgerID           string                    `json:"ledger_id"`
	GeneratedAt        time.Time                 `json:"generated_at"`
	DataSource         string                    `json:"data_source"`
	Hardware           HardwareProfileSummary    `json:"hardware"`
	WireMetrics        WireMetricsSummary        `json:"wire_metrics"`
	CostSummary        CostSummary               `json:"cost_summary"`
	Quota              QuotaSummary              `json:"quota"`
	License            LicenseStatus             `json:"license"`
	Stripe             StripeIntegrationSnapshot `json:"stripe"`
	AggregateFrame     AggregateFrame            `json:"aggregate_frame"`
	Tenants            []TenantLedgerEntry       `json:"tenants"`
	LedgerDigestSHA256 string                    `json:"ledger_digest_sha256"`
}

// BuildLedger constructs an exportable, digest-verified billing ledger from live CAS counters.
func BuildLedger(meter *Meter, now time.Time) LedgerResponse {
	if meter == nil {
		meter = NewMeter("")
	}

	nowUTC := now.UTC()
	frame := meter.PublishAggregateFrame(nowUTC)
	policy := meter.Policy()

	rate := policy.RateUSDPer1kLoops
	if rate <= 0 {
		rate = MeteredRateUSDPer1kLoops
	}

	totalBytes := frame.IngestedBytes + frame.EgressBytes
	avgBytesPerHop := 0.0
	if frame.ToolCallHops > 0 {
		avgBytesPerHop = float64(totalBytes) / float64(frame.ToolCallHops)
	}

	grossUSD := CalculateMeteredUSD(frame.FailureMaskedLoops, rate)
	var billableLoops uint64
	if frame.FailureMaskedLoops > policy.FreeIncludedLoops {
		billableLoops = frame.FailureMaskedLoops - policy.FreeIncludedLoops
	}
	netUSD := CalculateMeteredUSD(billableLoops, rate)

	var remaining uint64
	exceeded := false
	utilization := 0.0
	if policy.QuotaLimitLoops > 0 {
		if frame.FailureMaskedLoops >= policy.QuotaLimitLoops {
			remaining = 0
			exceeded = true
		} else {
			remaining = policy.QuotaLimitLoops - frame.FailureMaskedLoops
		}
		utilization = (float64(frame.FailureMaskedLoops) / float64(policy.QuotaLimitLoops)) * 100.0
	}

	quotaStatus := "WITHIN_QUOTA"
	if exceeded {
		if policy.HardCapEnabled {
			quotaStatus = "ENFORCED_HARD_LIMIT"
		} else {
			quotaStatus = "OVERAGE_SOFT_WARN"
		}
	} else if utilization >= 80.0 {
		quotaStatus = "WARNING_80PCT"
	}

	meter.hwMu.RLock()
	hwTrack := meter.hardwareTrack
	hasAVX := meter.hasAVX512
	meter.hwMu.RUnlock()

	licenseStatus := meter.license.StatusAt(nowUTC, meter)
	// Refresh policy after expiry check so expired licenses revert Quota summary cleanly.
	policy = meter.Policy()
	if policy.RateUSDPer1kLoops > 0 {
		rate = policy.RateUSDPer1kLoops
	}
	if policy.QuotaLimitLoops > 0 {
		if frame.FailureMaskedLoops >= policy.QuotaLimitLoops {
			remaining = 0
			exceeded = true
		} else {
			remaining = policy.QuotaLimitLoops - frame.FailureMaskedLoops
			exceeded = false
		}
		utilization = (float64(frame.FailureMaskedLoops) / float64(policy.QuotaLimitLoops)) * 100.0
	} else {
		remaining = 0
		exceeded = policy.HardCapEnabled && frame.FailureMaskedLoops > 0
		utilization = 0.0
	}
	quotaStatus = "WITHIN_QUOTA"
	if exceeded {
		if policy.HardCapEnabled {
			quotaStatus = "ENFORCED_HARD_LIMIT"
		} else {
			quotaStatus = "OVERAGE_SOFT_WARN"
		}
	} else if utilization >= 80.0 {
		quotaStatus = "WARNING_80PCT"
	}

	stripeSnapshot := meter.stripe.Snapshot(billableLoops, nowUTC)
	tenants := meter.snapshotTenants(rate)

	ledgerID := fmt.Sprintf("FP-BILL-%d", nowUTC.Unix())
	ledger := LedgerResponse{
		LedgerID:    ledgerID,
		GeneratedAt: nowUTC,
		DataSource:  "Layer 4 Sub-Kernel Atomic CAS Wire Counters",
		Hardware: HardwareProfileSummary{
			ActiveTrack: hwTrack,
			HasAVX512:   hasAVX,
		},
		WireMetrics: WireMetricsSummary{
			IngestedBytes:      frame.IngestedBytes,
			EgressBytes:        frame.EgressBytes,
			WirePackets:        frame.WirePackets,
			InferenceLoops:     frame.InferenceLoops,
			FailureMaskedLoops: frame.FailureMaskedLoops,
			ToolCallHops:       frame.ToolCallHops,
			CASPointerSwaps:    meter.casPointerSwaps.load(),
			CASRetries:         meter.casContentionTries.load(),
			AverageBytesPerHop: avgBytesPerHop,
		},
		CostSummary: CostSummary{
			RateUSDPerThousandLoops: rate,
			CostPerMillionLoopsUSD:  rate * 1000.0,
			TotalFailureMaskedLoops: frame.FailureMaskedLoops,
			GrossMeteredUSD:         grossUSD,
			FreeIncludedLoops:       policy.FreeIncludedLoops,
			BillableLoops:           billableLoops,
			NetBillableUSD:          netUSD,
			Currency:                "USD",
			ZeroHeapHotPath:         true,
		},
		Quota: QuotaSummary{
			PlanTier:           policy.PlanTier,
			QuotaLimitLoops:    policy.QuotaLimitLoops,
			UsedLoops:          frame.FailureMaskedLoops,
			RemainingLoops:     remaining,
			UtilizationPercent: utilization,
			HardCapEnabled:     policy.HardCapEnabled,
			Exceeded:           exceeded,
			Status:             quotaStatus,
		},
		License:        licenseStatus,
		Stripe:         stripeSnapshot,
		AggregateFrame: frame,
		Tenants:        tenants,
	}
	if digest, err := ComputeLedgerDigestSHA256(ledger); err == nil {
		ledger.LedgerDigestSHA256 = digest
	}
	return ledger
}

// ComputeLedgerDigestSHA256 hashes a canonical JSON serialization of the complete ledger,
// excluding only LedgerDigestSHA256 itself.
func ComputeLedgerDigestSHA256(ledger LedgerResponse) (string, error) {
	ledger.LedgerDigestSHA256 = ""
	canonical, err := json.Marshal(ledger)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:]), nil
}

func sanitizeCSVCell(value string) string {
	if value == "" {
		return ""
	}
	first := value[0]
	trimmed := strings.TrimLeft(value, " \t\r\n")
	var trimmedFirst byte
	if trimmed != "" {
		trimmedFirst = trimmed[0]
	}
	if first == '=' || first == '+' || first == '-' || first == '@' || first == '\t' || first == '\r' ||
		trimmedFirst == '=' || trimmedFirst == '+' || trimmedFirst == '-' || trimmedFirst == '@' {
		return "'" + value
	}
	return value
}

// FormatLedgerCSV renders an enterprise-auditable CSV ledger suitable for finance exports.
func FormatLedgerCSV(ledger LedgerResponse) (string, error) {
	var b strings.Builder
	w := csv.NewWriter(&b)

	rows := [][]string{
		{
			"section",
			"id_or_tenant",
			"event_type",
			"plan_tier",
			"ingested_bytes",
			"egress_bytes",
			"wire_packets",
			"inference_loops",
			"failure_masked_loops",
			"tool_call_hops",
			"gross_metered_usd",
			"net_billable_usd",
			"rate_per_1k_usd",
			"stripe_settlement_amount",
			"stripe_currency",
			"status",
			"digest_sha256",
		},
		{
			"SUMMARY",
			sanitizeCSVCell(ledger.LedgerID),
			"",
			sanitizeCSVCell(ledger.Quota.PlanTier),
			strconv.FormatUint(ledger.WireMetrics.IngestedBytes, 10),
			strconv.FormatUint(ledger.WireMetrics.EgressBytes, 10),
			strconv.FormatUint(ledger.WireMetrics.WirePackets, 10),
			strconv.FormatUint(ledger.WireMetrics.InferenceLoops, 10),
			strconv.FormatUint(ledger.WireMetrics.FailureMaskedLoops, 10),
			strconv.FormatUint(ledger.WireMetrics.ToolCallHops, 10),
			fmt.Sprintf("%.6f", ledger.CostSummary.GrossMeteredUSD),
			fmt.Sprintf("%.6f", ledger.CostSummary.NetBillableUSD),
			fmt.Sprintf("%.4f", ledger.CostSummary.RateUSDPerThousandLoops),
			"",
			"",
			sanitizeCSVCell(ledger.Quota.Status),
			sanitizeCSVCell(ledger.LedgerDigestSHA256),
		},
	}

	for _, tenant := range ledger.Tenants {
		rows = append(rows, []string{
			"TENANT",
			sanitizeCSVCell(tenant.TenantID),
			"",
			sanitizeCSVCell(ledger.Quota.PlanTier),
			strconv.FormatUint(tenant.IngestedBytes, 10),
			strconv.FormatUint(tenant.EgressBytes, 10),
			strconv.FormatUint(tenant.WirePackets, 10),
			strconv.FormatUint(tenant.InferenceLoops, 10),
			strconv.FormatUint(tenant.FailureMaskedLoops, 10),
			strconv.FormatUint(tenant.ToolCallHops, 10),
			fmt.Sprintf("%.6f", tenant.GrossMeteredUSD),
			"",
			fmt.Sprintf("%.4f", ledger.CostSummary.RateUSDPerThousandLoops),
			"",
			"",
			sanitizeCSVCell(ledger.License.Status),
			sanitizeCSVCell(ledger.LedgerDigestSHA256),
		})
	}

	for _, wh := range ledger.Stripe.RecentWebhooks {
		rows = append(rows, []string{
			"STRIPE_WEBHOOK",
			sanitizeCSVCell(wh.EventID),
			sanitizeCSVCell(wh.EventType),
			"",
			"0",
			"0",
			"0",
			"0",
			"0",
			"0",
			"",
			"",
			"",
			fmt.Sprintf("%.2f", wh.NativeAmount),
			sanitizeCSVCell(wh.Currency),
			sanitizeCSVCell(wh.Status),
			sanitizeCSVCell(ledger.LedgerDigestSHA256),
		})
	}

	if err := w.WriteAll(rows); err != nil {
		return "", err
	}
	if err := w.Error(); err != nil {
		return "", err
	}
	return b.String(), nil
}
