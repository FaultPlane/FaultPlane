// SPDX-License-Identifier: Apache-2.0

package billing

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"math"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"
)

func TestPaddedAtomicCounterIsCacheLineSized(t *testing.T) {
	if got := unsafe.Sizeof(PaddedAtomicCounter{}); got != CacheLineSize {
		t.Fatalf("PaddedAtomicCounter size = %d, want %d bytes", got, CacheLineSize)
	}
}

func TestMeterZeroAllocationHotPath(t *testing.T) {
	meter := NewMeter("")
	entry := meter.RegisterTenant("tenant-hotpath")

	// Warm up atomics/map lookup before allocation measurement.
	RecordTenantCounters(entry, meter, 1024, 2048, 1, 1, 1, 2)

	allocsGlobal := testing.AllocsPerRun(1000, func() {
		meter.ObserveWireHotPath(512, 1024, 1, 1, 1, 1)
	})
	if allocsGlobal > 0 {
		t.Fatalf("ObserveWireHotPath allocated %v times per run, want 0", allocsGlobal)
	}

	allocsTenant := testing.AllocsPerRun(1000, func() {
		RecordTenantCounters(entry, meter, 512, 1024, 1, 1, 1, 1)
	})
	if allocsTenant > 0 {
		t.Fatalf("RecordTenantCounters allocated %v times per run, want 0", allocsTenant)
	}
}

func TestMeterRateCalculationAndQuotaEnforcement(t *testing.T) {
	meter := NewMeter("")

	// Record 25,000 failure-masked loops:
	// Gross metered cost at $0.001 / 1,000 loops = $0.025
	// After 10,000 free included loops => 15,000 billable loops = $0.015
	meter.ObserveTenantTraffic("org-alpha", 64000, 128000, 200, 30000, 25000, 75000)

	ledger := BuildLedger(meter, time.Now())

	if ledger.WireMetrics.FailureMaskedLoops != 25000 {
		t.Fatalf("FailureMaskedLoops = %d, want 25000", ledger.WireMetrics.FailureMaskedLoops)
	}
	if math.Abs(ledger.CostSummary.GrossMeteredUSD-0.025) > 1e-9 {
		t.Fatalf("GrossMeteredUSD = %v, want 0.025", ledger.CostSummary.GrossMeteredUSD)
	}
	if ledger.CostSummary.BillableLoops != 15000 {
		t.Fatalf("BillableLoops = %d, want 15000", ledger.CostSummary.BillableLoops)
	}
	if math.Abs(ledger.CostSummary.NetBillableUSD-0.015) > 1e-9 {
		t.Fatalf("NetBillableUSD = %v, want 0.015", ledger.CostSummary.NetBillableUSD)
	}
	if ledger.Quota.Exceeded {
		t.Fatalf("expected default 1M quota not to be exceeded")
	}

	// Enforce a strict quota cap below 25,000 loops via lock-free CAS policy swap
	updated := meter.UpdatePolicy(20000, true, "Shield™ Pro Metered")
	if updated.QuotaLimitLoops != 20000 || !updated.HardCapEnabled {
		t.Fatalf("unexpected updated policy: %+v", updated)
	}

	allowed, cur, limit := meter.AllowTraffic(1)
	if allowed {
		t.Fatalf("expected hard-capped quota at %d (current=%d) to reject additional traffic", limit, cur)
	}

	ledgerAfter := BuildLedger(meter, time.Now())
	if !ledgerAfter.Quota.Exceeded || ledgerAfter.Quota.Status != "ENFORCED_HARD_LIMIT" {
		t.Fatalf("expected ENFORCED_HARD_LIMIT quota status, got %+v", ledgerAfter.Quota)
	}
}

