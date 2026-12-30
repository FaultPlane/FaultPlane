// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/devloperdevesh/FaultPlane/internal/billing"
)

// OnboardingLicenseSnapshot combines the Ed25519 corporate license state with the
// sub-kernel data-plane deployment lock and hook readiness state.
type OnboardingLicenseSnapshot struct {
	License    billing.LicenseStatus      `json:"license"`
	DataPlane  billing.DataPlaneHookState `json:"data_plane"`
	ObservedAt time.Time                  `json:"observed_at"`
}

type onboardingVerifyRequest struct {
	SignedKeyString string                 `json:"signed_key_string,omitempty"`
	Claims          *billing.LicenseClaims `json:"claims,omitempty"`
	SignatureHex    string                 `json:"signature_hex,omitempty"`
	Organization    string                 `json:"organization,omitempty"`
	TenantID        string                 `json:"tenant_id,omitempty"`
	LicenseID       string                 `json:"license_id,omitempty"`
	InitializeHooks bool                   `json:"initialize_hooks,omitempty"`
}

type onboardingRevokeRequest struct {
	LicenseID string `json:"license_id,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

func buildOnboardingSnapshot(
	meter *billing.Meter,
	hooks *billing.DataPlaneHookController,
	now time.Time,
) OnboardingLicenseSnapshot {
	var license billing.LicenseStatus
	var verifier *billing.LicenseVerifier
	if meter != nil && meter.License() != nil {
		verifier = meter.License()
		license = verifier.StatusAt(now, meter)
	}
	var hookState billing.DataPlaneHookState
	if hooks != nil {
		hookState = hooks.Snapshot(verifier, meter, now)
	} else {
		hookState = billing.NewDataPlaneHookController(nil).Snapshot(verifier, meter, now)
	}
	return OnboardingLicenseSnapshot{
		License:    license,
		DataPlane:  hookState,
		ObservedAt: now.UTC(),
	}
}

// OnboardingLicenseStatusHandler returns the current Ed25519 corporate license state
// and sub-kernel deployment lock status without advancing or bypassing hooks.
func OnboardingLicenseStatusHandler(
	meter *billing.Meter,
	hooks *billing.DataPlaneHookController,
) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if meter == nil || meter.License() == nil {
			http.Error(w, "license verifier unavailable", http.StatusServiceUnavailable)
			return
		}
		snap := buildOnboardingSnapshot(meter, hooks, time.Now().UTC())
		writeBillingJSON(w, http.StatusOK, snap)
	})
}

// OnboardingLicenseVerifyHandler validates corporate Ed25519 signed key strings or structured
// license claims alongside registration parameters, enforcing hook locks on any failure.
func OnboardingLicenseVerifyHandler(
	meter *billing.Meter,
	hooks *billing.DataPlaneHookController,
) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if meter == nil || meter.License() == nil {
			http.Error(w, "license verifier unavailable", http.StatusServiceUnavailable)
			return
		}

		if err := r.Context().Err(); err != nil {
			writeBillingJSON(w, http.StatusRequestTimeout, map[string]string{"error": "verification request canceled or timed out"})
			return
		}

		var req onboardingVerifyRequest
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&req); err != nil {
			writeBillingJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid corporate license verification payload"})
			return
		}
		if err := decoder.Decode(&struct{}{}); err != io.EOF {
			writeBillingJSON(w, http.StatusBadRequest, map[string]string{"error": "verification request must contain one JSON object"})
			return
		}

		hasKeyString := strings.TrimSpace(req.SignedKeyString) != ""
		hasStructured := req.Claims != nil || strings.TrimSpace(req.SignatureHex) != ""
		if !hasKeyString && !hasStructured {
			writeBillingJSON(w, http.StatusBadRequest, map[string]string{
				"error": "provide either signed_key_string (FPLIC1...) or claims with signature_hex",
			})
			return
		}
		if hasStructured && !hasKeyString && req.Claims == nil {
			writeBillingJSON(w, http.StatusBadRequest, map[string]string{
				"error": "claims object is required when verifying via signature_hex",
			})
			return
		}

		now := time.Now().UTC()
		verifier := meter.License()

		var (
			status billing.LicenseStatus
			err    error
		)
		if hasKeyString {
			status, err = verifier.VerifySignedKeyString(
				req.SignedKeyString,
				req.Organization,
				req.TenantID,
				req.LicenseID,
				now,
				meter,
			)
		} else {
			status, err = verifier.VerifyWithRegistration(
				*req.Claims,
				req.SignatureHex,
				req.Organization,
				req.TenantID,
				req.LicenseID,
				now,
				meter,
			)
		}

		if err != nil {
			if hooks != nil {
				hooks.ForceLock(status.Status, status.LicenseID, err.Error(), now)
			}
			httpStatus := http.StatusUnauthorized
			switch {
			case errors.Is(err, billing.ErrLicenseIssuerUnconfigured):
				httpStatus = http.StatusServiceUnavailable
			case errors.Is(err, billing.ErrLicenseRevoked):
				httpStatus = http.StatusForbidden
			case errors.Is(err, billing.ErrLicenseMalformed), errors.Is(err, billing.ErrLicenseRegistrationMismatch):
				httpStatus = http.StatusBadRequest
			}
			snap := buildOnboardingSnapshot(meter, hooks, now)
			writeBillingJSON(w, httpStatus, map[string]interface{}{
				"error":      err.Error(),
				"license":    snap.License,
				"data_plane": snap.DataPlane,
			})
			return
		}

		if req.InitializeHooks && hooks != nil {
			hookState, initErr := hooks.InitializeHooks(r.Context(), verifier, meter, now)
			if initErr != nil {
				code := http.StatusForbidden
				if errors.Is(initErr, context.DeadlineExceeded) || errors.Is(initErr, context.Canceled) {
					code = http.StatusRequestTimeout
				}
				writeBillingJSON(w, code, map[string]interface{}{
					"error":      initErr.Error(),
					"license":    status,
					"data_plane": hookState,
				})
				return
			}
		}

		snap := buildOnboardingSnapshot(meter, hooks, now)
		writeBillingJSON(w, http.StatusOK, snap)
	})
}

// OnboardingHooksInitializeHandler initializes sub-kernel data-plane hooks only after
// verifying an active, non-expired, non-revoked corporate Ed25519 license.
func OnboardingHooksInitializeHandler(
	meter *billing.Meter,
	hooks *billing.DataPlaneHookController,
) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if meter == nil || meter.License() == nil || hooks == nil {
			http.Error(w, "onboarding hook controller unavailable", http.StatusServiceUnavailable)
			return
		}

		now := time.Now().UTC()
		hookState, err := hooks.InitializeHooks(r.Context(), meter.License(), meter, now)
		if err != nil {
			code := http.StatusForbidden
			if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
				code = http.StatusRequestTimeout
			}
			writeBillingJSON(w, code, map[string]interface{}{
				"error":      err.Error(),
				"license":    meter.License().StatusAt(now, meter),
				"data_plane": hookState,
			})
			return
		}

		snap := buildOnboardingSnapshot(meter, hooks, now)
		writeBillingJSON(w, http.StatusOK, snap)
	})
}

// OnboardingLicenseRevokeHandler revokes an enterprise license ID and immediately
// locks sub-kernel data-plane hooks back to Free Core allowance.
func OnboardingLicenseRevokeHandler(
	meter *billing.Meter,
	hooks *billing.DataPlaneHookController,
) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if meter == nil || meter.License() == nil {
			http.Error(w, "license verifier unavailable", http.StatusServiceUnavailable)
			return
		}

		var req onboardingRevokeRequest
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8*1024))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			writeBillingJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid revocation request payload"})
			return
		}
		if err := decoder.Decode(&struct{}{}); err != nil && !errors.Is(err, io.EOF) {
			writeBillingJSON(w, http.StatusBadRequest, map[string]string{"error": "revocation request must contain one JSON object"})
			return
		}

		now := time.Now().UTC()
		revokedStatus := meter.License().Revoke(req.LicenseID, req.Reason, meter)
		if hooks != nil {
			hooks.ForceLock("REVOKED", revokedStatus.LicenseID, revokedStatus.Message, now)
		}

		snap := buildOnboardingSnapshot(meter, hooks, now)
		writeBillingJSON(w, http.StatusOK, snap)
	})
}
