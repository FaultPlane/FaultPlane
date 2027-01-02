export type LicenseVerificationCode =
  | "UNPROVISIONED_FREE_CORE"
  | "ACTIVE_VERIFIED"
  | "EXPIRED"
  | "REVOKED"
  | "INVALID_SIGNATURE"
  | "INVALID_SIGNATURE_FORMAT"
  | "MALFORMED_KEY"
  | "INVALID_REGISTRATION_CLAIMS"
  | "REGISTRATION_MISMATCH"
  | "INVALID_EXPIRY"
  | "FINGERPRINT_MISMATCH"
  | "ISSUER_KEY_UNCONFIGURED"
  | string;

export type OnboardingLicenseStatus = {
  verified: boolean;
  status: LicenseVerificationCode;
  issuer_key_configured: boolean;
  pinned_public_key_hash?: string;
  verification_mode?: string;
  enclave_attested?: boolean;
  revoked?: boolean;
  revocation_reason?: string;
  license_id?: string;
  tenant_id?: string;
  organization?: string;
  plan_tier: string;
  quota_loops: number;
  crypto_engine: string;
  hardware_fingerprint: string;
  verified_packets: number;
  expires_at?: string;
  verified_at?: string;
  message: string;
};

export type SubKernelHookDescriptor = {
  id: string;
  name: string;
  subsystem: string;
  initialized: boolean;
  locked: boolean;
  status: string;
  note: string;
};

export type HookActivationRecord = {
  timestamp: string;
  action: string;
  outcome: string;
  license_id?: string;
  reason: string;
};

export type DataPlaneHookState = {
  deployment_locked: boolean;
  hooks_initialized: boolean;
  lock_reason: string;
  license_status: string;
  initialized_by_license_id?: string;
  initialized_at?: string;
  runtime_platform: string;
  kernel_monitor_hooks: number;
  hooks: SubKernelHookDescriptor[];
  recent_events: HookActivationRecord[];
};

export type OnboardingLicenseSnapshot = {
  license: OnboardingLicenseStatus;
  data_plane: DataPlaneHookState;
  observed_at: string;
};

export type OnboardingLicenseBridgeResponse =
  | {
      connected: true;
      snapshot: OnboardingLicenseSnapshot;
    }
  | {
      connected: false;
      snapshot: null;
      error: string;
    };

export function validateSignedLicenseKeyFormat(rawKey: string): {
  validFormat: boolean;
  error?: string;
  parsedClaims?: {
    license_id?: string;
    tenant_id?: string;
    organization?: string;
    expires_at?: string;
  };
} {
  const trimmed = rawKey.trim();
  if (!trimmed) {
    return { validFormat: false, error: "Enter a signed corporate Ed25519 key string starting with FPLIC1." };
  }
  if (!trimmed.startsWith("FPLIC1.")) {
    return { validFormat: false, error: "Malformed license key: key must use the FPLIC1.<payload>.<signature> format." };
  }
  const parts = trimmed.split(".");
  if (parts.length !== 3 || !parts[1] || !parts[2]) {
    return { validFormat: false, error: "Malformed license key: expected three dot-separated FPLIC1 segments." };
  }

  try {
    if (!/^[A-Za-z0-9_-]+$/.test(parts[1])) {
      return { validFormat: false, error: "Malformed license key: payload segment must use unpadded Base64URL characters." };
    }
    const base64 = parts[1].replace(/-/g, "+").replace(/_/g, "/");
    const padLength = (4 - (base64.length % 4)) % 4;
    const padded = base64 + "=".repeat(padLength);
    const decoded =
      typeof atob === "function"
        ? atob(padded)
        : Buffer.from(padded, "base64").toString("utf8");
    const parsed = JSON.parse(decoded) as Record<string, unknown>;
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
      return { validFormat: false, error: "Malformed license key: payload must decode to JSON claims." };
    }
    if (!/^[A-Za-z0-9_-]{86}$/.test(parts[2])) {
      return {
        validFormat: false,
        error: "Malformed license key: signature must be a canonical 64-byte unpadded Base64URL Ed25519 encoding.",
      };
    }
    const sigBase64 = parts[2].replace(/-/g, "+").replace(/_/g, "/") + "==";
    const sigRaw =
      typeof atob === "function"
        ? atob(sigBase64)
        : Buffer.from(sigBase64, "base64").toString("binary");
    if (sigRaw.length !== 64) {
      return { validFormat: false, error: "Malformed license key: Ed25519 signature must decode to 64 bytes." };
    }
    const reEncodedSig = (
      typeof btoa === "function"
        ? btoa(sigRaw)
        : Buffer.from(sigRaw, "binary").toString("base64")
    )
      .replace(/\+/g, "-")
      .replace(/\//g, "_")
      .replace(/=+$/, "");
    if (reEncodedSig !== parts[2]) {
      return {
        validFormat: false,
        error: "Malformed license key: non-canonical Base64URL Ed25519 signature bits.",
      };
    }
    return {
      validFormat: true,
      parsedClaims: {
        license_id: typeof parsed.license_id === "string" ? parsed.license_id : undefined,
        tenant_id: typeof parsed.tenant_id === "string" ? parsed.tenant_id : undefined,
        organization: typeof parsed.organization === "string" ? parsed.organization : undefined,
        expires_at: typeof parsed.expires_at === "string" ? parsed.expires_at : undefined,
      },
    };
  } catch {
    return { validFormat: false, error: "Malformed license key: unable to decode Base64URL claims JSON." };
  }
}