func TestMeterConcurrentCASAggregation(t *testing.T) {
	meter := NewMeter("")
	tenants := []string{"tenant-1", "tenant-2", "tenant-3", "tenant-4"}
	for _, id := range tenants {
		meter.RegisterTenant(id)
	}

	const goroutines = 16
	const iterations = 250
	var wg sync.WaitGroup
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			tenant := tenants[id%len(tenants)]
			for i := 0; i < iterations; i++ {
				meter.ObserveTenantTraffic(tenant, 128, 256, 1, 2, 1, 3)
				if i%50 == 0 {
					_ = BuildLedger(meter, time.Now())
				}
			}
		}(g)
	}
	wg.Wait()

	wantLoops := uint64(goroutines * iterations)
	ledger := BuildLedger(meter, time.Now())
	if ledger.WireMetrics.FailureMaskedLoops != wantLoops {
		t.Fatalf("FailureMaskedLoops = %d, want %d", ledger.WireMetrics.FailureMaskedLoops, wantLoops)
	}
	if ledger.WireMetrics.WirePackets != wantLoops {
		t.Fatalf("WirePackets = %d, want %d", ledger.WireMetrics.WirePackets, wantLoops)
	}
	if ledger.WireMetrics.IngestedBytes != wantLoops*128 {
		t.Fatalf("IngestedBytes = %d, want %d", ledger.WireMetrics.IngestedBytes, wantLoops*128)
	}
}

func TestVerifySignedLicenseEd25519(t *testing.T) {
	meter := NewMeter("")
	verifier := meter.License()
	if status := verifier.Status(); status.Verified || status.Status != "UNPROVISIONED_FREE_CORE" {
		t.Fatalf("expected unprovisioned initial status, got %+v", status)
	}

	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	claims := LicenseClaims{
		LicenseID:           "LIC-ENT-2026-01",
		TenantID:            "org-acme",
		Organization:        "Acme AI Systems",
		PlanTier:            "FaultPlane Enterprise Metered",
		QuotaLoops:          5000000,
		IssuedAt:            now.Add(-time.Hour).Format(time.RFC3339),
		ExpiresAt:           now.Add(24 * time.Hour).Format(time.RFC3339),
		HardwareFingerprint: verifier.HardwareFingerprint(),
	}
	sig := ed25519.Sign(priv, CanonicalLicenseMessage(claims))

	status, err := verifier.Verify(
		claims,
		hex.EncodeToString(sig),
		hex.EncodeToString(pub),
		now,
		meter,
	)
	if err != nil {
		t.Fatalf("expected valid license verification, got err=%v status=%+v", err, status)
	}
	if !status.Verified || status.Status != "ACTIVE_VERIFIED" || status.VerifiedPackets != 1 {
		t.Fatalf("unexpected verified status: %+v", status)
	}
	if got := meter.Policy().QuotaLimitLoops; got != 5000000 {
		t.Fatalf("meter quota not updated from license: got %d, want 5000000", got)
	}

	// Tampered quota fails signature check
	tampered := claims
	tampered.QuotaLoops = 999999999
	_, err = verifier.Verify(tampered, hex.EncodeToString(sig), hex.EncodeToString(pub), now, meter)
	if err != ErrLicenseSignature {
		t.Fatalf("expected ErrLicenseSignature on tampered claims, got %v", err)
	}

	// Expired license fails
	expired := claims
	expired.ExpiresAt = now.Add(-time.Minute).Format(time.RFC3339)
	expSig := ed25519.Sign(priv, CanonicalLicenseMessage(expired))
	_, err = verifier.Verify(expired, hex.EncodeToString(expSig), hex.EncodeToString(pub), now, meter)
	if err != ErrLicenseExpired {
		t.Fatalf("expected ErrLicenseExpired, got %v", err)
	}

	// Wrong hardware fingerprint fails
	mismatch := claims
	mismatch.HardwareFingerprint = "00000000000000000000000000000000"
	misSig := ed25519.Sign(priv, CanonicalLicenseMessage(mismatch))
	_, err = verifier.Verify(mismatch, hex.EncodeToString(misSig), hex.EncodeToString(pub), now, meter)
	if err != ErrLicenseHardware {
		t.Fatalf("expected ErrLicenseHardware, got %v", err)
	}
}

