// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devloperdevesh/FaultPlane/internal/api"
	"github.com/devloperdevesh/FaultPlane/internal/billing"
	"github.com/devloperdevesh/FaultPlane/internal/control"
	"github.com/devloperdevesh/FaultPlane/internal/telemetry"
)

func TestGatewayMetersChatFailoverEnforcesQuotaAndHandlesStripeWebhook(t *testing.T) {
	stripeSecret := "whsec_gateway_integration_test"
	adminToken := "fp-admin-secret-token"
	t.Setenv("STRIPE_WEBHOOK_SECRET", stripeSecret)
	t.Setenv("FAULTPLANE_BILLING_ADMIN_TOKEN", adminToken)

	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "primary overloaded", http.StatusServiceUnavailable)
	}))
	defer primary.Close()

	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"ok\":true}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer backup.Close()

	t.Setenv("OLLAMA_BASE_URL", primary.URL+"/v1")
	t.Setenv("UPSTREAM_BASE_URL", "")
	t.Setenv("BACKUP_UPSTREAM_URL", backup.URL+"/v1")

	registry := telemetry.NewRegistry()
	collector := telemetry.NewCollector(registry)
	handler := NewRouterWithEngineAndVerifier(
		registry,
		collector,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		NewRoutingEngine(),
		userTokenVerifier{"tok-user": "alice"},
	)

	// 0. Unauthenticated billing access must fail closed even on mutation endpoints
	for _, route := range []string{"/api/billing/ledger", "/api/billing/quota", "/api/billing/ingest", "/api/billing/license/verify"} {
		method := http.MethodPost
		if route == "/api/billing/ledger" {
			method = http.MethodGet
		}
		unauthReq := httptest.NewRequest(method, route, strings.NewReader(`{}`))
		unauthReq.RemoteAddr = "203.0.113.10:4444"
		unauthRec := httptest.NewRecorder()
		handler.ServeHTTP(unauthRec, unauthReq)
		if unauthRec.Code != http.StatusUnauthorized && unauthRec.Code != http.StatusForbidden {
			t.Fatalf("expected unauthenticated remote %s %s rejected, got %d", method, route, unauthRec.Code)
		}
	}

	// 1. Trigger a proxied chat request with spoofed unauthenticated tenant header -> attributed safely to default-workspace
	chatReq := httptest.NewRequest(
		http.MethodPost,
		"/v1/chat/completions",
		strings.NewReader(`{"model":"llama3.2","stream":true}`),
	)
	chatReq.Header.Set("Content-Type", "application/json")
	chatReq.Header.Set("X-FaultPlane-Tenant-ID", "spoofed-org-attacker")
	chatRec := httptest.NewRecorder()
	handler.ServeHTTP(chatRec, chatReq)
	if chatRec.Code != http.StatusOK {
		t.Fatalf("proxy failover status = %d, want 200: %s", chatRec.Code, chatRec.Body.String())
	}

	// 2. Verify ledger metered the wire bytes and failure-masked loop without trusting unauthenticated tenant header
	fetchLedger := func() billing.LedgerResponse {
		req := httptest.NewRequest(http.MethodGet, "/api/billing/ledger", nil)
		req.Header.Set("X-FaultPlane-Billing-Admin-Token", adminToken)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/billing/ledger status = %d, want 200", rec.Code)
		}
		var out billing.LedgerResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode ledger: %v", err)
		}
		return out
	}

	first := fetchLedger()
	second := fetchLedger()

	if first.WireMetrics.FailureMaskedLoops != 1 {
		t.Fatalf("FailureMaskedLoops = %d, want 1", first.WireMetrics.FailureMaskedLoops)
	}
	if len(first.Tenants) != 1 || first.Tenants[0].TenantID != "default-workspace" {
		t.Fatalf("expected default-workspace attribution without auth, got %+v", first.Tenants)
	}
	if first.WireMetrics.WirePackets != 1 || second.WireMetrics.WirePackets != 1 {
		t.Fatalf("billing GET should not self-inflate packets: first=%d second=%d", first.WireMetrics.WirePackets, second.WireMetrics.WirePackets)
	}
	if first.WireMetrics.EgressBytes == 0 || first.WireMetrics.IngestedBytes == 0 {
		t.Fatalf("expected non-zero ingress/egress wire bytes, got %+v", first.WireMetrics)
	}

	// 3. Enforce hard quota limit = 1 -> next /v1/chat/completions must return 429 before proxying
	quotaReq := httptest.NewRequest(
		http.MethodPost,
		"/api/billing/quota",
		strings.NewReader(`{"quota_limit_loops":1,"hard_cap_enabled":true}`),
	)
	quotaReq.Header.Set("X-FaultPlane-Billing-Admin-Token", adminToken)
	quotaRec := httptest.NewRecorder()
	handler.ServeHTTP(quotaRec, quotaReq)
	if quotaRec.Code != http.StatusOK {
		t.Fatalf("POST /api/billing/quota status = %d, want 200", quotaRec.Code)
	}

	blockedRec := httptest.NewRecorder()
	handler.ServeHTTP(blockedRec, httptest.NewRequest(
		http.MethodPost,
		"/v1/chat/completions",
		strings.NewReader(`{"model":"llama3.2"}`),
	))
	if blockedRec.Code != http.StatusTooManyRequests {
		t.Fatalf("hard quota limit status = %d, want 429: %s", blockedRec.Code, blockedRec.Body.String())
	}

	// 4. Verify Stripe Elements webhook signature passes through router cleanly without inflating subscription state on setup_intent
	payload := []byte(`{"id":"evt_gw_1","type":"setup_intent.succeeded","livemode":false,"data":{"object":{"id":"seti_1","customer":"cus_gw_01","status":"succeeded"}}}`)
	sig := billing.ComputeStripeSignature(payload, stripeSecret, time.Now().UTC())
	whReq := httptest.NewRequest(http.MethodPost, "/api/billing/stripe/webhook", bytes.NewReader(payload))
	whReq.Header.Set("Stripe-Signature", sig)
	whRec := httptest.NewRecorder()
	handler.ServeHTTP(whRec, whReq)
	if whRec.Code != http.StatusOK {
		t.Fatalf("webhook status = %d, want 200: %s", whRec.Code, whRec.Body.String())
	}

	afterWH := fetchLedger()
	if !afterWH.Stripe.WebhookSecretConfigured || afterWH.Stripe.VerifiedWebhooksCount != 1 {
		t.Fatalf("expected verified Stripe webhook state in ledger, got %+v", afterWH.Stripe)
	}
	if afterWH.Stripe.SubscriptionStatus != "free_core_unmetered" {
		t.Fatalf("setup_intent.succeeded must not activate subscription status, got %q", afterWH.Stripe.SubscriptionStatus)
	}
}

