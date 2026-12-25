// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/devloperdevesh/FaultPlane/internal/billing"
	"github.com/devloperdevesh/FaultPlane/internal/telemetry"
)

func TestGatewayMetersChatFailoverEnforcesQuotaAndHandlesStripeWebhook(t *testing.T) {
	stripeSecret := "whsec_gateway_integration_test"
	t.Setenv("STRIPE_WEBHOOK_SECRET", stripeSecret)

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
		userTokenVerifier{},
	)

	// 1. Trigger a proxied chat request that fails over to backup
	chatReq := httptest.NewRequest(
		http.MethodPost,
		"/v1/chat/completions",
		strings.NewReader(`{"model":"llama3.2","stream":true}`),
	)
	chatReq.Header.Set("Content-Type", "application/json")
	chatReq.Header.Set("X-FaultPlane-Tenant-ID", "org-metered-01")
	chatRec := httptest.NewRecorder()
	handler.ServeHTTP(chatRec, chatReq)
	if chatRec.Code != http.StatusOK {
		t.Fatalf("proxy failover status = %d, want 200: %s", chatRec.Code, chatRec.Body.String())
	}

	// 2. Verify ledger metered the wire bytes and failure-masked loop without double counting on read
	fetchLedger := func() billing.LedgerResponse {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/billing/ledger", nil))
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
	if first.WireMetrics.WirePackets != 1 || second.WireMetrics.WirePackets != 1 {
		t.Fatalf("billing GET should not self-inflate packets: first=%d second=%d", first.WireMetrics.WirePackets, second.WireMetrics.WirePackets)
	}
	if first.WireMetrics.EgressBytes == 0 || first.WireMetrics.IngestedBytes == 0 {
		t.Fatalf("expected non-zero ingress/egress wire bytes, got %+v", first.WireMetrics)
	}

	// 3. Enforce hard quota limit = 1 -> next /v1/chat/completions must return 429 before proxying
	quotaRec := httptest.NewRecorder()
	handler.ServeHTTP(quotaRec, httptest.NewRequest(
		http.MethodPost,
		"/api/billing/quota",
		strings.NewReader(`{"quota_limit_loops":1,"hard_cap_enabled":true}`),
	))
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

	// 4. Verify Stripe Elements webhook signature passes through router cleanly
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
}
