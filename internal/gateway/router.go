package gateway

import (
	"crypto/subtle"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/devloperdevesh/FaultPlane/experimental/finops"
	"github.com/devloperdevesh/FaultPlane/internal/api"
	"github.com/devloperdevesh/FaultPlane/internal/auth"
	"github.com/devloperdevesh/FaultPlane/internal/billing"
	"github.com/devloperdevesh/FaultPlane/internal/config"
	"github.com/devloperdevesh/FaultPlane/internal/control"
	"github.com/devloperdevesh/FaultPlane/internal/kernel"
	"github.com/devloperdevesh/FaultPlane/internal/smart"
	"github.com/devloperdevesh/FaultPlane/internal/telemetry"
)

type Router struct {
	mux      *http.ServeMux
	meter    *billing.Meter
	hookCtrl *billing.DataPlaneHookController
}

func NewRouter(
	registry *telemetry.Registry,
	collector *telemetry.Collector,
	workerStore *api.WorkerStore,
	telemetryStore *api.TelemetryStore,
	kernelMonitor *kernel.Monitor,
	topologyController *control.TopologyController,
	controller *control.Controller,
	smartRuntime *smart.Runtime,
) http.Handler {
	return NewRouterWithEngine(
		registry,
		collector,
		workerStore,
		telemetryStore,
		kernelMonitor,
		topologyController,
		controller,
		smartRuntime,
		NewRoutingEngine(),
	)
}

func NewRouterWithEngine(
	registry *telemetry.Registry,
	collector *telemetry.Collector,
	workerStore *api.WorkerStore,
	telemetryStore *api.TelemetryStore,
	kernelMonitor *kernel.Monitor,
	topologyController *control.TopologyController,
	controller *control.Controller,
	smartRuntime *smart.Runtime,
	engine *RoutingEngine,
) http.Handler {
	cfg := config.Load()
	return NewRouterWithEngineAndVerifier(
		registry,
		collector,
		workerStore,
		telemetryStore,
		kernelMonitor,
		topologyController,
		controller,
		smartRuntime,
		engine,
		auth.NewSupabaseTokenVerifier(cfg.SupabaseURL, cfg.SupabaseAnonKey),
	)
}

func NewRouterWithEngineAndVerifier(
	registry *telemetry.Registry,
	collector *telemetry.Collector,
	workerStore *api.WorkerStore,
	telemetryStore *api.TelemetryStore,
	kernelMonitor *kernel.Monitor,
	topologyController *control.TopologyController,
	controller *control.Controller,
	smartRuntime *smart.Runtime,
	engine *RoutingEngine,
	verifier auth.TokenVerifier,
) http.Handler {
	return NewRouterWithDependencies(
		registry,
		collector,
		workerStore,
		telemetryStore,
		kernelMonitor,
		topologyController,
		controller,
		smartRuntime,
		engine,
		verifier,
		nil,
		nil,
	)
}

// NewRouterWithDependencies wires the HTTP gateway router alongside shared runtime
// billing metering and sub-kernel hook lock controllers owned by the daemon manager.
func NewRouterWithDependencies(
	registry *telemetry.Registry,
	collector *telemetry.Collector,
	workerStore *api.WorkerStore,
	telemetryStore *api.TelemetryStore,
	kernelMonitor *kernel.Monitor,
	topologyController *control.TopologyController,
	controller *control.Controller,
	smartRuntime *smart.Runtime,
	engine *RoutingEngine,
	verifier auth.TokenVerifier,
	meter *billing.Meter,
	hookCtrl *billing.DataPlaneHookController,
) http.Handler {
	cfg := config.Load()
	if engine == nil {
		engine = NewRoutingEngine()
	}
	if meter == nil {
		meter = billing.NewMeterWithConfig(billing.MeterConfig{
			StripeWebhookSecret: cfg.StripeWebhookSecret,
			LicensePublicKeyHex: cfg.LicensePublicKey,
			RevokedLicenseIDs:   cfg.RevokedLicenseIDs,
		})
	}
	profile := engine.Profile()
	meter.SetHardwareProfile(string(profile.ActiveTrack), profile.HasAVX512F)

	var kernelHookCountFn func() int
	if kernelMonitor != nil {
		kernelHookCountFn = func() int {
			if kernelMonitor.Status() != "ACTIVE" {
				return 0
			}
			return len(kernelMonitor.Hooks())
		}
	}
	if hookCtrl == nil {
		hookCtrl = billing.NewDataPlaneHookController(kernelHookCountFn)
	} else if kernelHookCountFn != nil {
		hookCtrl.SetKernelHookCountFn(kernelHookCountFn)
	}

	r := &Router{
		mux:      http.NewServeMux(),
		meter:    meter,
		hookCtrl: hookCtrl,
	}

	r.registerRoutes(
		registry,
		collector,
		workerStore,
		telemetryStore,
		kernelMonitor,
		topologyController,
		controller,
		smartRuntime,
		engine,
		verifier,
		cfg.BillingAdminToken,
	)

	return TelemetryMiddlewareWithMeter(
		collector,
		telemetryStore,
		r.meter,
		r,
	)
}