func TestStripeWebhookHMACVerificationAndReconciliation(t *testing.T) {
	secret := "whsec_test_faultplane_2026"
	meter := NewMeter(secret)
	processor := meter.Stripe()
	now := time.Date(2026, 12, 25, 11, 0, 0, 0, time.UTC)

	payloadMap := map[string]interface{}{
		"id":       "evt_3QxFaultPlane001",
		"type":     "payment_intent.succeeded",
		"livemode": false,
		"data": map[string]interface{}{
			"object": map[string]interface{}{
				"id":              "pi_3Qx001",
				"customer":        "cus_FaultPlaneEnt01",
				"amount":          29900,
				"amount_received": 29900,
				"currency":        "usd",
				"status":          "succeeded",
			},
		},
	}
	payloadBytes, err := json.Marshal(payloadMap)
	if err != nil {
		t.Fatal(err)
	}

	// Valid HMAC signature
	sigHeader := ComputeStripeSignature(payloadBytes, secret, now)
	rec, err := processor.ProcessWebhook(payloadBytes, sigHeader, "", now, meter)
	if err != nil {
		t.Fatalf("expected valid webhook processing, got %v", err)
	}
	if rec.Duplicate || rec.Status != "VERIFIED_PROCESSED" || rec.AmountUSD != 299.0 {
		t.Fatalf("unexpected webhook record: %+v", rec)
	}

	// Replay / duplicate event deduplicated idempotently
	dup, err := processor.ProcessWebhook(payloadBytes, sigHeader, "", now, meter)
	if err != nil {
		t.Fatalf("duplicate check failed: %v", err)
	}
	if !dup.Duplicate || dup.Status != "DUPLICATE_IGNORED" {
		t.Fatalf("expected DUPLICATE_IGNORED, got %+v", dup)
	}

	// Tampered payload fails HMAC
	if _, err := processor.ProcessWebhook([]byte(`{"id":"evt_evil","type":"payment_intent.succeeded"}`), sigHeader, "", now, meter); err != ErrStripeInvalidSignature {
		t.Fatalf("expected ErrStripeInvalidSignature, got %v", err)
	}

	// Stale timestamp outside 5-min tolerance fails
	staleHeader := ComputeStripeSignature(payloadBytes, secret, now.Add(-10*time.Minute))
	if _, err := processor.ProcessWebhook(payloadBytes, staleHeader, "", now, meter); err != ErrStripeTimestampExpired {
		t.Fatalf("expected ErrStripeTimestampExpired, got %v", err)
	}

	// Missing secret fails closed
	unconfigured := NewStripeWebhookProcessor("")
	if _, err := unconfigured.ProcessWebhook(payloadBytes, sigHeader, "", now, nil); err != ErrStripeSecretNotConfigured {
		t.Fatalf("expected ErrStripeSecretNotConfigured, got %v", err)
	}
}

func TestLedgerCSVExportAndDigest(t *testing.T) {
	meter := NewMeter("whsec_live_example")
	meter.ObserveTenantTraffic("tenant-finance", 2048, 4096, 4, 2000, 1000, 5000)

	ledger := BuildLedger(meter, time.Now())
	if len(ledger.LedgerDigestSHA256) != 64 {
		t.Fatalf("expected 64-char SHA256 digest, got %q", ledger.LedgerDigestSHA256)
	}

	csvOut, err := FormatLedgerCSV(ledger)
	if err != nil {
		t.Fatalf("FormatLedgerCSV failed: %v", err)
	}
	if !strings.Contains(csvOut, "SUMMARY,") || !strings.Contains(csvOut, "TENANT,tenant-finance") {
		t.Fatalf("CSV output missing summary or tenant rows:\n%s", csvOut)
	}
	if !strings.Contains(csvOut, "0.001000") {
		t.Fatalf("CSV output missing expected $0.001000 gross charge:\n%s", csvOut)
	}
}
