// SPDX-License-Identifier: Apache-2.0

package billing

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestSignedLicenseKeyEncodeParseAndVerificationLifecycle(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	meter := NewMeterWithConfig(MeterConfig{
		LicensePublicKeyHex: hex.EncodeToString(pub),
		RevokedLicenseIDs:   "LIC-REVOKED-ENV-01",
	})
	verifier := meter.License()
	hookCtrl := NewDataPlaneHookController(nil)

	// 1. Unverified node cannot initialize sub-kernel hooks
	state, err := hookCtrl.InitializeHooks(context.Background(), verifier, meter, now)
	if !errors.Is(err, ErrDeploymentLocked) || !state.DeploymentLocked || state.HooksInitialized {
		t.Fatalf("expected ErrDeploymentLocked on unverified node, got err=%v state=%+v", err, state)
	}

	// 2. Malformed signed key strings fail cleanly before touching hooks
	for _, malformed := range []string{
		"",
		"not-a-key",
		"FPLIC1.onlyone",
		"FPLIC1.notbase64!.abcd",
		"FPLIC1.e30.c2hvcnQ",
	} {
		if _, err := verifier.VerifySignedKeyString(malformed, "Acme AI", "org-acme", "", now, meter); !errors.Is(err, ErrLicenseMalformed) {
			t.Fatalf("malformed key %q: got err=%v, want ErrLicenseMalformed", malformed, err)
		}
	}

	// 3. Generate valid compact Ed25519 key string and test registration cross-checking
	claims := LicenseClaims{
		LicenseID:           "LIC-ENT-KEY-01",
		TenantID:            "org-acme-prod",
		Organization:        "Acme AI Corp",
		PlanTier:            "FaultPlane Enterprise Metered",
		QuotaLoops:          2_500_000,
		IssuedAt:            now.Add(-time.Hour).Format(time.RFC3339),
		ExpiresAt:           now.Add(2 * time.Hour).Format(time.RFC3339),
		HardwareFingerprint: "*",
	}
	signedKey, err := EncodeSignedLicenseKey(claims, priv)
	if err != nil {
		t.Fatalf("EncodeSignedLicenseKey: %v", err)
	}
	if !strings.HasPrefix(signedKey, SignedLicenseKeyPrefix) {
		t.Fatalf("expected prefix %q in %q", SignedLicenseKeyPrefix, signedKey)
	}

	// Mismatched organization/tenant registration fails cleanly and keeps hooks locked
	if _, err := verifier.VerifySignedKeyString(signedKey, "Wrong Org", "org-acme-prod", "", now, meter); !errors.Is(err, ErrLicenseRegistrationMismatch) {
		t.Fatalf("expected ErrLicenseRegistrationMismatch for wrong org, got %v", err)
	}
	if snap := hookCtrl.Snapshot(verifier, meter, now); !snap.DeploymentLocked {
		t.Fatalf("expected hooks locked after registration mismatch")
	}

	// 4. Valid signed key string + registration parameters verifies cleanly (honestly non-enclave)
	status, err := verifier.VerifySignedKeyString(signedKey, "Acme AI Corp", "org-acme-prod", "LIC-ENT-KEY-01", now, meter)
	if err != nil {
		t.Fatalf("VerifySignedKeyString valid failed: %v", err)
	}
	if !status.Verified || status.EnclaveAttested {
		t.Fatalf("expected verified=true and EnclaveAttested=false, got %+v", status)
	}

	// Context timeout cancels hook initialization before unlocking
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if canceledState, err := hookCtrl.InitializeHooks(canceledCtx, verifier, meter, now); !errors.Is(err, context.Canceled) || canceledState.HooksInitialized {
		t.Fatalf("expected canceled hook init to stay locked, got err=%v state=%+v", err, canceledState)
	}

	// Valid async hook initialization unlocks data-plane hooks
	unlocked, err := hookCtrl.InitializeHooks(context.Background(), verifier, meter, now)
	if err != nil || unlocked.DeploymentLocked || !unlocked.HooksInitialized {
		t.Fatalf("expected hooks initialized, got err=%v state=%+v", err, unlocked)
	}

	// 5. Expiry automatically re-locks sub-kernel hooks
	afterExpiry := hookCtrl.Snapshot(verifier, meter, now.Add(3*time.Hour))
	if !afterExpiry.DeploymentLocked || afterExpiry.HooksInitialized || afterExpiry.LicenseStatus != "EXPIRED" {
		t.Fatalf("expected expired license to re-lock hooks, got %+v", afterExpiry)
	}

	// 6. Env-revoked license is blocked
	revokedClaims := claims
	revokedClaims.LicenseID = "LIC-REVOKED-ENV-01"
	revokedKey, err := EncodeSignedLicenseKey(revokedClaims, priv)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := verifier.VerifySignedKeyString(revokedKey, "Acme AI Corp", "org-acme-prod", "", now, meter); !errors.Is(err, ErrLicenseRevoked) {
		t.Fatalf("expected ErrLicenseRevoked for pre-revoked license, got %v", err)
	}

	// 7. Re-verify valid license + initialize, then dynamic Revoke() immediately re-locks hooks
	if _, err := verifier.VerifySignedKeyString(signedKey, "Acme AI Corp", "org-acme-prod", "", now, meter); err != nil {
		t.Fatalf("re-verify failed: %v", err)
	}
	if _, err := hookCtrl.InitializeHooks(context.Background(), verifier, meter, now); err != nil {
		t.Fatalf("re-init hooks failed: %v", err)
	}
	revokedStatus := verifier.Revoke("LIC-ENT-KEY-01", "Compromised workstation key", meter)
	if revokedStatus.Verified || !revokedStatus.Revoked || revokedStatus.Status != "REVOKED" {
		t.Fatalf("unexpected revoked status: %+v", revokedStatus)
	}
	lockedAgain := hookCtrl.Snapshot(verifier, meter, now)
	if !lockedAgain.DeploymentLocked || lockedAgain.HooksInitialized {
		t.Fatalf("expected dynamic revocation to immediately lock hooks: %+v", lockedAgain)
	}
}