func (r *Router) registerRoutes(
	registry *telemetry.Registry,
	collector *telemetry.Collector,
	workerStore *api.WorkerStore,
	telemetryStore *api.TelemetryStore,
	kernelMonitor *kernel.Monitor,
	topologyController *control.TopologyController,
	controller *control.Controller,
	smartRuntime *smart.Runtime,
	engine *RoutingEngine,
	verifier auth.TokenVerifier,
	billingAdminToken string,
) {
	// OpenAI-compatible Ollama chat completions proxy.
	r.mux.Handle(
		"/v1/chat/completions",
		newChatCompletionsProxyWithDependencies(r.meter, verifier, r.hookCtrl),
	)

	r.mux.HandleFunc(
		"/health",
		healthHandler(registry),
	)

	r.mux.Handle(
		"/api/demo/telemetry",
		api.DemoTelemetryHandler(collector, telemetryStore),
	)

	r.mux.HandleFunc(
		"/api/hardware/status",
		func(w http.ResponseWriter, req *http.Request) {
			writeJSON(w, http.StatusOK, engine.Profile())
		},
	)

	metricsHandler := api.MetricsHandler(registry)
	r.mux.Handle("/api/metrics", metricsHandler)
	r.mux.Handle("/metrics", metricsHandler)

	r.mux.Handle(
		"/api/memory/matrix",
		api.MemoryMatrixHandler(nil),
	)

	r.mux.Handle(
		"/api/memory/matrix/stream",
		api.MemoryMatrixStreamHandler(nil),
	)

	r.mux.Handle(
		"/api/smart/anomaly",
		api.NewSmartAnomalyHandler(smartRuntime),
	)

	r.mux.Handle(
		"/api/v1/metrics/prometheus",
		telemetry.PrometheusHandler(registry),
	)

	r.mux.Handle(
		"/api/finops",
		finops.NewHandler(registry),
	)

	r.mux.Handle(
		"/api/billing/ledger",
		requireBillingAccess(verifier, billingAdminToken, false, api.BillingLedgerHandler(r.meter)),
	)

	r.mux.Handle(
		"/api/billing/quota",
		requireBillingAccess(verifier, billingAdminToken, true, api.BillingQuotaHandler(r.meter)),
	)

	r.mux.Handle(
		"/api/billing/ingest",
		requireBillingAccess(verifier, billingAdminToken, true, api.BillingMeterEventHandler(r.meter)),
	)

	r.mux.Handle(
		"/api/billing/license/verify",
		requireBillingAccess(verifier, billingAdminToken, true, api.BillingLicenseVerifyHandler(r.meter)),
	)

	r.mux.Handle(
		"/api/onboarding/license/status",
		requireBillingAccess(verifier, billingAdminToken, false, api.OnboardingLicenseStatusHandler(r.meter, r.hookCtrl)),
	)

	r.mux.Handle(
		"/api/onboarding/license/verify",
		requireBillingAccess(verifier, billingAdminToken, true, api.OnboardingLicenseVerifyHandler(r.meter, r.hookCtrl)),
	)

	r.mux.Handle(
		"/api/onboarding/hooks/initialize",
		requireBillingAccess(verifier, billingAdminToken, true, api.OnboardingHooksInitializeHandler(r.meter, r.hookCtrl)),
	)

	r.mux.Handle(
		"/api/onboarding/license/revoke",
		requireBillingAccess(verifier, billingAdminToken, true, api.OnboardingLicenseRevokeHandler(r.meter, r.hookCtrl)),
	)

	r.mux.Handle(
		"/api/billing/stripe/webhook",
		api.BillingStripeWebhookHandler(r.meter),
	)

	r.mux.Handle(
		"/api/workers",
		api.WorkersHandler(workerStore),
	)

	r.mux.Handle(
		"/api/workers/",
		api.WorkersHandler(workerStore),
	)

	r.mux.Handle(
		"/api/telemetry",
		api.TelemetryHandler(telemetryStore),
	)

	r.mux.Handle(
		"/api/logs",
		api.LogsHandler(telemetryStore),
	)

	r.mux.Handle(
		"/api/network/events",
		api.NetworkEventsHandler(telemetryStore),
	)

	if kernelMonitor != nil {
		ebpfHandler := api.NewEBPFHandler(kernelMonitor)

		r.mux.HandleFunc(
			"/api/ebpf/status",
			ebpfHandler.Status,
		)

		r.mux.HandleFunc(
			"/api/ebpf/events",
			ebpfHandler.Events,
		)

		r.mux.HandleFunc(
			"/api/ebpf/hooks",
			ebpfHandler.Hooks,
		)
	}

	if topologyController != nil {
		topologyHandler := api.NewTopologyHandler(topologyController)

		r.mux.HandleFunc(
			"/api/topology",
			topologyHandler.Get,
		)
	}

	if controller != nil {
		r.mux.Handle(
			"/api/workflows",
			auth.RequireSupabaseUser(verifier, withAuthenticatedTenant(api.WorkflowHandler(controller))),
		)

		r.mux.Handle(
			"/api/checkpoint",
			auth.RequireSupabaseUser(verifier, withAuthenticatedTenant(api.CheckpointHandler(controller, telemetryStore))),
		)

		r.mux.Handle(
			"/api/recover",
			auth.RequireSupabaseUser(
				verifier,
				withEnterpriseHookGate(
					r.meter,
					r.hookCtrl,
					withAuthenticatedTenant(http.HandlerFunc(api.RecoverHandler(controller, telemetryStore))),
				),
			),
		)
	}
}

