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

	"github.com/devloperdevesh/FaultPlane/internal/auth"
	"github.com/devloperdevesh/FaultPlane/internal/billing"
)

type billingAdminContextKey struct{}

// WithBillingAdmin marks a request context as authorized by the configured billing admin token.
func WithBillingAdmin(ctx context.Context) context.Context {
	return context.WithValue(ctx, billingAdminContextKey{}, true)
}

// IsBillingAdmin reports whether the request was authorized via the configured billing admin token.
func IsBillingAdmin(ctx context.Context) bool {
	v, ok := ctx.Value(billingAdminContextKey{}).(bool)
	return ok && v
}

type quotaUpdateRequest struct {
	QuotaLimitLoops uint64 `json:"quota_limit_loops"`
	HardCapEnabled  bool   `json:"hard_cap_enabled"`
	PlanTier        string `json:"plan_tier,omitempty"`
}

type meterEventRequest struct {
	TenantID           string `json:"tenant_id"`
	IngressBytes       uint64 `json:"ingress_bytes"`
	EgressBytes        uint64 `json:"egress_bytes"`
	WirePackets        uint64 `json:"wire_packets"`
	InferenceLoops     uint64 `json:"inference_loops"`
	FailureMaskedLoops uint64 `json:"failure_masked_loops"`
	ToolCallHops       uint64 `json:"tool_call_hops"`
}

type licenseVerifyRequest struct {
	Claims       billing.LicenseClaims `json:"claims"`
	SignatureHex string                `json:"signature_hex"`
}

func writeBillingJSON(w http.ResponseWriter, status int, payload interface{}) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		http.Error(w, "failed to encode billing JSON response", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(encoded)
}

// BillingLedgerHandler serves the consumption-based metered billing ledger as JSON or CSV.
func BillingLedgerHandler(meter *billing.Meter) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if meter == nil {
			http.Error(w, "billing meter unavailable", http.StatusServiceUnavailable)
			return
		}

		ledger := billing.BuildLedger(meter, time.Now().UTC())
		if strings.EqualFold(r.URL.Query().Get("format"), "csv") {
			csvData, err := billing.FormatLedgerCSV(ledger)
			if err != nil {
				http.Error(w, "failed to format CSV ledger", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "text/csv; charset=utf-8")
			w.Header().Set("Content-Disposition", `attachment; filename="faultplane-metered-ledger.csv"`)
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(csvData))
			return
		}

		writeBillingJSON(w, http.StatusOK, ledger)
	})
}

// BillingMeterEventHandler records metered consumption events while enforcing hard quotas.
func BillingMeterEventHandler(meter *billing.Meter) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if meter == nil {
			http.Error(w, "billing meter unavailable", http.StatusServiceUnavailable)
			return
		}

		var req meterEventRequest
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&req); err != nil {
			WriteStructuredError(w, http.StatusBadRequest, "ERR_INVALID_PAYLOAD", "invalid meter event payload", "MALFORMED_JSON")
			return
		}
		if err := decoder.Decode(&struct{}{}); err != io.EOF {
			WriteStructuredError(w, http.StatusBadRequest, "ERR_INVALID_PAYLOAD", "meter event request must contain one JSON object", "MULTIPLE_JSON_OBJECTS")
			return
		}
		tenantID, ok := billing.NormalizeTenantID(req.TenantID)
		if !ok {
			WriteStructuredError(w, http.StatusBadRequest, "ERR_INVALID_TENANT", "invalid tenant_id format", "INVALID_TENANT_ID")
			return
		}
		if !IsBillingAdmin(r.Context()) {
			if authUserID, hasUser := auth.UserIDFromContext(r.Context()); hasUser {
				scopedTenant, valid := billing.NormalizeTenantID("user:" + authUserID)
				if !valid {
					WriteStructuredError(w, http.StatusBadRequest, "ERR_INVALID_TENANT", "invalid authenticated tenant identity", "INVALID_AUTH_TENANT")
					return
				}
				if strings.TrimSpace(req.TenantID) != "" && tenantID != scopedTenant {
					WriteStructuredError(w, http.StatusForbidden, "ERR_TENANT_MISMATCH", "tenant_id does not match authenticated user", "TENANT_FORBIDDEN")
					return
				}
				tenantID = scopedTenant
			}
		}

		if req.WirePackets == 0 {
			req.WirePackets = 1
		}
		if req.IngressBytes > billing.MaxDeltaPerOp ||
			req.EgressBytes > billing.MaxDeltaPerOp ||
			req.WirePackets > billing.MaxDeltaPerOp ||
			req.InferenceLoops > billing.MaxDeltaPerOp ||
			req.FailureMaskedLoops > billing.MaxDeltaPerOp ||
			req.ToolCallHops > billing.MaxDeltaPerOp {
			WriteStructuredError(w, http.StatusBadRequest, "ERR_DELTA_LIMIT_EXCEEDED", "metric delta exceeds safe per-event limit", "PER_EVENT_CAP_EXCEEDED")
			return
		}

		if _, registered := meter.RegisterTenantBounded(tenantID); !registered && tenantID != "default-workspace" {
			WriteStructuredError(w, http.StatusTooManyRequests, "ERR_TENANT_CARDINALITY_LIMIT", "tracked tenant cardinality limit reached", "TENANT_LIMIT_REACHED")
			return
		}

		if allowed, current, limit := meter.ReserveTraffic(req.FailureMaskedLoops); !allowed {
			writeBillingJSON(w, http.StatusTooManyRequests, map[string]interface{}{
				"error":               "enterprise usage quota exceeded under hard-cap enforcement",
				"current_loops":       current,
				"quota_limit_loops":   limit,
				"proposed_loops":      req.FailureMaskedLoops,
				"quota_hard_enforced": true,
			})
			return
		}

		meter.CommitReservedTenantTraffic(
			tenantID,
			req.IngressBytes,
			req.EgressBytes,
			req.WirePackets,
			req.InferenceLoops,
			req.FailureMaskedLoops,
			req.ToolCallHops,
		)

		writeBillingJSON(w, http.StatusOK, billing.BuildLedger(meter, time.Now().UTC()))
	})
}

