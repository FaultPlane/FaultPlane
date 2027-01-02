// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/devloperdevesh/FaultPlane/internal/api"
	"github.com/devloperdevesh/FaultPlane/internal/billing"
	"github.com/devloperdevesh/FaultPlane/internal/telemetry"
)

func TestOnboardingEd25519LicenseGateAndHookInitialization(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	_, wrongPriv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}

	adminToken := "fp-onboarding-admin-token"
	t.Setenv("FAULTPLANE_LICENSE_PUBLIC_KEY", hex.EncodeToString(pub))
	t.Setenv("FAULTPLANE_REVOKED_LICENSE_IDS", "LIC-BLOCKED-99")
	t.Setenv("FAULTPLANE_BILLING_ADMIN_TOKEN", adminToken)

	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "primary unavailable", http.StatusServiceUnavailable)
	}))
	defer primary.Close()

	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"ok\":true}\n\n")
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
		userTokenVerifier{"tok-1": "operator-1"},
	)

	doReq := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-FaultPlane-Billing-Admin-Token", adminToken)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// 1. Remote unauthenticated caller cannot access onboarding lock controls
	unauth := httptest.NewRequest(http.MethodPost, "/api/onboarding/hooks/initialize", strings.NewReader(`{}`))
	unauth.RemoteAddr = "203.0.113.55:9000"
	unauthRec := httptest.NewRecorder()
	handler.ServeHTTP(unauthRec, unauth)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated initialize, got %d", unauthRec.Code)
	}

	// 2. Hook initialization before Ed25519 verification fails closed (403)
	bypassRec := doReq(http.MethodPost, "/api/onboarding/hooks/initialize", `{}`)
	if bypassRec.Code != http.StatusForbidden {
		t.Fatalf("expected unverified hook init to fail with 403, got %d: %s", bypassRec.Code, bypassRec.Body.String())
	}

	// 3. Invalid Ed25519 signature returns 401 and leaves hooks locked
	now := time.Now().UTC()
	validClaims := billing.LicenseClaims{
		LicenseID:           "LIC-ONB-2026-01",
		TenantID:            "org-shield-01",
		Organization:        "Shield Systems",
		PlanTier:            "FaultPlane Enterprise Metered",
		QuotaLoops:          5_000_000,
		IssuedAt:            now.Add(-time.Minute).Format(time.RFC3339),
		ExpiresAt:           now.Add(24 * time.Hour).Format(time.RFC3339),
		HardwareFingerprint: "*",
	}
	forgedKey, err := billing.EncodeSignedLicenseKey(validClaims, wrongPriv)
	if err != nil {
		t.Fatal(err)
	}
	verifyBody, _ := json.Marshal(map[string]interface{}{
		"signed_key_string": forgedKey,
		"organization":      "Shield Systems",
		"tenant_id":         "org-shield-01",
		"initialize_hooks":  true,
	})
	badRec := doReq(http.MethodPost, "/api/onboarding/license/verify", string(verifyBody))
	if badRec.Code != http.StatusUnauthorized {
		t.Fatalf("forged key verify status = %d, want 401: %s", badRec.Code, badRec.Body.String())
	}
	var badSnap api.OnboardingLicenseSnapshot
	if err := json.Unmarshal(badRec.Body.Bytes(), &badSnap); err != nil {
		t.Fatalf("decode failed verify response: %v", err)
	}
	if badSnap.License.Verified || !badSnap.DataPlane.DeploymentLocked || badSnap.DataPlane.HooksInitialized {
		t.Fatalf("expected failed verify to keep hooks locked, got %+v", badSnap)
	}

	// 3b. Proxy failover is blocked (403) before verification & hook initialization
	lockedFailoverReq := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"llama3.2"}`))
	lockedFailoverRec := httptest.NewRecorder()
	handler.ServeHTTP(lockedFailoverRec, lockedFailoverReq)
	if lockedFailoverRec.Code != http.StatusForbidden {
		t.Fatalf("expected locked failover to return 403, got %d: %s", lockedFailoverRec.Code, lockedFailoverRec.Body.String())
	}

	// 4. Valid signed key string + registration parameters verifies cleanly, then /api/onboarding/hooks/initialize unlocks
	validKey, err := billing.EncodeSignedLicenseKey(validClaims, priv)
	if err != nil {
		t.Fatal(err)
	}
	goodVerifyBody, _ := json.Marshal(map[string]interface{}{
		"signed_key_string": validKey,
		"organization":      "Shield Systems",
		"tenant_id":         "org-shield-01",
		"initialize_hooks":  false,
	})
	okVerify := doReq(http.MethodPost, "/api/onboarding/license/verify", string(goodVerifyBody))
	if okVerify.Code != http.StatusOK {
		t.Fatalf("valid verify status = %d, want 200: %s", okVerify.Code, okVerify.Body.String())
	}

	initRec := doReq(http.MethodPost, "/api/onboarding/hooks/initialize", `{}`)
	if initRec.Code != http.StatusOK {
		t.Fatalf("initialize hooks status = %d, want 200: %s", initRec.Code, initRec.Body.String())
	}
	var snap api.OnboardingLicenseSnapshot
	if err := json.Unmarshal(initRec.Body.Bytes(), &snap); err != nil {
		t.Fatalf("decode onboarding snapshot: %v", err)
	}
	if !snap.License.Verified || snap.DataPlane.DeploymentLocked || !snap.DataPlane.HooksInitialized || len(snap.DataPlane.Hooks) == 0 {
		t.Fatalf("expected verified + initialized hooks, got %+v", snap)
	}

	// 4b. Failover succeeds (200) once Ed25519 license is verified and hooks are initialized
	activeFailoverReq := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"llama3.2"}`))
	activeFailoverRec := httptest.NewRecorder()
	handler.ServeHTTP(activeFailoverRec, activeFailoverReq)
	if activeFailoverRec.Code != http.StatusOK {
		t.Fatalf("expected unlocked failover to return 200, got %d: %s", activeFailoverRec.Code, activeFailoverRec.Body.String())
	}

	// 4c. Revoke endpoint rejects trailing JSON tokens
	trailingRevoke := doReq(http.MethodPost, "/api/onboarding/license/revoke", `{"license_id":"LIC-OTHER"}{"extra":true}`)
	if trailingRevoke.Code != http.StatusBadRequest {
		t.Fatalf("expected trailing JSON revoke to return 400, got %d", trailingRevoke.Code)
	}

	// 4d. Revoking an unrelated license ID leaves active license & hooks untouched
	otherRevoke := doReq(http.MethodPost, "/api/onboarding/license/revoke", `{"license_id":"LIC-UNRELATED-99","reason":"Pre-block"}`)
	if otherRevoke.Code != http.StatusOK {
		t.Fatalf("unrelated revoke status = %d, want 200: %s", otherRevoke.Code, otherRevoke.Body.String())
	}
	var afterOtherRevoke api.OnboardingLicenseSnapshot
	if err := json.Unmarshal(otherRevoke.Body.Bytes(), &afterOtherRevoke); err != nil {
		t.Fatalf("decode unrelated revoke snapshot: %v", err)
	}
	if !afterOtherRevoke.License.Verified || afterOtherRevoke.DataPlane.DeploymentLocked || !afterOtherRevoke.DataPlane.HooksInitialized {
		t.Fatalf("revoking unrelated ID should preserve active license & hooks: %+v", afterOtherRevoke)
	}

	// 5. Revoking the active license immediately re-locks sub-kernel hooks and blocks failover
	revokeRec := doReq(http.MethodPost, "/api/onboarding/license/revoke", `{"license_id":"LIC-ONB-2026-01","reason":"Operator rotation"}`)
	if revokeRec.Code != http.StatusOK {
		t.Fatalf("revoke status = %d, want 200: %s", revokeRec.Code, revokeRec.Body.String())
	}
	var afterRevoke api.OnboardingLicenseSnapshot
	if err := json.Unmarshal(revokeRec.Body.Bytes(), &afterRevoke); err != nil {
		t.Fatalf("decode revoke snapshot: %v", err)
	}
	if afterRevoke.License.Verified || !afterRevoke.License.Revoked || !afterRevoke.DataPlane.DeploymentLocked || afterRevoke.DataPlane.HooksInitialized {
		t.Fatalf("expected revoked license to lock hooks: %+v", afterRevoke)
	}

	relockedFailoverReq := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"llama3.2"}`))
	relockedFailoverRec := httptest.NewRecorder()
	handler.ServeHTTP(relockedFailoverRec, relockedFailoverReq)
	if relockedFailoverRec.Code != http.StatusForbidden {
		t.Fatalf("expected failover to be re-locked (403) after revoke, got %d: %s", relockedFailoverRec.Code, relockedFailoverRec.Body.String())
	}
}
