// SPDX-License-Identifier: Apache-2.0

package api

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/devloperdevesh/FaultPlane/internal/billing"
)

func TestBillingHandlersEndToEnd(t *testing.T) {
	stripeSecret := "whsec_api_handler_test_2026"
	meter := billing.NewMeter(stripeSecret)

	// 1. Ingest failure-masked loops & verify rate calculation
	ingestBody := []byte(`{"tenant_id":"acme-corp","ingress_bytes":4096,"egress_bytes":8192,"wire_packets":4,"inference_loops":15000,"failure_masked_loops":12000,"tool_call_hops":36000}`)
	req := httptest.NewRequest(http.MethodPost, "/api/billing/ingest", bytes.NewReader(ingestBody))
	rec := httptest.NewRecorder()
	BillingMeterEventHandler(meter).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("ingest status = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	// 2. Fetch JSON ledger
	ledgerReq := httptest.NewRequest(http.MethodGet, "/api/billing/ledger", nil)
	ledgerRec := httptest.NewRecorder()
	BillingLedgerHandler(meter).ServeHTTP(ledgerRec, ledgerReq)
	if ledgerRec.Code != http.StatusOK {
		t.Fatalf("ledger GET status = %d, want 200", ledgerRec.Code)
	}
	var ledger billing.LedgerResponse
	if err := json.Unmarshal(ledgerRec.Body.Bytes(), &ledger); err != nil {
		t.Fatalf("decode ledger JSON: %v", err)
	}
	if ledger.WireMetrics.FailureMaskedLoops != 12000 {
		t.Fatalf("FailureMaskedLoops = %d, want 12000", ledger.WireMetrics.FailureMaskedLoops)
	}
	if ledger.CostSummary.BillableLoops != 2000 {
		t.Fatalf("BillableLoops = %d, want 2000", ledger.CostSummary.BillableLoops)
	}

	// 3. Fetch CSV export
	csvReq := httptest.NewRequest(http.MethodGet, "/api/billing/ledger?format=csv", nil)
	csvRec := httptest.NewRecorder()
	BillingLedgerHandler(meter).ServeHTTP(csvRec, csvReq)
	if csvRec.Code != http.StatusOK {
		t.Fatalf("CSV GET status = %d, want 200", csvRec.Code)
	}
	if !strings.Contains(csvRec.Header().Get("Content-Type"), "text/csv") {
		t.Fatalf("expected text/csv Content-Type, got %q", csvRec.Header().Get("Content-Type"))
	}
	if !strings.Contains(csvRec.Body.String(), "TENANT,acme-corp") {
		t.Fatalf("expected TENANT,acme-corp row in CSV export")
	}

	// 4. Enforce hard quota cap below current usage -> subsequent ingest returns 429
	quotaBody := []byte(`{"quota_limit_loops":12000,"hard_cap_enabled":true,"plan_tier":"Shield™ Pro Metered"}`)
	quotaReq := httptest.NewRequest(http.MethodPost, "/api/billing/quota", bytes.NewReader(quotaBody))
	quotaRec := httptest.NewRecorder()
	BillingQuotaHandler(meter).ServeHTTP(quotaRec, quotaReq)
	if quotaRec.Code != http.StatusOK {
		t.Fatalf("quota POST status = %d, want 200: %s", quotaRec.Code, quotaRec.Body.String())
	}

	blockedReq := httptest.NewRequest(http.MethodPost, "/api/billing/ingest", bytes.NewReader([]byte(`{"tenant_id":"acme-corp","failure_masked_loops":10}`)))
	blockedRec := httptest.NewRecorder()
	BillingMeterEventHandler(meter).ServeHTTP(blockedRec, blockedReq)
	if blockedRec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected HTTP 429 under hard quota enforcement, got %d", blockedRec.Code)
	}

	// 5. Verify signed Ed25519 hardware license
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	claims := billing.LicenseClaims{
		LicenseID:           "LIC-API-01",
		TenantID:            "acme-corp",
		Organization:        "Acme Corp",
		PlanTier:            "FaultPlane Enterprise Metered",
		QuotaLoops:          250000,
		IssuedAt:            time.Now().UTC().Add(-time.Minute).Format(time.RFC3339),
		ExpiresAt:           time.Now().UTC().Add(time.Hour).Format(time.RFC3339),
		HardwareFingerprint: meter.License().HardwareFingerprint(),
	}
	sig := ed25519.Sign(priv, billing.CanonicalLicenseMessage(claims))
	licPayload, _ := json.Marshal(licenseVerifyRequest{
		Claims:       claims,
		SignatureHex: hex.EncodeToString(sig),
		PublicKeyHex: hex.EncodeToString(pub),
	})
	licReq := httptest.NewRequest(http.MethodPost, "/api/billing/license/verify", bytes.NewReader(licPayload))
	licRec := httptest.NewRecorder()
	BillingLicenseVerifyHandler(meter).ServeHTTP(licRec, licReq)
	if licRec.Code != http.StatusOK {
		t.Fatalf("license verify status = %d, want 200: %s", licRec.Code, licRec.Body.String())
	}

	// 6. Verify Stripe webhook handler rejects invalid signatures and processes valid HMAC webhooks
	stripePayload := []byte(`{"id":"evt_api_1","type":"payment_intent.succeeded","livemode":false,"data":{"object":{"id":"pi_1","customer":"cus_acme","amount_received":5000,"currency":"usd","status":"succeeded"}}}`)
	badSigReq := httptest.NewRequest(http.MethodPost, "/api/billing/stripe/webhook", bytes.NewReader(stripePayload))
	badSigReq.Header.Set("Stripe-Signature", "t=1234,v1=deadbeef")
	badSigRec := httptest.NewRecorder()
	BillingStripeWebhookHandler(meter).ServeHTTP(badSigRec, badSigReq)
	if badSigRec.Code != http.StatusUnauthorized {
		t.Fatalf("invalid Stripe signature status = %d, want 401", badSigRec.Code)
	}

	validSig := billing.ComputeStripeSignature(stripePayload, stripeSecret, time.Now().UTC())
	goodSigReq := httptest.NewRequest(http.MethodPost, "/api/billing/stripe/webhook", bytes.NewReader(stripePayload))
	goodSigReq.Header.Set("Stripe-Signature", validSig)
	goodSigRec := httptest.NewRecorder()
	BillingStripeWebhookHandler(meter).ServeHTTP(goodSigRec, goodSigReq)
	if goodSigRec.Code != http.StatusOK {
		t.Fatalf("valid Stripe signature status = %d, want 200: %s", goodSigRec.Code, goodSigRec.Body.String())
	}
}
