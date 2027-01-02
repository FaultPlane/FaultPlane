package gateway

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/devloperdevesh/FaultPlane/internal/api"
	"github.com/devloperdevesh/FaultPlane/internal/auth"
	"github.com/devloperdevesh/FaultPlane/internal/billing"
	"github.com/devloperdevesh/FaultPlane/internal/config"
	"github.com/devloperdevesh/FaultPlane/internal/control"
	"github.com/devloperdevesh/FaultPlane/internal/kernel"
	"github.com/devloperdevesh/FaultPlane/internal/smart"
	"github.com/devloperdevesh/FaultPlane/internal/telemetry"
)

type Manager struct {
	logger         *slog.Logger
	registry       *telemetry.Registry
	collector      *telemetry.Collector
	workerStore    *api.WorkerStore
	telemetryStore *api.TelemetryStore
	topology       *control.TopologyController
	controller     *control.Controller
	smartRuntime   *smart.Runtime
	routingEngine  *RoutingEngine
	meter          *billing.Meter
	hookCtrl       *billing.DataPlaneHookController
	config         config.Config
}

func New(
	logger *slog.Logger,
	registry *telemetry.Registry,
	collector *telemetry.Collector,
	controller *control.Controller,
	smartRuntime *smart.Runtime,
) *Manager {
	cfg := config.Load()
	events := api.NewTelemetryStore()
	engine := NewRoutingEngine()
	meter := billing.NewMeterWithConfig(billing.MeterConfig{
		StripeWebhookSecret: cfg.StripeWebhookSecret,
		LicensePublicKeyHex: cfg.LicensePublicKey,
		RevokedLicenseIDs:   cfg.RevokedLicenseIDs,
	})
	profile := engine.Profile()
	meter.SetHardwareProfile(string(profile.ActiveTrack), profile.HasAVX512F)
	hookCtrl := billing.NewDataPlaneHookController(nil)

	return &Manager{
		logger:         logger,
		registry:       registry,
		collector:      collector,
		workerStore:    api.NewWorkerStoreWithTelemetry(events),
		telemetryStore: events,
		topology:       control.NewTopologyController(),
		controller:     controller,
		smartRuntime:   smartRuntime,
		routingEngine:  engine,
		meter:          meter,
		hookCtrl:       hookCtrl,
		config:         cfg,
	}
}

func (m *Manager) RoutingEngine() *RoutingEngine {
	return m.routingEngine
}

func (m *Manager) Meter() *billing.Meter {
	return m.meter
}

func (m *Manager) HookController() *billing.DataPlaneHookController {
	return m.hookCtrl
}

func (m *Manager) Registry() *telemetry.Registry {
	return m.registry
}

func (m *Manager) WorkerStore() *api.WorkerStore {
	return m.workerStore
}

func (m *Manager) TelemetryStore() *api.TelemetryStore {
	return m.telemetryStore
}

func (m *Manager) Topology() *control.TopologyController {
	return m.topology
}

func (m *Manager) Start(ctx context.Context) error {
	return m.start(ctx, nil)
}

func (m *Manager) StartWithKernel(
	ctx context.Context,
	monitor *kernel.Monitor,
) error {
	return m.start(ctx, monitor)
}

func (m *Manager) start(
	ctx context.Context,
	monitor *kernel.Monitor,
) error {
	m.logger.Info(
		"gateway starting",
		"host", m.config.Host,
		"port", m.config.Port,
	)

	m.logger.Info(
		"hardware vector registry initialized",
		"track", m.routingEngine.ActiveTrack(),
		"has_avx512", m.routingEngine.Profile().HasAVX512F,
		"vector_bits", m.routingEngine.Profile().VectorBits,
		"parallel_lanes", m.routingEngine.Profile().ParallelLanes,
	)

	handler := NewRouterWithDependencies(
		m.registry,
		m.collector,
		m.workerStore,
		m.telemetryStore,
		monitor,
		m.topology,
		m.controller,
		m.smartRuntime,
		m.routingEngine,
		auth.NewSupabaseTokenVerifier(m.config.SupabaseURL, m.config.SupabaseAnonKey),
		m.meter,
		m.hookCtrl,
	)

	server := NewServer(handler, m.config)
	return m.serveWithShutdown(ctx, server, server.Start)
}

func (m *Manager) serveWithShutdown(
	ctx context.Context,
	server *Server,
	startFn func() error,
) error {
	shutdownDone := make(chan struct{})
	serveDone := make(chan struct{})

	go func() {
		defer close(shutdownDone)

		select {
		case <-ctx.Done():
		case <-serveDone:
			return
		}

		m.logger.Info("gateway shutdown initiated")

		shutdownCtx, cancel := context.WithTimeout(
			context.Background(),
			5*time.Second,
		)
		defer cancel()

		if err := server.Shutdown(shutdownCtx); err != nil {
			m.logger.Error(
				"gateway shutdown failed",
				"error", err,
			)
			return
		}

		m.logger.Info("gateway shutdown completed cleanly")
	}()

	err := startFn()
	close(serveDone)
	<-shutdownDone

	if err == http.ErrServerClosed {
		return nil
	}

	return err
}
