// SPDX-License-Identifier: Apache-2.0

package billing

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	pkgcrypto "github.com/devloperdevesh/FaultPlane/pkg/crypto"
)

var (
	ErrLicenseExpired            = errors.New("license has expired")
	ErrLicenseHardware           = errors.New("license hardware fingerprint mismatch")
	ErrLicenseMalformed          = errors.New("malformed license cryptographic encoding")
	ErrLicenseSignature          = errors.New("invalid Ed25519 license signature")
	ErrLicenseIssuerUnconfigured = errors.New("server-pinned license issuer public key (FAULTPLANE_LICENSE_PUBLIC_KEY) is not configured")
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
	IssuerKeyConfigured bool      `json:"issuer_key_configured"`
	PinnedPublicKeyHash string    `json:"pinned_public_key_hash,omitempty"`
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

// LicenseVerifier performs Ed25519 cryptographic license validation backed by pkg/crypto
// against a server-pinned issuer public key.
type LicenseVerifier struct {
	engine              *pkgcrypto.HardwareCryptoEngine
	pinnedPublicKey     ed25519.PublicKey
	pinnedKeyHash       string
	issuerConfigured    bool
	hardwareFingerprint string
	expiresAtUnixNano   atomic.Int64
	status              atomic.Pointer[LicenseStatus]
}

// NewLicenseVerifier initializes a fail-closed verifier without a configured issuer key.
func NewLicenseVerifier() *LicenseVerifier {
	return NewLicenseVerifierWithPublicKey("")
}

// NewLicenseVerifierWithPublicKey initializes a verifier pinned to a trusted hex-encoded Ed25519 issuer public key.
func NewLicenseVerifierWithPublicKey(pinnedPublicKeyHex string) *LicenseVerifier {
	fp := ComputeHardwareFingerprint(CurrentNodeHostID(), runtime.GOOS, runtime.GOARCH)
	trimmedKey := strings.TrimSpace(pinnedPublicKeyHex)
	var pinnedKey ed25519.PublicKey
	var pinnedHash string
	configured := false

	if decoded, err := hex.DecodeString(trimmedKey); err == nil && len(decoded) == ed25519.PublicKeySize {
		pinnedKey = ed25519.PublicKey(decoded)
		sum := sha256.Sum256(pinnedKey)
		pinnedHash = hex.EncodeToString(sum[:])[:16]
		configured = true
	}

	msg := "No signed enterprise license verified on this node; running under Free Core allowance."
	if !configured && trimmedKey != "" {
		msg = "Configured FAULTPLANE_LICENSE_PUBLIC_KEY is invalid (expected 64-hex Ed25519 key); license verification disabled."
	} else if !configured {
		msg = "Server-pinned FAULTPLANE_LICENSE_PUBLIC_KEY is unset; license activation fails closed on Free Core allowance."
	}

	v := &LicenseVerifier{
		engine:              pkgcrypto.NewHardwareCryptoEngine(),
		pinnedPublicKey:     pinnedKey,
		pinnedKeyHash:       pinnedHash,
		issuerConfigured:    configured,
		hardwareFingerprint: fp,
	}
	v.status.Store(&LicenseStatus{
		Verified:            false,
		Status:              "UNPROVISIONED_FREE_CORE",
		IssuerKeyConfigured: configured,
		PinnedPublicKeyHash: pinnedHash,
		PlanTier:            "FaultPlane Free Core",
		QuotaLoops:          DefaultEnterpriseQuotaLoops,
		CryptoEngine:        "Ed25519 (pkg/crypto.HardwareCryptoEngine)",
		HardwareFingerprint: fp,
		VerifiedPackets:     0,
		Message:             msg,
	})
	return v
}

// CurrentNodeHostID resolves a stable host-specific identifier for license hardware binding.
func CurrentNodeHostID() string {
	if override := strings.TrimSpace(os.Getenv("FAULTPLANE_NODE_FINGERPRINT_SEED")); override != "" {
		return "seed:" + override
	}
	for _, machineIDPath := range []string{"/etc/machine-id", "/var/lib/dbus/machine-id"} {
		if raw, err := os.ReadFile(machineIDPath); err == nil {
			if id := strings.TrimSpace(string(raw)); id != "" {
				return "machine-id:" + id
			}
		}
	}
	hostname, _ := os.Hostname()
	hostname = strings.TrimSpace(hostname)
	var macs []string
	if ifaces, err := net.Interfaces(); err == nil {
		for _, iface := range ifaces {
			if iface.Flags&net.FlagLoopback != 0 || len(iface.HardwareAddr) == 0 {
				continue
			}
			macs = append(macs, iface.HardwareAddr.String())
			break
		}
	}
	if hostname != "" || len(macs) > 0 {
		return fmt.Sprintf("host:%s|mac:%s", hostname, strings.Join(macs, ","))
	}
	return fmt.Sprintf("ephemeral-pid:%d", os.Getpid())
}

// ComputeHardwareFingerprint returns a stable 32-hex host-bound identity digest for license binding.
func ComputeHardwareFingerprint(hostID, goos, goarch string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("faultplane:%s:%s:%s", strings.TrimSpace(hostID), goos, goarch)))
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

