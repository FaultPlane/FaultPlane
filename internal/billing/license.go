// SPDX-License-Identifier: Apache-2.0

package billing

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	pkgcrypto "github.com/devloperdevesh/FaultPlane/pkg/crypto"
)

const (
	// SignedLicenseKeyPrefix marks canonical compact Ed25519 corporate license key strings.
	SignedLicenseKeyPrefix = "FPLIC1."

	// SoftwareEd25519EngineLabel avoids falsely claiming hardware enclave attestation on software builds.
	SoftwareEd25519EngineLabel = "Software Ed25519 (crypto/ed25519 via pkg/crypto)"
)

var (
	ErrLicenseExpired              = errors.New("license has expired")
	ErrLicenseHardware             = errors.New("license hardware fingerprint mismatch")
	ErrLicenseMalformed            = errors.New("malformed license cryptographic encoding")
	ErrLicenseSignature            = errors.New("invalid Ed25519 license signature")
	ErrLicenseRevoked              = errors.New("license has been revoked")
	ErrLicenseRegistrationMismatch = errors.New("registration parameters do not match signed license claims")
	ErrLicenseIssuerUnconfigured   = errors.New("server-pinned license issuer public key (FAULTPLANE_LICENSE_PUBLIC_KEY) is not configured")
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

// LicenseStatus captures the cryptographic verification state of FaultPlane license verification.
type LicenseStatus struct {
	Verified            bool      `json:"verified"`
	Status              string    `json:"status"`
	IssuerKeyConfigured bool      `json:"issuer_key_configured"`
	PinnedPublicKeyHash string    `json:"pinned_public_key_hash,omitempty"`
	VerificationMode    string    `json:"verification_mode"`
	EnclaveAttested     bool      `json:"enclave_attested"`
	Revoked             bool      `json:"revoked,omitempty"`
	RevocationReason    string    `json:"revocation_reason,omitempty"`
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
	revokedMu           sync.RWMutex
	revokedIDs          map[string]string
	status              atomic.Pointer[LicenseStatus]
}

// NewLicenseVerifier initializes a fail-closed verifier without a configured issuer key.
func NewLicenseVerifier() *LicenseVerifier {
	return NewLicenseVerifierWithConfig("", "")
}

// NewLicenseVerifierWithPublicKey initializes a verifier pinned to a trusted hex-encoded Ed25519 issuer public key.
func NewLicenseVerifierWithPublicKey(pinnedPublicKeyHex string) *LicenseVerifier {
	return NewLicenseVerifierWithConfig(pinnedPublicKeyHex, "")
}

// NewLicenseVerifierWithConfig initializes a verifier pinned to a trusted public key and optional revoked license IDs.
func NewLicenseVerifierWithConfig(pinnedPublicKeyHex, revokedLicenseIDsRaw string) *LicenseVerifier {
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

	revokedMap := make(map[string]string)
	for _, entry := range strings.Split(revokedLicenseIDsRaw, ",") {
		if id := strings.TrimSpace(entry); id != "" {
			revokedMap[id] = "Revoked by server configuration (FAULTPLANE_REVOKED_LICENSE_IDS)"
		}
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
		revokedIDs:          revokedMap,
	}
	v.status.Store(&LicenseStatus{
		Verified:            false,
		Status:              "UNPROVISIONED_FREE_CORE",
		IssuerKeyConfigured: configured,
		PinnedPublicKeyHash: pinnedHash,
		VerificationMode:    "software_ed25519_server_pinned_key",
		EnclaveAttested:     false,
		PlanTier:            "FaultPlane Free Core",
		QuotaLoops:          DefaultEnterpriseQuotaLoops,
		CryptoEngine:        SoftwareEd25519EngineLabel,
		HardwareFingerprint: fp,
		VerifiedPackets:     0,
		Message:             msg,
	})
	return v
}

// EncodeSignedLicenseKey signs claims into the canonical compact Ed25519 key format:
// FPLIC1.<base64url(claims_json)>.<base64url(signature)>.
func EncodeSignedLicenseKey(claims LicenseClaims, priv ed25519.PrivateKey) (string, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return "", fmt.Errorf("%w: invalid private key size", ErrLicenseMalformed)
	}
	payloadBytes, err := json.Marshal(claims)
	if err != nil {
		return "", fmt.Errorf("%w: encode claims: %w", ErrLicenseMalformed, err)
	}
	sig := ed25519.Sign(priv, CanonicalLicenseMessage(claims))
	return SignedLicenseKeyPrefix +
		base64.RawURLEncoding.EncodeToString(payloadBytes) + "." +
		base64.RawURLEncoding.EncodeToString(sig), nil
}