func TestGatewayBackup4xxDoesNotCountMaskedAndConcurrentQuotaNeverOvershoots(t *testing.T) {
	adminToken := "fp-admin-concurrent"
	t.Setenv("FAULTPLANE_BILLING_ADMIN_TOKEN", adminToken)

	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "primary unavailable", http.StatusServiceUnavailable)
	}))
	defer primary.Close()

	var returnOK atomic.Bool
	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if returnOK.Load() {
			time.Sleep(20 * time.Millisecond)
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{"ok":true}`)
			return
		}
		http.Error(w, "bad prompt", http.StatusBadRequest)
	}))
	defer backup.Close()

	t.Setenv("OLLAMA_BASE_URL", primary.URL+"/v1")
	t.Setenv("UPSTREAM_BASE_URL", "")
	t.Setenv("BACKUP_UPSTREAM_URL", backup.URL+"/v1")

	registry := telemetry.NewRegistry()
	collector := telemetry.NewCollector(registry)
	ctrl := control.NewController(nil, collector, nil)
	telemetryStore := api.NewTelemetryStore()
	handler := NewRouterWithEngineAndVerifier(
		registry,
		collector,
		nil,
		telemetryStore,
		nil,
		nil,
		ctrl,
		nil,
		NewRoutingEngine(),
		userTokenVerifier{"user-tok": "u-1"},
	)

	// Set hard quota = 1
	quotaReq := httptest.NewRequest(http.MethodPost, "/api/billing/quota", strings.NewReader(`{"quota_limit_loops":1,"hard_cap_enabled":true}`))
	quotaReq.Header.Set("X-FaultPlane-Billing-Admin-Token", adminToken)
	quotaRec := httptest.NewRecorder()
	handler.ServeHTTP(quotaRec, quotaReq)
	if quotaRec.Code != http.StatusOK {
		t.Fatalf("quota status = %d", quotaRec.Code)
	}

	// 1. Chunked failover with backup HTTP 400 must release reserved quota and record 0 masked loops (while recording chunked ingress)
	chunkedBody := strings.NewReader(`{"model":"llama3.2"}`)
	badBackupReq := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", io.NopCloser(chunkedBody))
	badBackupReq.ContentLength = -1
	badBackupRec := httptest.NewRecorder()
	handler.ServeHTTP(badBackupRec, badBackupReq)
	if badBackupRec.Code != http.StatusBadRequest {
		t.Fatalf("expected backup 400 pass-through, got %d", badBackupRec.Code)
	}

	// 2. Concurrent failovers against remaining quota = 1 must admit ONLY 1 request
	returnOK.Store(true)
	var okCount atomic.Int32
	var throttledCount atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"llama3.2"}`))
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			switch rec.Code {
			case http.StatusOK:
				okCount.Add(1)
			case http.StatusTooManyRequests:
				throttledCount.Add(1)
			}
		}()
	}
	wg.Wait()

	if okCount.Load() != 1 || throttledCount.Load() != 5 {
		t.Fatalf("concurrent hard cap overshoot: ok=%d throttled=%d", okCount.Load(), throttledCount.Load())
	}

	// 3. /api/recover must also respect hard quota cap
	recReq := httptest.NewRequest(http.MethodPost, "/api/recover", strings.NewReader(`{"workflow_id":"wf-1"}`))
	recReq.Header.Set("Authorization", "Bearer user-tok")
	recRes := httptest.NewRecorder()
	handler.ServeHTTP(recRes, recReq)
	if recRes.Code != http.StatusTooManyRequests {
		t.Fatalf("expected /api/recover to return 429 when hard cap exhausted, got %d: %s", recRes.Code, recRes.Body.String())
	}

	// Verify ledger totals & chunked ingress recorded
	ledgerReq := httptest.NewRequest(http.MethodGet, "/api/billing/ledger", nil)
	ledgerReq.Header.Set("X-FaultPlane-Billing-Admin-Token", adminToken)
	ledgerRec := httptest.NewRecorder()
	handler.ServeHTTP(ledgerRec, ledgerReq)
	var ledger billing.LedgerResponse
	if err := json.Unmarshal(ledgerRec.Body.Bytes(), &ledger); err != nil {
		t.Fatalf("decode ledger: %v", err)
	}
	if ledger.WireMetrics.FailureMaskedLoops != 1 {
		t.Fatalf("FailureMaskedLoops = %d, want 1 (400 backup must not be counted)", ledger.WireMetrics.FailureMaskedLoops)
	}
	if ledger.WireMetrics.IngestedBytes < uint64(len(`{"model":"llama3.2"}`)) {
		t.Fatalf("expected chunked ingress bytes recorded, got %d", ledger.WireMetrics.IngestedBytes)
	}
}
