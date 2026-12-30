package config

import (
	"os"
)

type Config struct {
	Host                string
	Port                string
	LogLevel            string
	BPFObjectPath       string
	SupabaseURL         string
	SupabaseAnonKey     string
	StripeWebhookSecret string
	LicensePublicKey    string
	RevokedLicenseIDs   string
	BillingAdminToken   string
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
		StripeWebhookSecret: getEnv("STRIPE_WEBHOOK_SECRET", ""),
		LicensePublicKey:    getEnv("FAULTPLANE_LICENSE_PUBLIC_KEY", ""),
		RevokedLicenseIDs:   getEnv("FAULTPLANE_REVOKED_LICENSE_IDS", ""),
		BillingAdminToken:   getEnv("FAULTPLANE_BILLING_ADMIN_TOKEN", ""),
	}
}

func getEnv(key, fallback string) string {
	value := os.Getenv(key)

	if value == "" {
		return fallback
	}

	return value
}