// ParseSignedLicenseKey decodes and structurally validates an FPLIC1 compact Ed25519 key string.
func ParseSignedLicenseKey(raw string) (LicenseClaims, []byte, error) {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, SignedLicenseKeyPrefix) {
		return LicenseClaims{}, nil, fmt.Errorf("%w: key string must begin with %s", ErrLicenseMalformed, SignedLicenseKeyPrefix)
	}
	parts := strings.Split(trimmed, ".")
	if len(parts) != 3 || parts[1] == "" || parts[2] == "" {
		return LicenseClaims{}, nil, fmt.Errorf("%w: key string must use FPLIC1.<payload>.<signature> format", ErrLicenseMalformed)
	}

	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || len(payloadBytes) == 0 || len(payloadBytes) > 16*1024 {
		return LicenseClaims{}, nil, fmt.Errorf("%w: invalid base64url license payload", ErrLicenseMalformed)
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		return LicenseClaims{}, nil, fmt.Errorf("%w: signature segment must decode to a 64-byte Ed25519 signature", ErrLicenseMalformed)
	}

	var claims LicenseClaims
	dec := json.NewDecoder(strings.NewReader(string(payloadBytes)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&claims); err != nil {
		return LicenseClaims{}, nil, fmt.Errorf("%w: invalid claims JSON: %w", ErrLicenseMalformed, err)
	}
	var trailing interface{}
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return LicenseClaims{}, nil, fmt.Errorf("%w: trailing payload data in key", ErrLicenseMalformed)
	}

	return claims, sigBytes, nil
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

// StatusAt evaluates whether any active license has expired or been revoked at now,
// downgrades policy if so, and returns the resulting immutable cryptographic verification state.
func (v *LicenseVerifier) StatusAt(now time.Time, meter *Meter) LicenseStatus {
	if v == nil {
		return LicenseStatus{}
	}
	v.revokedMu.Lock()
	defer v.revokedMu.Unlock()
	return v.statusAtLocked(now, meter)
}