// BillingQuotaHandler updates workspace quota ceilings via lock-free atomic CAS pointer swap.
func BillingQuotaHandler(meter *billing.Meter) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if meter == nil {
			http.Error(w, "billing meter unavailable", http.StatusServiceUnavailable)
			return
		}

		var req quotaUpdateRequest
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&req); err != nil {
			writeBillingJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid quota update payload"})
			return
		}
		if err := decoder.Decode(&struct{}{}); err != io.EOF {
			writeBillingJSON(w, http.StatusBadRequest, map[string]string{"error": "quota request must contain one JSON object"})
			return
		}
		if req.QuotaLimitLoops > 1_000_000_000 {
			writeBillingJSON(w, http.StatusBadRequest, map[string]string{"error": "quota_limit_loops exceeds maximum bound"})
			return
		}

		policy := meter.UpdatePolicy(req.QuotaLimitLoops, req.HardCapEnabled, req.PlanTier)
		writeBillingJSON(w, http.StatusOK, map[string]interface{}{
			"policy": policy,
			"ledger": billing.BuildLedger(meter, time.Now().UTC()),
		})
	})
}

// BillingLicenseVerifyHandler validates signed Ed25519 hardware-bound licenses strictly against the server-pinned issuer key.
func BillingLicenseVerifyHandler(meter *billing.Meter) http.Handler {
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

		var req licenseVerifyRequest
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&req); err != nil {
			writeBillingJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid license verification payload"})
			return
		}
		if err := decoder.Decode(&struct{}{}); err != io.EOF {
			writeBillingJSON(w, http.StatusBadRequest, map[string]string{"error": "license verification request must contain one JSON object"})
			return
		}

		status, err := meter.License().Verify(req.Claims, req.SignatureHex, time.Now().UTC(), meter)
		if err != nil {
			httpStatus := http.StatusUnauthorized
			switch {
			case errors.Is(err, billing.ErrLicenseMalformed):
				httpStatus = http.StatusBadRequest
			case errors.Is(err, billing.ErrLicenseIssuerUnconfigured):
				httpStatus = http.StatusServiceUnavailable
			}
			writeBillingJSON(w, httpStatus, map[string]interface{}{
				"error":   err.Error(),
				"license": status,
			})
			return
		}

		writeBillingJSON(w, http.StatusOK, map[string]interface{}{
			"license": status,
			"ledger":  billing.BuildLedger(meter, time.Now().UTC()),
		})
	})
}

// BillingStripeWebhookHandler verifies HMAC-SHA256 Stripe-Signature headers and reconciles events.
func BillingStripeWebhookHandler(meter *billing.Meter) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if meter == nil || meter.Stripe() == nil {
			http.Error(w, "stripe webhook processor unavailable", http.StatusServiceUnavailable)
			return
		}

		bodyReader := http.MaxBytesReader(w, r.Body, 1<<20)
		payload, err := io.ReadAll(bodyReader)
		if err != nil {
			writeBillingJSON(w, http.StatusBadRequest, map[string]string{"error": "failed to read webhook payload"})
			return
		}

		sigHeader := r.Header.Get("Stripe-Signature")
		record, procErr := meter.Stripe().ProcessWebhook(payload, sigHeader, "", time.Now().UTC(), meter)
		if procErr != nil {
			httpStatus := http.StatusUnauthorized
			switch {
			case errors.Is(procErr, billing.ErrStripeSecretNotConfigured):
				httpStatus = http.StatusServiceUnavailable
			case errors.Is(procErr, billing.ErrStripeInvalidPayload):
				httpStatus = http.StatusBadRequest
			}
			writeBillingJSON(w, httpStatus, map[string]string{"error": procErr.Error()})
			return
		}

		writeBillingJSON(w, http.StatusOK, map[string]interface{}{
			"received": true,
			"event":    record,
			"stripe":   meter.Stripe().Snapshot(billing.BuildLedger(meter, time.Now().UTC()).CostSummary.BillableLoops, time.Now().UTC()),
		})
	})
}