// Status returns the current immutable cryptographic verification state evaluated at the current time.
func (v *LicenseVerifier) Status() LicenseStatus {
	return v.StatusAt(time.Now().UTC(), nil)
}

// StatusAt evaluates whether any active license has expired at now, downgrades policy if so,
// and returns the resulting immutable cryptographic verification state.
func (v *LicenseVerifier) StatusAt(now time.Time, meter *Meter) LicenseStatus {
	if v == nil {
		return LicenseStatus{}
	}
	cur := v.status.Load()
	if cur == nil {
		return LicenseStatus{}
	}
	if cur.Verified {
		if expUnix := v.expiresAtUnixNano.Load(); expUnix > 0 && now.UTC().UnixNano() >= expUnix {
			expired := &LicenseStatus{
				Verified:            false,
				Status:              "EXPIRED",
				IssuerKeyConfigured: v.issuerConfigured,
				PinnedPublicKeyHash: v.pinnedKeyHash,
				LicenseID:           cur.LicenseID,
				TenantID:            cur.TenantID,
				Organization:        cur.Organization,
				PlanTier:            "FaultPlane Free Core",
				QuotaLoops:          DefaultEnterpriseQuotaLoops,
				CryptoEngine:        "Ed25519 (pkg/crypto.HardwareCryptoEngine)",
				HardwareFingerprint: v.hardwareFingerprint,
				ExpiresAt:           cur.ExpiresAt,
				Message:             "Enterprise license has expired; reverted to Free Core allowance.",
			}
			if v.status.CompareAndSwap(cur, expired) {
				v.expiresAtUnixNano.Store(0)
				if meter != nil {
					meter.DowngradeToFreeCore()
				}
			}
			cur = v.status.Load()
		}
	}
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

// Verify checks an Ed25519 signature strictly against the server-pinned issuer public key,
// validates expiration and hardware binding, and revokes enterprise quota on failure.
func (v *LicenseVerifier) Verify(
	claims LicenseClaims,
	signatureHex string,
	now time.Time,
	meter *Meter,
) (LicenseStatus, error) {
	if v == nil {
		return LicenseStatus{}, errors.New("license verifier is nil")
	}

	if !v.issuerConfigured || len(v.pinnedPublicKey) != ed25519.PublicKeySize {
		v.recordFailure(
			"ISSUER_KEY_UNCONFIGURED",
			"Server-pinned vendor public key (FAULTPLANE_LICENSE_PUBLIC_KEY) is not configured; failing closed.",
			claims,
			meter,
		)
		return v.StatusAt(now, nil), ErrLicenseIssuerUnconfigured
	}

	sigBytes, err := hex.DecodeString(strings.TrimSpace(signatureHex))
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		v.recordFailure("INVALID_SIGNATURE_FORMAT", "Signature must be a 64-byte (128-hex) Ed25519 signature.", claims, meter)
		return v.StatusAt(now, nil), ErrLicenseMalformed
	}

	msg := CanonicalLicenseMessage(claims)
	if err := v.engine.VerifyLineRateEnvelope(&pkgcrypto.VerifiedEnvelopeResult{
		Message:   msg,
		Signature: sigBytes,
		PublicKey: v.pinnedPublicKey,
	}); err != nil {
		v.recordFailure("INVALID_SIGNATURE", "Ed25519 signature verification failed against server-pinned issuer key.", claims, meter)
		return v.StatusAt(now, nil), ErrLicenseSignature
	}

	var expUnixNano int64
	if claims.ExpiresAt != "" {
		exp, parseErr := time.Parse(time.RFC3339, claims.ExpiresAt)
		if parseErr != nil {
			v.recordFailure("INVALID_EXPIRY", "License expiration timestamp must be valid RFC3339.", claims, meter)
			return v.StatusAt(now, nil), ErrLicenseMalformed
		}
		if !exp.After(now.UTC()) {
			v.recordFailure("EXPIRED", "License expired before current verification timestamp.", claims, meter)
			return v.StatusAt(now, nil), ErrLicenseExpired
		}
		expUnixNano = exp.UTC().UnixNano()
	}

	if claims.HardwareFingerprint != "*" &&
		claims.HardwareFingerprint != v.hardwareFingerprint {
		v.recordFailure("FINGERPRINT_MISMATCH", "License hardware fingerprint does not match host node.", claims, meter)
		return v.StatusAt(now, nil), ErrLicenseHardware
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
		IssuerKeyConfigured: v.issuerConfigured,
		PinnedPublicKeyHash: v.pinnedKeyHash,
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
	v.expiresAtUnixNano.Store(expUnixNano)
	v.status.Store(next)

	if meter != nil {
		curPolicy := meter.Policy()
		meter.UpdatePolicy(quota, curPolicy.HardCapEnabled, tier)
	}

	return *next, nil
}

func (v *LicenseVerifier) recordFailure(code, msg string, claims LicenseClaims, meter *Meter) {
	v.expiresAtUnixNano.Store(0)
	v.status.Store(&LicenseStatus{
		Verified:            false,
		Status:              code,
		IssuerKeyConfigured: v.issuerConfigured,
		PinnedPublicKeyHash: v.pinnedKeyHash,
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
	if meter != nil {
		meter.DowngradeToFreeCore()
	}
}