func (v *LicenseVerifier) statusAtLocked(now time.Time, meter *Meter) LicenseStatus {
	cur := v.status.Load()
	if cur == nil {
		return LicenseStatus{}
	}
	if cur.Verified {
		if reason, revoked := v.isRevokedLocked(cur.LicenseID); revoked {
			revokedNext := &LicenseStatus{
				Verified:            false,
				Status:              "REVOKED",
				IssuerKeyConfigured: v.issuerConfigured,
				PinnedPublicKeyHash: v.pinnedKeyHash,
				VerificationMode:    "software_ed25519_server_pinned_key",
				EnclaveAttested:     false,
				Revoked:             true,
				RevocationReason:    reason,
				LicenseID:           cur.LicenseID,
				TenantID:            cur.TenantID,
				Organization:        cur.Organization,
				PlanTier:            "FaultPlane Free Core",
				QuotaLoops:          DefaultEnterpriseQuotaLoops,
				CryptoEngine:        SoftwareEd25519EngineLabel,
				HardwareFingerprint: v.hardwareFingerprint,
				ExpiresAt:           cur.ExpiresAt,
				Message:             reason,
			}
			v.status.Store(revokedNext)
			v.expiresAtUnixNano.Store(0)
			if meter != nil {
				meter.DowngradeToFreeCore()
			}
			cur = revokedNext
		} else if expUnix := v.expiresAtUnixNano.Load(); expUnix > 0 && now.UTC().UnixNano() >= expUnix {
			expired := &LicenseStatus{
				Verified:            false,
				Status:              "EXPIRED",
				IssuerKeyConfigured: v.issuerConfigured,
				PinnedPublicKeyHash: v.pinnedKeyHash,
				VerificationMode:    "software_ed25519_server_pinned_key",
				EnclaveAttested:     false,
				LicenseID:           cur.LicenseID,
				TenantID:            cur.TenantID,
				Organization:        cur.Organization,
				PlanTier:            "FaultPlane Free Core",
				QuotaLoops:          DefaultEnterpriseQuotaLoops,
				CryptoEngine:        SoftwareEd25519EngineLabel,
				HardwareFingerprint: v.hardwareFingerprint,
				ExpiresAt:           cur.ExpiresAt,
				Message:             "Enterprise license has expired; reverted to Free Core allowance.",
			}
			v.status.Store(expired)
			v.expiresAtUnixNano.Store(0)
			if meter != nil {
				meter.DowngradeToFreeCore()
			}
			cur = expired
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

func (v *LicenseVerifier) isRevokedLocked(licenseID string) (string, bool) {
	if v == nil {
		return "", false
	}
	id := strings.TrimSpace(licenseID)
	if id == "" {
		return "", false
	}
	reason, ok := v.revokedIDs["*"]
	if !ok {
		reason, ok = v.revokedIDs[id]
	}
	if !ok {
		return "", false
	}
	if reason == "" {
		reason = "Corporate license has been revoked."
	}
	return reason, true
}

// IsRevoked reports whether the given licenseID appears in the verifier revocation registry.
func (v *LicenseVerifier) IsRevoked(licenseID string) (string, bool) {
	if v == nil {
		return "", false
	}
	v.revokedMu.RLock()
	reason, revoked := v.isRevokedLocked(licenseID)
	v.revokedMu.RUnlock()
	return reason, revoked
}

// Revoke adds licenseID (or the currently active license if empty) to the revocation registry,
// invalidates active enterprise entitlements, and reverts the meter to Free Core.
func (v *LicenseVerifier) Revoke(licenseID, reason string, meter *Meter) LicenseStatus {
	if v == nil {
		return LicenseStatus{}
	}
	v.revokedMu.Lock()
	defer v.revokedMu.Unlock()

	cur := v.status.Load()
	targetID := strings.TrimSpace(licenseID)
	if targetID == "" && cur != nil {
		targetID = strings.TrimSpace(cur.LicenseID)
	}
	cleanReason := strings.TrimSpace(reason)
	if cleanReason == "" {
		cleanReason = "Corporate license revoked by deployment administrator."
	}

	if targetID != "" {
		v.revokedIDs[targetID] = cleanReason
	}

	if cur != nil && (targetID == "" || strings.TrimSpace(cur.LicenseID) == targetID || targetID == "*") {
		v.expiresAtUnixNano.Store(0)
		v.status.Store(&LicenseStatus{
			Verified:            false,
			Status:              "REVOKED",
			IssuerKeyConfigured: v.issuerConfigured,
			PinnedPublicKeyHash: v.pinnedKeyHash,
			VerificationMode:    "software_ed25519_server_pinned_key",
			EnclaveAttested:     false,
			Revoked:             true,
			RevocationReason:    cleanReason,
			LicenseID:           cur.LicenseID,
			TenantID:            cur.TenantID,
			Organization:        cur.Organization,
			PlanTier:            "FaultPlane Free Core",
			QuotaLoops:          DefaultEnterpriseQuotaLoops,
			CryptoEngine:        SoftwareEd25519EngineLabel,
			HardwareFingerprint: v.hardwareFingerprint,
			ExpiresAt:           cur.ExpiresAt,
			VerifiedPackets:     atomicLoadPackets(v.engine),
			Message:             cleanReason,
		})
		if meter != nil {
			meter.DowngradeToFreeCore()
		}
	}

	return v.statusAtLocked(time.Now().UTC(), meter)
}

// Verify checks an Ed25519 signature strictly against the server-pinned issuer public key,
// validates expiration, revocation, and hardware binding, and revokes enterprise quota on failure.
func (v *LicenseVerifier) Verify(
	claims LicenseClaims,
	signatureHex string,
	now time.Time,
	meter *Meter,
) (LicenseStatus, error) {
	return v.VerifyWithRegistration(claims, signatureHex, "", "", "", now, meter)
}

// VerifySignedKeyString decodes a compact `FPLIC1.<payload>.<signature>` key string,
// validates registration parameters against its claims, and verifies the Ed25519 signature.
func (v *LicenseVerifier) VerifySignedKeyString(
	signedKey string,
	expectedOrg string,
	expectedTenantID string,
	expectedLicenseID string,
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
			LicenseClaims{Organization: expectedOrg, TenantID: expectedTenantID, LicenseID: expectedLicenseID},
			meter,
		)
		return v.StatusAt(now, nil), ErrLicenseIssuerUnconfigured
	}

	claims, sigBytes, err := ParseSignedLicenseKey(signedKey)
	if err != nil {
		v.recordFailure(
			"MALFORMED_KEY",
			err.Error(),
			LicenseClaims{Organization: expectedOrg, TenantID: expectedTenantID, LicenseID: expectedLicenseID},
			meter,
		)
		return v.StatusAt(now, nil), ErrLicenseMalformed
	}

	return v.verifyDecoded(claims, sigBytes, expectedOrg, expectedTenantID, expectedLicenseID, now, meter)
}

// VerifyWithRegistration checks structured claims + hex signature and cross-validates registration parameters.
func (v *LicenseVerifier) VerifyWithRegistration(
	claims LicenseClaims,
	signatureHex string,
	expectedOrg string,
	expectedTenantID string,
	expectedLicenseID string,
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

	return v.verifyDecoded(claims, sigBytes, expectedOrg, expectedTenantID, expectedLicenseID, now, meter)
}

func (v *LicenseVerifier) verifyDecoded(
	claims LicenseClaims,
	sigBytes []byte,
	expectedOrg string,
	expectedTenantID string,
	expectedLicenseID string,
	now time.Time,
	meter *Meter,
) (LicenseStatus, error) {
	msg := CanonicalLicenseMessage(claims)
	if err := v.engine.VerifyLineRateEnvelope(&pkgcrypto.VerifiedEnvelopeResult{
		Message:   msg,
		Signature: sigBytes,
		PublicKey: v.pinnedPublicKey,
	}); err != nil {
		v.recordFailure("INVALID_SIGNATURE", "Ed25519 signature verification failed against server-pinned issuer key.", claims, meter)
		return v.StatusAt(now, nil), ErrLicenseSignature
	}

	if strings.TrimSpace(claims.LicenseID) == "" ||
		strings.TrimSpace(claims.TenantID) == "" ||
		strings.TrimSpace(claims.Organization) == "" {
		v.recordFailure("INVALID_REGISTRATION_CLAIMS", "License claims must specify license_id, tenant_id, and organization.", claims, meter)
		return v.StatusAt(now, nil), ErrLicenseMalformed
	}

	if expOrg := strings.TrimSpace(expectedOrg); expOrg != "" && !strings.EqualFold(expOrg, strings.TrimSpace(claims.Organization)) {
		v.recordFailure("REGISTRATION_MISMATCH", fmt.Sprintf("Organization %q does not match signed license organization %q.", expOrg, claims.Organization), claims, meter)
		return v.StatusAt(now, nil), ErrLicenseRegistrationMismatch
	}
	if expTenant := strings.TrimSpace(expectedTenantID); expTenant != "" && expTenant != strings.TrimSpace(claims.TenantID) {
		v.recordFailure("REGISTRATION_MISMATCH", fmt.Sprintf("Tenant ID %q does not match signed license tenant %q.", expTenant, claims.TenantID), claims, meter)
		return v.StatusAt(now, nil), ErrLicenseRegistrationMismatch
	}
	if expLic := strings.TrimSpace(expectedLicenseID); expLic != "" && expLic != strings.TrimSpace(claims.LicenseID) {
		v.recordFailure("REGISTRATION_MISMATCH", fmt.Sprintf("License ID %q does not match signed license %q.", expLic, claims.LicenseID), claims, meter)
		return v.StatusAt(now, nil), ErrLicenseRegistrationMismatch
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
		v.recordFailure("FINGERPRINT_MISMATCH", "License host fingerprint does not match current node.", claims, meter)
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

	v.revokedMu.Lock()
	defer v.revokedMu.Unlock()

	if reason, revoked := v.isRevokedLocked(claims.LicenseID); revoked {
		v.expiresAtUnixNano.Store(0)
		revokedNext := &LicenseStatus{
			Verified:            false,
			Status:              "REVOKED",
			IssuerKeyConfigured: v.issuerConfigured,
			PinnedPublicKeyHash: v.pinnedKeyHash,
			VerificationMode:    "software_ed25519_server_pinned_key",
			EnclaveAttested:     false,
			Revoked:             true,
			RevocationReason:    reason,
			LicenseID:           claims.LicenseID,
			TenantID:            claims.TenantID,
			Organization:        claims.Organization,
			PlanTier:            "FaultPlane Free Core",
			QuotaLoops:          DefaultEnterpriseQuotaLoops,
			CryptoEngine:        SoftwareEd25519EngineLabel,
			HardwareFingerprint: v.hardwareFingerprint,
			ExpiresAt:           claims.ExpiresAt,
			VerifiedPackets:     atomicLoadPackets(v.engine),
			Message:             reason,
		}
		v.status.Store(revokedNext)
		if meter != nil {
			meter.DowngradeToFreeCore()
		}
		return v.statusAtLocked(now, nil), ErrLicenseRevoked
	}

	next := &LicenseStatus{
		Verified:            true,
		Status:              "ACTIVE_VERIFIED",
		IssuerKeyConfigured: v.issuerConfigured,
		PinnedPublicKeyHash: v.pinnedKeyHash,
		VerificationMode:    "software_ed25519_server_pinned_key",
		EnclaveAttested:     false,
		Revoked:             false,
		LicenseID:           claims.LicenseID,
		TenantID:            claims.TenantID,
		Organization:        claims.Organization,
		PlanTier:            tier,
		QuotaLoops:          quota,
		CryptoEngine:        SoftwareEd25519EngineLabel,
		HardwareFingerprint: v.hardwareFingerprint,
		VerifiedPackets:     atomicLoadPackets(v.engine),
		ExpiresAt:           claims.ExpiresAt,
		VerifiedAt:          now.UTC(),
		Message:             "Corporate Ed25519 signature and registration claims verified asynchronously.",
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
	v.revokedMu.Lock()
	defer v.revokedMu.Unlock()
	v.expiresAtUnixNano.Store(0)
	v.status.Store(&LicenseStatus{
		Verified:            false,
		Status:              code,
		IssuerKeyConfigured: v.issuerConfigured,
		PinnedPublicKeyHash: v.pinnedKeyHash,
		VerificationMode:    "software_ed25519_server_pinned_key",
		EnclaveAttested:     false,
		LicenseID:           claims.LicenseID,
		TenantID:            claims.TenantID,
		Organization:        claims.Organization,
		PlanTier:            "FaultPlane Free Core",
		QuotaLoops:          DefaultEnterpriseQuotaLoops,
		CryptoEngine:        SoftwareEd25519EngineLabel,
		HardwareFingerprint: v.hardwareFingerprint,
		VerifiedPackets:     atomicLoadPackets(v.engine),
		Message:             msg,
	})
	if meter != nil {
		meter.DowngradeToFreeCore()
	}
}
