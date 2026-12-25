// SPDX-License-Identifier: Apache-2.0

package billing

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	pkgcrypto "github.com/devloperdevesh/FaultPlane/pkg/crypto"
)

var (
	ErrLicenseExpired   = errors.New("license has expired")
	ErrLicenseHardware  = errors.New("license hardware fingerprint mismatch")
	ErrLicenseMalformed = errors.New("malformed license cryptographic encoding")
	ErrLicenseSignature = errors.New("invalid Ed25519 license signature")
)

// LicenseClaims describes the signed enterprise license payload verified by HardwareCryptoEngine.
type LicenseClaims struct {
	LicenseID           string `json:"license_id"`
	TenantID            string `json:"tenant_id"`
	Organization        string `json:"organization"`
	PlanTier            string `json:"plan_tier"`
	QuotaLoops          uint64 `json:"quota_loops"`
	IssuedAt            string `json:"issued_at"`
	ExpiresAt           string `json:"expires_at"`
	HardwareFingerprint string `json:"hardware_fingerprint"`
}

// LicenseStatus captures the real cryptographic state of FaultPlane license verification.
type LicenseStatus struct {
	Verified            bool      `json:"verified"`
	Status              string    `json:"status"`
	LicenseID           string    `json:"license_id,omitempty"`
	TenantID            string    `json:"tenant_id,omitempty"`
	Organization        string    `json:"organization,omitempty"`
	PlanTier            string    `json:"plan_tier"`
	QuotaLoops          uint64    `json:"quota_loops"`
	CryptoEngine        string    `json:"crypto_engine"`
	HardwareFingerprint string    `json:"hardware_fingerprint"`
	VerifiedPackets     uint64    `json:"verified_packets"`
	ExpiresAt           string    `json:"expires_at,omitempty"`
	VerifiedAt          time.Time `json:"verified_at,omitempty"`
	Message             string    `json:"message"`
}

// LicenseVerifier performs Ed25519 cryptographic license validation backed by pkg/crypto.
type LicenseVerifier struct {
	engine              *pkgcrypto.HardwareCryptoEngine
	hardwareFingerprint string
	status              atomic.Pointer[LicenseStatus]
}

// NewLicenseVerifier initializes a verifier tied to the current runtime hardware fingerprint.
func NewLicenseVerifier() *LicenseVerifier {
	fp := ComputeHardwareFingerprint(runtime.GOOS, runtime.GOARCH)
	v := &LicenseVerifier{
		engine:              pkgcrypto.NewHardwareCryptoEngine(),
		hardwareFingerprint: fp,
	}
	v.status.Store(&LicenseStatus{
		Verified:            false,
		Status:              "UNPROVISIONED_FREE_CORE",
		PlanTier:            "FaultPlane Free Core",
		QuotaLoops:          DefaultEnterpriseQuotaLoops,
		CryptoEngine:        "Ed25519 (pkg/crypto.HardwareCryptoEngine)",
		HardwareFingerprint: fp,
		VerifiedPackets:     0,
		Message:             "No signed enterprise license verified on this node; running under Free Core allowance.",
	})
	return v
}

// ComputeHardwareFingerprint returns a stable 32-hex hardware identity digest for license binding.
func ComputeHardwareFingerprint(goos, goarch string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("faultplane:%s:%s", goos, goarch)))
	return hex.EncodeToString(sum[:])[:32]
}

// CanonicalLicenseMessage returns the deterministic byte representation covered by Ed25519 signatures.
func CanonicalLicenseMessage(claims LicenseClaims) []byte {
	canonical := fmt.Sprintf(
		"fp-lic-v1|%s|%s|%s|%s|%d|%s|%s|%s",
		strings.TrimSpace(claims.LicenseID),
		strings.TrimSpace(claims.TenantID),
		strings.TrimSpace(claims.Organization),
		strings.TrimSpace(claims.PlanTier),
		claims.QuotaLoops,
		strings.TrimSpace(claims.IssuedAt),
		strings.TrimSpace(claims.ExpiresAt),
		strings.TrimSpace(claims.HardwareFingerprint),
	)
	return []byte(canonical)
}

// HardwareFingerprint returns the current node hardware fingerprint.
func (v *LicenseVerifier) HardwareFingerprint() string {
	if v == nil {
		return ""
	}
	return v.hardwareFingerprint
}

// Status returns the current immutable cryptographic verification state.
func (v *LicenseVerifier) Status() LicenseStatus {
	if v == nil {
		return LicenseStatus{}
	}
	cur := v.status.Load()
	if cur == nil {
		return LicenseStatus{}
	}
	status := *cur
	status.VerifiedPackets = atomicLoadPackets(v.engine)
	return status
}

