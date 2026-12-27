package config

import (
	"os"
	"strconv"
)

const DefaultMaxStreamPayloadBytes int64 = 10 * 1024 * 1024

type Config struct {
	Host                  string
	Port                  string
	LogLevel              string
	BPFObjectPath         string
	SupabaseURL           string
	SupabaseAnonKey       string
	StripeWebhookSecret   string
	LicensePublicKey      string
	BillingAdminToken     string
	MaxStreamPayloadBytes int64
}

func Load() Config {
	return Config{
		Host:     getEnv("FAULTPLANE_HOST", "0.0.0.0"),
		Port:     getEnv("FAULTPLANE_PORT", "8080"),
		LogLevel: getEnv("FAULTPLANE_LOG_LEVEL", "info"),
		BPFObjectPath: getEnv(
			"FAULTPLANE_BPF_OBJECT",
			"/usr/local/lib/faultplane/bpf/sockmap.bpf.o",
		),
		SupabaseURL: getEnv(
			"FAULTPLANE_SUPABASE_URL",
			getEnv("NEXT_PUBLIC_SUPABASE_URL", ""),
		),
		SupabaseAnonKey: getEnv(
			"FAULTPLANE_SUPABASE_ANON_KEY",
			getEnv("NEXT_PUBLIC_SUPABASE_ANON_KEY", ""),
		),
		StripeWebhookSecret:   getEnv("STRIPE_WEBHOOK_SECRET", ""),
		LicensePublicKey:      getEnv("FAULTPLANE_LICENSE_PUBLIC_KEY", ""),
		BillingAdminToken:     getEnv("FAULTPLANE_BILLING_ADMIN_TOKEN", ""),
		MaxStreamPayloadBytes: LoadMaxStreamPayloadBytes(),
	}
}

// LoadMaxStreamPayloadBytes returns the configured MAX_STREAM_PAYLOAD_BYTES
// limit or DefaultMaxStreamPayloadBytes (10 MiB) when unset or invalid.
func LoadMaxStreamPayloadBytes() int64 {
	raw := os.Getenv("MAX_STREAM_PAYLOAD_BYTES")
	if raw == "" {
		return DefaultMaxStreamPayloadBytes
	}
	parsed, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || parsed <= 0 {
		return DefaultMaxStreamPayloadBytes
	}
	return parsed
}

func getEnv(key, fallback string) string {
	value := os.Getenv(key)

	if value == "" {
		return fallback
	}

	return value
}
