// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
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

	// 5. Revoking the license immediately re-locks sub-kernel hooks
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
}