func withEnterpriseHookGate(
	meter *billing.Meter,
	hookCtrl *billing.DataPlaneHookController,
	next http.Handler,
) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hookCtrl != nil && meter != nil && meter.License() != nil &&
			meter.License().Status().IssuerKeyConfigured && !hookCtrl.HooksActive() {
			http.Error(
				w,
				"enterprise deployment lock active: verify corporate Ed25519 license and initialize sub-kernel hooks before recovery",
				http.StatusForbidden,
			)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func withAuthenticatedTenant(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if userID, ok := auth.UserIDFromContext(r.Context()); ok {
			if reqState := meterRequestStateFromContext(r.Context()); reqState != nil {
				reqState.setTenantID("user:" + userID)
			}
		}
		next.ServeHTTP(w, r)
	})
}

func requireBillingAccess(
	verifier auth.TokenVerifier,
	billingAdminToken string,
	requireAdminTokenWhenConfigured bool,
	next http.Handler,
) http.Handler {
	trimmedAdminToken := strings.TrimSpace(billingAdminToken)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if trimmedAdminToken != "" {
			if presented := extractBillingAdminToken(r); presented != "" &&
				subtle.ConstantTimeCompare([]byte(presented), []byte(trimmedAdminToken)) == 1 {
				next.ServeHTTP(w, r.WithContext(api.WithBillingAdmin(r.Context())))
				return
			}
			if requireAdminTokenWhenConfigured {
				w.Header().Set("WWW-Authenticate", `Bearer realm="FaultPlane-Billing-Admin"`)
				http.Error(w, "billing admin authorization required", http.StatusUnauthorized)
				return
			}
		}

		if verifier != nil && verifier.Configured() {
			auth.RequireSupabaseUser(verifier, next).ServeHTTP(w, r)
			return
		}

		if trimmedAdminToken != "" {
			w.Header().Set("WWW-Authenticate", `Bearer realm="FaultPlane-Billing-Admin"`)
			http.Error(w, "billing admin authorization required", http.StatusUnauthorized)
			return
		}

		if !isBillingLoopbackRemote(r.RemoteAddr) || !isBillingLocalOrigin(r.Header.Get("Origin")) {
			http.Error(w, "billing endpoints require authentication or local loopback access", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func extractBillingAdminToken(r *http.Request) string {
	if hdr := strings.TrimSpace(r.Header.Get("X-FaultPlane-Billing-Admin-Token")); hdr != "" {
		return hdr
	}
	authValues := r.Header.Values("Authorization")
	if len(authValues) != 1 {
		return ""
	}
	parts := strings.Fields(authValues[0])
	if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") {
		return parts[1]
	}
	return ""
}

func isBillingLoopbackRemote(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = strings.Trim(remoteAddr, "[]")
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func isBillingLocalOrigin(origin string) bool {
	if origin == "" {
		return true
	}
	parsed, err := url.Parse(origin)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return false
	}
	host := parsed.Hostname()
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (r *Router) ServeHTTP(
	w http.ResponseWriter,
	req *http.Request,
) {
	r.mux.ServeHTTP(w, req)
}