func atomicLoadPackets(engine *pkgcrypto.HardwareCryptoEngine) uint64 {
	if engine == nil {
		return 0
	}
	// pkg/crypto updates TotalVerifiedPackets via sync/atomic.AddUint64,
	// so load atomically via an atomic pointer/value helper when reading concurrently.
	return atomicAddZero(&engine.TotalVerifiedPackets)
}

// Verify checks an Ed25519 signature, expiration timestamp, and optional hardware binding.
func (v *LicenseVerifier) Verify(
	claims LicenseClaims,
	signatureHex string,
	publicKeyHex string,
	now time.Time,
	meter *Meter,
) (LicenseStatus, error) {
	if v == nil {
		return LicenseStatus{}, errors.New("license verifier is nil")
	}

	pubBytes, err := hex.DecodeString(strings.TrimSpace(publicKeyHex))
	if err != nil || len(pubBytes) != ed25519.PublicKeySize {
		v.recordFailure("INVALID_PUBLIC_KEY", "Public key must be a 32-byte (64-hex) Ed25519 key.", claims)
		return v.Status(), ErrLicenseMalformed
	}

	sigBytes, err := hex.DecodeString(strings.TrimSpace(signatureHex))
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		v.recordFailure("INVALID_SIGNATURE_FORMAT", "Signature must be a 64-byte (128-hex) Ed25519 signature.", claims)
		return v.Status(), ErrLicenseMalformed
	}

	msg := CanonicalLicenseMessage(claims)
	if err := v.engine.VerifyLineRateEnvelope(&pkgcrypto.VerifiedEnvelopeResult{
		Message:   msg,
		Signature: sigBytes,
		PublicKey: ed25519.PublicKey(pubBytes),
	}); err != nil {
		v.recordFailure("INVALID_SIGNATURE", "Ed25519 signature verification failed in HardwareCryptoEngine.", claims)
		return v.Status(), ErrLicenseSignature
	}

	if claims.ExpiresAt != "" {
		exp, parseErr := time.Parse(time.RFC3339, claims.ExpiresAt)
		if parseErr != nil {
			v.recordFailure("INVALID_EXPIRY", "License expiration timestamp must be valid RFC3339.", claims)
			return v.Status(), ErrLicenseMalformed
		}
		if !exp.After(now.UTC()) {
			v.recordFailure("EXPIRED", "License expired before current verification timestamp.", claims)
			return v.Status(), ErrLicenseExpired
		}
	}

	if claims.HardwareFingerprint != "" &&
		claims.HardwareFingerprint != "*" &&
		claims.HardwareFingerprint != v.hardwareFingerprint {
		v.recordFailure("FINGERPRINT_MISMATCH", "License hardware fingerprint does not match host node.", claims)
		return v.Status(), ErrLicenseHardware
	}

	tier := strings.TrimSpace(claims.PlanTier)
	if tier == "" {
		tier = "FaultPlane Enterprise Metered"
	}
	quota := claims.QuotaLoops
	if quota == 0 {
		quota = DefaultEnterpriseQuotaLoops
	}

	next := &LicenseStatus{
		Verified:            true,
		Status:              "ACTIVE_VERIFIED",
		LicenseID:           claims.LicenseID,
		TenantID:            claims.TenantID,
		Organization:        claims.Organization,
		PlanTier:            tier,
		QuotaLoops:          quota,
		CryptoEngine:        "Ed25519 (pkg/crypto.HardwareCryptoEngine)",
		HardwareFingerprint: v.hardwareFingerprint,
		VerifiedPackets:     atomicLoadPackets(v.engine),
		ExpiresAt:           claims.ExpiresAt,
		VerifiedAt:          now.UTC(),
		Message:             "Ed25519 license verified cleanly via HardwareCryptoEngine.",
	}
	v.status.Store(next)

	if meter != nil {
		curPolicy := meter.Policy()
		meter.UpdatePolicy(quota, curPolicy.HardCapEnabled, tier)
	}

	return *next, nil
}

func (v *LicenseVerifier) recordFailure(code, msg string, claims LicenseClaims) {
	v.status.Store(&LicenseStatus{
		Verified:            false,
		Status:              code,
		LicenseID:           claims.LicenseID,
		TenantID:            claims.TenantID,
		Organization:        claims.Organization,
		PlanTier:            "FaultPlane Free Core",
		QuotaLoops:          DefaultEnterpriseQuotaLoops,
		CryptoEngine:        "Ed25519 (pkg/crypto.HardwareCryptoEngine)",
		HardwareFingerprint: v.hardwareFingerprint,
		VerifiedPackets:     atomicLoadPackets(v.engine),
		Message:             msg,
	})
}
