package gateway

import (
	"net/http"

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
	mux   *http.ServeMux
	meter *billing.Meter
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
	cfg := config.Load()
	meter := billing.NewMeter(cfg.StripeWebhookSecret)
	if engine == nil {
		engine = NewRoutingEngine()
	}
	profile := engine.Profile()
	meter.SetHardwareProfile(string(profile.ActiveTrack), profile.HasAVX512F)

	r := &Router{
		mux:   http.NewServeMux(),
		meter: meter,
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
) {
	// OpenAI-compatible Ollama chat completions proxy.
	r.mux.Handle(
		"/v1/chat/completions",
		newChatCompletionsProxyWithMeter(r.meter),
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
		api.BillingLedgerHandler(r.meter),
	)

	r.mux.Handle(
		"/api/billing/quota",
		api.BillingQuotaHandler(r.meter),
	)

	r.mux.Handle(
		"/api/billing/ingest",
		api.BillingMeterEventHandler(r.meter),
	)

	r.mux.Handle(
		"/api/billing/license/verify",
		api.BillingLicenseVerifyHandler(r.meter),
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
			auth.RequireSupabaseUser(verifier, api.WorkflowHandler(controller)),
		)

		r.mux.Handle(
			"/api/checkpoint",
			auth.RequireSupabaseUser(verifier, api.CheckpointHandler(controller, telemetryStore)),
		)

		r.mux.Handle(
			"/api/recover",
			auth.RequireSupabaseUser(verifier, http.HandlerFunc(api.RecoverHandler(controller, telemetryStore))),
		)
	}
}

func (r *Router) ServeHTTP(
	w http.ResponseWriter,
	req *http.Request,
) {
	r.mux.ServeHTTP(w, req)
}
