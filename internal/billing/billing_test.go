// SPDX-License-Identifier: Apache-2.0

package billing

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"math"
	"strings"
	"sync"
	"sync/atomic"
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
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	untrustedPub, untrustedPriv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = untrustedPub

	// Unconfigured verifier fails closed even on validly self-signed claims
	unconfiguredMeter := NewMeter("")
	selfSignedClaims := LicenseClaims{
		LicenseID:           "LIC-SELF-01",
		TenantID:            "org-attacker",
		Organization:        "Attacker Inc",
		PlanTier:            "FaultPlane Enterprise Metered",
		QuotaLoops:          99999999,
		ExpiresAt:           time.Now().UTC().Add(24 * time.Hour).Format(time.RFC3339),
		HardwareFingerprint: unconfiguredMeter.License().HardwareFingerprint(),
	}
	selfSig := ed25519.Sign(untrustedPriv, CanonicalLicenseMessage(selfSignedClaims))
	if _, err := unconfiguredMeter.License().Verify(selfSignedClaims, hex.EncodeToString(selfSig), time.Now().UTC(), unconfiguredMeter); err != ErrLicenseIssuerUnconfigured {
		t.Fatalf("expected ErrLicenseIssuerUnconfigured when issuer key unset, got %v", err)
	}

	// Pinned server issuer public key
	meter := NewMeterWithConfig(MeterConfig{
		LicensePublicKeyHex: hex.EncodeToString(pub),
	})
	verifier := meter.License()
	if status := verifier.Status(); status.Verified || !status.IssuerKeyConfigured || status.Status != "UNPROVISIONED_FREE_CORE" {
		t.Fatalf("expected unprovisioned initial status with configured issuer, got %+v", status)
	}

	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	claims := LicenseClaims{
		LicenseID:           "LIC-ENT-2026-01",
		TenantID:            "org-acme",
		Organization:        "Acme AI Systems",
		PlanTier:            "FaultPlane Enterprise Metered",
		QuotaLoops:          5000000,
		IssuedAt:            now.Add(-time.Hour).Format(time.RFC3339),
		ExpiresAt:           now.Add(2 * time.Hour).Format(time.RFC3339),
		HardwareFingerprint: verifier.HardwareFingerprint(),
	}
	sig := ed25519.Sign(priv, CanonicalLicenseMessage(claims))

	status, err := verifier.Verify(
		claims,
		hex.EncodeToString(sig),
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

	// Claims signed by a non-pinned key must fail and downgrade enterprise entitlement
	wrongKeySig := ed25519.Sign(untrustedPriv, CanonicalLicenseMessage(claims))
	if _, err := verifier.Verify(claims, hex.EncodeToString(wrongKeySig), now, meter); err != ErrLicenseSignature {
		t.Fatalf("expected ErrLicenseSignature for untrusted key, got %v", err)
	}
	if got := meter.Policy().QuotaLimitLoops; got != DefaultEnterpriseQuotaLoops {
		t.Fatalf("expected failed verification to revoke elevated license quota, got %d", got)
	}

	// Re-activate valid license, then verify runtime expiration downgrades policy automatically
	if _, err := verifier.Verify(claims, hex.EncodeToString(sig), now, meter); err != nil {
		t.Fatalf("re-verify failed: %v", err)
	}
	expiredStatus := verifier.StatusAt(now.Add(3*time.Hour), meter)
	if expiredStatus.Verified || expiredStatus.Status != "EXPIRED" {
		t.Fatalf("expected license to expire at +3h, got %+v", expiredStatus)
	}
	if got := meter.Policy().QuotaLimitLoops; got != DefaultEnterpriseQuotaLoops {
		t.Fatalf("expected expired license to downgrade meter quota to %d, got %d", DefaultEnterpriseQuotaLoops, got)
	}

	// Expired license cannot activate directly
	expired := claims
	expired.ExpiresAt = now.Add(-time.Minute).Format(time.RFC3339)
	expSig := ed25519.Sign(priv, CanonicalLicenseMessage(expired))
	_, err = verifier.Verify(expired, hex.EncodeToString(expSig), now, meter)
	if err != ErrLicenseExpired {
		t.Fatalf("expected ErrLicenseExpired, got %v", err)
	}

	// Wrong hardware fingerprint fails
	mismatch := claims
	mismatch.HardwareFingerprint = "00000000000000000000000000000000"
	misSig := ed25519.Sign(priv, CanonicalLicenseMessage(mismatch))
	_, err = verifier.Verify(mismatch, hex.EncodeToString(misSig), now, meter)
	if err != ErrLicenseHardware {
		t.Fatalf("expected ErrLicenseHardware, got %v", err)
	}
}

