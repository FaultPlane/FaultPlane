package runtime

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/devloperdevesh/FaultPlane/internal/billing"
	"github.com/devloperdevesh/FaultPlane/internal/config"
	"github.com/devloperdevesh/FaultPlane/internal/control"
	"github.com/devloperdevesh/FaultPlane/internal/gateway"
	"github.com/devloperdevesh/FaultPlane/internal/kernel"
)

type Daemon struct {
	logger       *slog.Logger
	control      *control.Manager
	gateway      *gateway.Manager
	kernel       *kernel.Monitor
	kernelSource KernelEventSource
	bpfLoader    *kernel.Loader

	hookMu        sync.Mutex
	kernelRuntime KernelStateRuntime
	kernelActive  bool
}

func New(
	logger *slog.Logger,
	controlManager *control.Manager,
	gatewayManager *gateway.Manager,
) *Daemon {
	return &Daemon{
		logger:       logger,
		control:      controlManager,
		gateway:      gatewayManager,
		kernel:       kernel.NewMonitor(logger),
		kernelSource: NewKernelEventSource(logger),
		bpfLoader:    kernel.NewLoader(),
	}
}

func (d *Daemon) Start(ctx context.Context) error {
	d.logger.Info("faultplane daemon starting")

	go d.consumeKernelEvents(ctx)

	runtimeConfig := config.Load()

	if runtimeConfig.BPFObjectPath == "" {
		return fmt.Errorf("BPF object path is empty")
	}

	// Create the live platform-specific kernel runtime.
	kernelStateRuntime := newKernelStateRuntime(d.logger, d.bpfLoader, d.gateway.Registry())

	// Wire the live runtime into the control plane before either
	// component starts accepting work.
	if d.control == nil {
		return fmt.Errorf("control manager is nil")
	}

	if err := d.control.SetRuntime(kernelStateRuntime); err != nil {
		return fmt.Errorf("wire kernel runtime into control plane: %w", err)
	}

	d.hookMu.Lock()
	d.kernelRuntime = kernelStateRuntime
	d.hookMu.Unlock()

	detachKernelDataPlane := func() error {
		d.hookMu.Lock()
		defer d.hookMu.Unlock()
		if !d.kernelActive && !d.bpfLoader.Loaded() {
			return nil
		}
		if d.kernelRuntime != nil {
			d.kernelRuntime.Stop()
		}
		if err := d.bpfLoader.Close(); err != nil {
			d.logger.Error("failed to close eBPF loader on lock", "error", err)
		}
		d.kernelSource.Stop()
		d.kernel.Stop()
		d.kernelActive = false
		return nil
	}

	attachKernelDataPlane := func(attachCtx context.Context) error {
		if attachCtx != nil {
			if err := attachCtx.Err(); err != nil {
				return err
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}

		d.hookMu.Lock()
		defer d.hookMu.Unlock()
		if d.kernelActive {
			return nil
		}

		if d.kernel.Status() != "ACTIVE" {
			if err := d.kernel.Start(ctx); err != nil {
				return err
			}
		}

		if err := d.kernelSource.Start(ctx); err != nil {
			d.kernel.Stop()
			return fmt.Errorf("start kernel event source: %w", err)
		}

		if !d.bpfLoader.Loaded() {
			if err := d.bpfLoader.Load(runtimeConfig.BPFObjectPath); err != nil {
				d.kernelSource.Stop()
				d.kernel.Stop()
				return fmt.Errorf("load production eBPF programs: %w", err)
			}
		}

		if err := kernelStateRuntime.Start(ctx); err != nil {
			_ = d.bpfLoader.Close()
			d.kernelSource.Stop()
			d.kernel.Stop()
			return fmt.Errorf("start kernel state runtime: %w", err)
		}

		d.kernelActive = true
		return nil
	}

	var hookCtrl *billing.DataPlaneHookController
	var meter *billing.Meter
	if d.gateway != nil {
		hookCtrl = d.gateway.HookController()
		meter = d.gateway.Meter()
	}

	enterpriseLockConfigured := runtimeConfig.LicensePublicKey != "" && hookCtrl != nil
	if enterpriseLockConfigured {
		hookCtrl.SetLifecycleCallbacks(attachKernelDataPlane, detachKernelDataPlane)
		d.logger.Info("sub-kernel eBPF/data-plane hooks locked pending Ed25519 corporate license verification")
	} else {
		if err := attachKernelDataPlane(ctx); err != nil {
			return err
		}
	}

	workerRegistry := NewWorkerRegistry(
		d.gateway.WorkerStore(),
		d.gateway.Registry(),
		d.gateway.Topology(),
	)

	go workerRegistry.Start(ctx)

	if enterpriseLockConfigured && meter != nil {
		go d.watchLicenseExpiry(ctx, hookCtrl, meter)
	}

	go func() {
		if err := d.control.Start(ctx); err != nil {
			d.logger.Error(
				"control manager failed",
				"error", err,
			)
		}
	}()

	go func() {
		if err := d.gateway.StartWithKernel(ctx, d.kernel); err != nil {
			d.logger.Error(
				"gateway manager failed",
				"error", err,
			)
		}
	}()

	<-ctx.Done()

	_ = detachKernelDataPlane()

	transitions, errors := kernelStateRuntime.Stats()

	d.logger.Info(
		"faultplane daemon stopped",
		"kernel_enforcer_state", kernelStateRuntime.State(),
		"kernel_enforcer_transitions", transitions,
		"kernel_enforcer_errors", errors,
	)

	return nil
}

func (d *Daemon) watchLicenseExpiry(
	ctx context.Context,
	hookCtrl *billing.DataPlaneHookController,
	meter *billing.Meter,
) {
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if hookCtrl != nil && hookCtrl.HooksActive() {
				hookCtrl.Snapshot(meter.License(), meter, time.Now().UTC())
			}
		}
	}
}

func (d *Daemon) consumeKernelEvents(ctx context.Context) {
	events := d.kernelSource.Events()

	if events == nil {
		return
	}

	for {
		select {
		case <-ctx.Done():
			return

		case event, ok := <-events:
			if !ok {
				return
			}

			d.logger.Info(
				"kernel event entered runtime",
				"type", event.Type,
				"source", "kernel-event-source",
			)
		}
	}
}
