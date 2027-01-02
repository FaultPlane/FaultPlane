// SPDX-License-Identifier: Apache-2.0

package billing

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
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

func TestLicenseParsingWildcardRevokeLifecycleAndConcurrency(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)

	claims := LicenseClaims{
		LicenseID:           "LIC-ENT-KEY-99",
		TenantID:            "org-acme-prod",
		Organization:        "Acme AI Corp",
		PlanTier:            "FaultPlane Enterprise Metered",
		QuotaLoops:          5_000_000,
		IssuedAt:            now.Add(-time.Minute).Format(time.RFC3339),
		ExpiresAt:           now.Add(24 * time.Hour).Format(time.RFC3339),
		HardwareFingerprint: "*",
	}

	// 1. ParseSignedLicenseKey must reject valid JSON followed by malformed trailing bytes
	validKey, err := EncodeSignedLicenseKey(claims, priv)
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(validKey, ".")
	payloadBytes, _ := base64.RawURLEncoding.DecodeString(parts[1])
	trailingGarbageKey := SignedLicenseKeyPrefix +
		base64.RawURLEncoding.EncodeToString(append(payloadBytes, []byte(" trailing")...)) +
		"." + parts[2]
	if _, _, err := ParseSignedLicenseKey(trailingGarbageKey); !errors.Is(err, ErrLicenseMalformed) {
		t.Fatalf("expected ErrLicenseMalformed for trailing garbage payload, got %v", err)
	}

	// 2. Real lifecycle attach/detach callbacks execute on verified init and lock transitions
	meter := NewMeterWithConfig(MeterConfig{
		LicensePublicKeyHex: hex.EncodeToString(pub),
	})
	verifier := meter.License()
	hookCtrl := NewDataPlaneHookController(nil)

	var attachCalls atomic.Int32
	var detachCalls atomic.Int32
	var runtimeAttached atomic.Bool
	hookCtrl.SetLifecycleCallbacks(
		func(_ context.Context) error {
			attachCalls.Add(1)
			runtimeAttached.Store(true)
			return nil
		},
		func() error {
			detachCalls.Add(1)
			runtimeAttached.Store(false)
			return nil
		},
	)

	if _, err := verifier.VerifySignedKeyString(validKey, "Acme AI Corp", "org-acme-prod", "", now, meter); err != nil {
		t.Fatalf("VerifySignedKeyString: %v", err)
	}
	if _, err := hookCtrl.InitializeHooks(context.Background(), verifier, meter, now); err != nil {
		t.Fatalf("InitializeHooks: %v", err)
	}
	if attachCalls.Load() != 1 || !runtimeAttached.Load() {
		t.Fatalf("expected onAttach to activate runtime once, attachCalls=%d attached=%v", attachCalls.Load(), runtimeAttached.Load())
	}

	// ForceLock detaches runtime hooks cleanly
	hookCtrl.ForceLock("REVOKED", "LIC-ENT-KEY-99", "Admin lock", now)
	if detachCalls.Load() == 0 || runtimeAttached.Load() {
		t.Fatalf("expected onDetach on ForceLock, detachCalls=%d attached=%v", detachCalls.Load(), runtimeAttached.Load())
	}

	// 3. Wildcard revocation blocks subsequent re-verification of all licenses
	verifier.Revoke("*", "Global security rotation", meter)
	if _, err := verifier.VerifySignedKeyString(validKey, "Acme AI Corp", "org-acme-prod", "", now, meter); !errors.Is(err, ErrLicenseRevoked) {
		t.Fatalf("expected wildcard Revoke('*') to block re-verification, got %v", err)
	}

	// 4. Concurrent Revoke vs VerifyWithRegistration stays serialized cleanly
	raceMeter := NewMeterWithConfig(MeterConfig{
		LicensePublicKeyHex: hex.EncodeToString(pub),
	})
	raceVerifier := raceMeter.License()
	raceClaims := claims
	raceClaims.LicenseID = "LIC-RACE-01"
	msg := CanonicalLicenseMessage(raceClaims)
	sigHex := hex.EncodeToString(ed25519.Sign(priv, msg))

	var wg sync.WaitGroup
	var verifiedSuccess atomic.Int32
	var unexpectedErr atomic.Int32
	var triggerRevokeOnce sync.Once
	revokeReady := make(chan struct{})

	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, verifyErr := raceVerifier.VerifyWithRegistration(
				raceClaims,
				sigHex,
				"Acme AI Corp",
				"org-acme-prod",
				"",
				now,
				raceMeter,
			)
			if verifyErr == nil {
				verifiedSuccess.Add(1)
				triggerRevokeOnce.Do(func() { close(revokeReady) })
			} else if !errors.Is(verifyErr, ErrLicenseRevoked) {
				unexpectedErr.Add(1)
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-revokeReady
		raceVerifier.Revoke("LIC-RACE-01", "Race revoke", raceMeter)
	}()
	wg.Wait()

	if unexpectedErr.Load() != 0 {
		t.Fatalf("unexpected non-revocation error count = %d", unexpectedErr.Load())
	}
	if verifiedSuccess.Load() == 0 {
		t.Fatalf("expected at least one VerifyWithRegistration call to succeed before revocation")
	}

	finalStatus := raceVerifier.StatusAt(now, raceMeter)
	if finalStatus.Verified || !finalStatus.Revoked || finalStatus.Status != "REVOKED" {
		t.Fatalf("expected serialized end state to be REVOKED, got %+v", finalStatus)
	}
}