func TestAtomicReservationOverflowAndTenantBounds(t *testing.T) {
	meter := NewMeter("")
	entry := meter.RegisterTenant("hot-tenant")
	RecordTenantCounters(entry, meter, 512, 1024, 1, 1, 1, 2)
	ledgerBefore := BuildLedger(meter, time.Now().UTC())
	if len(ledgerBefore.Tenants) != 1 || ledgerBefore.Tenants[0].LastActivityAt.IsZero() {
		t.Fatalf("expected RecordTenantCounters to record LastActivityAt, got %+v", ledgerBefore.Tenants)
	}

	// Overflow protection on uint64 wrap
	if allowed, _, _ := meter.ReserveTraffic(math.MaxUint64); allowed {
		t.Fatalf("expected MaxUint64 reservation to be rejected")
	}

	// Hard cap concurrent reservation must never overshoot limit
	meter.UpdatePolicy(10, true, "Shield™ Pro Metered")
	var admitted atomic.Uint64
	var wg sync.WaitGroup
	for g := 0; g < 32; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if ok, _, _ := meter.ReserveTraffic(1); ok {
				admitted.Add(1)
			}
		}()
	}
	wg.Wait()
	if got := admitted.Load(); got != 9 {
		t.Fatalf("admitted = %d, want 9 (1 already committed + 9 = 10 hard limit)", got)
	}

	// Release 2 unused reservations -> 2 more slots become available
	meter.ReleaseReservedTraffic(2)
	if ok, _, _ := meter.ReserveTraffic(2); !ok {
		t.Fatalf("expected released reservations to reopen quota")
	}

	// Tenant cardinality cap bounds total tracked map keys
	for i := 0; i < MaxTrackedTenants+50; i++ {
		meter.ObserveTenantTraffic("tenant-"+strings.Repeat("x", i%5+1)+string(rune('a'+i%26))+time.Unix(int64(i), 0).Format("0405"), 10, 10, 1, 1, 0, 1)
	}
	snap := meter.snapshotTenants(MeteredRateUSDPer1kLoops)
	if len(snap) > MaxTrackedTenants+1 {
		t.Fatalf("tenant map exceeded bounded capacity: got %d > %d", len(snap), MaxTrackedTenants+1)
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
	secret := "whsec_live_example"
	meter := NewMeter(secret)
	meter.ObserveTenantTraffic("tenant-finance", 2048, 4096, 4, 2000, 1000, 5000)

	// SetupIntent and JPY webhooks must neither misreport subscription active nor scale JPY by 100 into USD
	now := time.Now().UTC()
	setupPayload := []byte(`{"id":"evt_setup_1","type":"setup_intent.succeeded","livemode":false,"data":{"object":{"id":"seti_1","customer":"cus_fin"}}}`)
	setupSig := ComputeStripeSignature(setupPayload, secret, now)
	if _, err := meter.Stripe().ProcessWebhook(setupPayload, setupSig, "", now, meter); err != nil {
		t.Fatalf("setup_intent failed: %v", err)
	}
	jpyPayload := []byte(`{"id":"evt_jpy_1","type":"invoice.payment_succeeded","livemode":false,"data":{"object":{"id":"in_1","customer":"cus_fin","subscription":"sub_fin_1","amount_paid":5000,"currency":"jpy"}}}`)
	jpySig := ComputeStripeSignature(jpyPayload, secret, now)
	rec, err := meter.Stripe().ProcessWebhook(jpyPayload, jpySig, "", now, meter)
	if err != nil {
		t.Fatalf("jpy invoice failed: %v", err)
	}
	if rec.NativeAmount != 5000 || rec.AmountUSD != 0 || rec.Currency != "JPY" {
		t.Fatalf("expected JPY 5000 with AmountUSD=0, got %+v", rec)
	}

	ledger := BuildLedger(meter, now)
	if len(ledger.LedgerDigestSHA256) != 64 {
		t.Fatalf("expected 64-char SHA256 digest, got %q", ledger.LedgerDigestSHA256)
	}

	// Mutating any tenant/stripe field must invalidate the complete ledger digest
	tamperedLedger := ledger
	tamperedLedger.Tenants = append([]TenantLedgerEntry{}, ledger.Tenants...)
	tamperedLedger.Tenants[0].FailureMaskedLoops++
	recomputed, err := ComputeLedgerDigestSHA256(tamperedLedger)
	if err != nil || recomputed == ledger.LedgerDigestSHA256 {
		t.Fatalf("expected full ledger digest to change when tenant row is tampered")
	}

	// Spreadsheet formula prefix neutralization in CSV export
	ledger.Tenants = append(ledger.Tenants, TenantLedgerEntry{
		TenantID:           "=CMD('calc')",
		FailureMaskedLoops: 10,
	})
	csvOut, err := FormatLedgerCSV(ledger)
	if err != nil {
		t.Fatalf("FormatLedgerCSV failed: %v", err)
	}
	if !strings.Contains(csvOut, "SUMMARY,") || !strings.Contains(csvOut, "TENANT,tenant-finance") {
		t.Fatalf("CSV output missing summary or tenant rows:\n%s", csvOut)
	}
	if !strings.Contains(csvOut, "'=CMD") {
		t.Fatalf("expected CSV formula prefix neutralization, got:\n%s", csvOut)
	}
	if !strings.Contains(csvOut, "STRIPE_WEBHOOK,evt_jpy_1,invoice.payment_succeeded,,0,0,0,0,0,0,,,,5000.00,JPY") {
		t.Fatalf("expected separated Stripe currency/settlement columns in CSV:\n%s", csvOut)
	}
	if !strings.Contains(csvOut, "0.001000") {
		t.Fatalf("CSV output missing expected $0.001000 gross charge:\n%s", csvOut)
	}

	// setup_intent without invoice.payment_succeeded(subscription) stays free_core_unmetered
	setupOnlyMeter := NewMeter(secret)
	if _, err := setupOnlyMeter.Stripe().ProcessWebhook(setupPayload, setupSig, "", now, setupOnlyMeter); err != nil {
		t.Fatalf("setup only failed: %v", err)
	}
	snap := setupOnlyMeter.Stripe().Snapshot(0, now)
	if snap.SubscriptionStatus != "free_core_unmetered" || snap.PaymentMethodStatus != "elements_attached_verified" {
		t.Fatalf("unexpected setup_intent snapshot: %+v", snap)
	}
}
