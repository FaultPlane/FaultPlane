// SPDX-License-Identifier: Apache-2.0

package billing

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"time"
)

var (
	// ErrDeploymentLocked indicates sub-kernel data-plane hooks cannot initialize without a verified license.
	ErrDeploymentLocked = errors.New("enterprise deployment lock active: verified Ed25519 corporate license required before initializing sub-kernel hooks")
)

// SubKernelHookDescriptor represents one sub-kernel or Layer 4 data-plane hook controlled by deployment locks.
type SubKernelHookDescriptor struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Subsystem   string `json:"subsystem"`
	Initialized bool   `json:"initialized"`
	Locked      bool   `json:"locked"`
	Status      string `json:"status"`
	Note        string `json:"note"`
}

// HookActivationRecord audits asynchronous license validation and hook initialization attempts.
type HookActivationRecord struct {
	Timestamp time.Time `json:"timestamp"`
	Action    string    `json:"action"`
	Outcome   string    `json:"outcome"`
	LicenseID string    `json:"license_id,omitempty"`
	Reason    string    `json:"reason"`
}

// DataPlaneHookState summarizes current deployment lock and hook initialization readiness.
type DataPlaneHookState struct {
	DeploymentLocked       bool                      `json:"deployment_locked"`
	HooksInitialized       bool                      `json:"hooks_initialized"`
	LockReason             string                    `json:"lock_reason"`
	LicenseStatus          string                    `json:"license_status"`
	InitializedByLicenseID string                    `json:"initialized_by_license_id,omitempty"`
	InitializedAt          time.Time                 `json:"initialized_at,omitempty"`
	RuntimePlatform        string                    `json:"runtime_platform"`
	KernelMonitorHooks     int                       `json:"kernel_monitor_hooks"`
	Hooks                  []SubKernelHookDescriptor `json:"hooks"`
	RecentEvents           []HookActivationRecord    `json:"recent_events"`
}

// DataPlaneHookController enforces enterprise deployment locks by blocking sub-kernel hook
// initialization until Ed25519 corporate license verification succeeds, and re-locking on expiry or revocation.
type DataPlaneHookController struct {
	lifecycleMu            sync.Mutex
	mu                     sync.Mutex
	initialized            bool
	initializedAt          time.Time
	initializedByLicenseID string
	lastLockReason         string
	kernelHookCountFn      func() int
	onAttach               func(context.Context) error
	onDetach               func() error
	events                 []HookActivationRecord
}

// NewDataPlaneHookController creates a locked hook controller gated on Ed25519 license verification.
func NewDataPlaneHookController(kernelHookCountFn func() int) *DataPlaneHookController {
	return &DataPlaneHookController{
		lastLockReason:    "UNPROVISIONED_FREE_CORE",
		kernelHookCountFn: kernelHookCountFn,
		events:            make([]HookActivationRecord, 0, 16),
	}
}

// SetLifecycleCallbacks registers kernel/runtime attach and detach callbacks executed whenever
// enterprise sub-kernel hooks transition between locked and unlocked/active states.
func (c *DataPlaneHookController) SetLifecycleCallbacks(
	onAttach func(context.Context) error,
	onDetach func() error,
) {
	if c == nil {
		return
	}
	c.lifecycleMu.Lock()
	defer c.lifecycleMu.Unlock()
	c.mu.Lock()
	c.onAttach = onAttach
	c.onDetach = onDetach
	c.mu.Unlock()
}

// SetKernelHookCountFn updates the runtime kernel hook count provider safely.
func (c *DataPlaneHookController) SetKernelHookCountFn(fn func() int) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.kernelHookCountFn = fn
	c.mu.Unlock()
}

// HooksActive reports whether enterprise sub-kernel data-plane hooks are currently initialized and unlocked.
func (c *DataPlaneHookController) HooksActive() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.initialized
}

func (c *DataPlaneHookController) appendEventLocked(rec HookActivationRecord) {
	c.events = append([]HookActivationRecord{rec}, c.events...)
	if len(c.events) > 20 {
		c.events = c.events[:20]
	}
}

func (c *DataPlaneHookController) kernelHooksCountLocked() int {
	if c == nil || c.kernelHookCountFn == nil {
		return 0
	}
	return c.kernelHookCountFn()
}

func (c *DataPlaneHookController) kernelHooksCount() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	fn := c.kernelHookCountFn
	c.mu.Unlock()
	if fn == nil {
		return 0
	}
	return fn()
}

func (c *DataPlaneHookController) buildHookDescriptors(initialized bool, lockReason string) []SubKernelHookDescriptor {
	ebpfNote := "Requires Linux kernel eBPF runtime; control gate enforces Ed25519 lock before hook attach."
	if runtime.GOOS == "linux" {
		ebpfNote = "Linux eBPF sockmap/TCP state hook gated on verified Ed25519 corporate license."
	}

	hookStatus := "LOCKED"
	if initialized {
		hookStatus = "INITIALIZED_ACTIVE"
	} else if lockReason == "REVOKED" || lockReason == "EXPIRED" {
		hookStatus = "LOCKED_" + lockReason
	}

	return []SubKernelHookDescriptor{
		{
			ID:          "l4_cas_wire_tap",
			Name:        "Layer 4 CAS Wire Metering & Shunt Guard",
			Subsystem:   "go_l4_dataplane",
			Initialized: initialized,
			Locked:      !initialized,
			Status:      hookStatus,
			Note:        "Lock-free CAS telemetry & failover shunt admission.",
		},
		{
			ID:          "ebpf_sockmap_failover",
			Name:        "Sub-Kernel Sockmap Fast-Failover Hook",
			Subsystem:   "ebpf_sockmap",
			Initialized: initialized,
			Locked:      !initialized,
			Status:      hookStatus,
			Note:        ebpfNote,
		},
		{
			ID:          "checkpoint_ring_guard",
			Name:        "Volatile Context Ring-Buffer Guard",
			Subsystem:   "checkpoint_dataplane",
			Initialized: initialized,
			Locked:      !initialized,
			Status:      hookStatus,
			Note:        "Protects multi-turn agent inference chains on upstream preemption.",
		},
	}
}

// Snapshot returns current deployment lock and hook initialization state, automatically re-locking
// if the attached license is unverified, expired, or revoked.
func (c *DataPlaneHookController) Snapshot(verifier *LicenseVerifier, meter *Meter, now time.Time) DataPlaneHookState {
	status := LicenseStatus{Status: "UNPROVISIONED_FREE_CORE"}
	if verifier != nil {
		status = verifier.StatusAt(now, meter)
	}

	if c == nil {
		return DataPlaneHookState{
			DeploymentLocked: true,
			HooksInitialized: false,
			LockReason:       status.Status,
			LicenseStatus:    status.Status,
			RuntimePlatform:  fmt.Sprintf("%s/%s", runtime.GOOS, runtime.GOARCH),
		}
	}

	c.mu.Lock()
	needAutoRelock := c.initialized && !status.Verified
	if needAutoRelock {
		c.mu.Unlock()
		c.lifecycleMu.Lock()
		// Re-check latest license state under lifecycle serialization before detaching hooks.
		if verifier != nil {
			status = verifier.StatusAt(now, meter)
		}
		var detachFn func() error
		c.mu.Lock()
		if c.initialized && !status.Verified {
			c.initialized = false
			c.initializedAt = time.Time{}
			c.initializedByLicenseID = ""
			c.lastLockReason = status.Status
			c.appendEventLocked(HookActivationRecord{
				Timestamp: now.UTC(),
				Action:    "AUTO_RELOCK",
				Outcome:   "LOCKED",
				LicenseID: status.LicenseID,
				Reason:    fmt.Sprintf("Sub-kernel hooks re-locked automatically (%s).", status.Status),
			})
			detachFn = c.onDetach
		}
		c.mu.Unlock()
		if detachFn != nil {
			_ = detachFn()
		}
		c.lifecycleMu.Unlock()
		c.mu.Lock()
	} else if !status.Verified {
		c.lastLockReason = status.Status
	}
	defer c.mu.Unlock()

	lockReason := ""
	if !c.initialized {
		lockReason = c.lastLockReason
		if lockReason == "" {
			lockReason = status.Status
		}
	}

	events := make([]HookActivationRecord, len(c.events))
	copy(events, c.events)

	return DataPlaneHookState{
		DeploymentLocked:       !c.initialized,
		HooksInitialized:       c.initialized,
		LockReason:             lockReason,
		LicenseStatus:          status.Status,
		InitializedByLicenseID: c.initializedByLicenseID,
		InitializedAt:          c.initializedAt,
		RuntimePlatform:        fmt.Sprintf("%s/%s", runtime.GOOS, runtime.GOARCH),
		KernelMonitorHooks:     c.kernelHooksCountLocked(),
		Hooks:                  c.buildHookDescriptors(c.initialized, lockReason),
		RecentEvents:           events,
	}
}

// InitializeHooks asynchronously verifies that an active, non-expired, non-revoked Ed25519
// license is present before unlocking and attaching real kernel/data-plane hooks.
func (c *DataPlaneHookController) InitializeHooks(
	ctx context.Context,
	verifier *LicenseVerifier,
	meter *Meter,
	now time.Time,
) (DataPlaneHookState, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return c.Snapshot(verifier, meter, now), err
		}
	}

	if c == nil {
		status := LicenseStatus{Status: "UNPROVISIONED_FREE_CORE"}
		if verifier != nil {
			status = verifier.StatusAt(now, meter)
		}
		return DataPlaneHookState{DeploymentLocked: true, LockReason: status.Status}, ErrDeploymentLocked
	}

	c.lifecycleMu.Lock()
	defer c.lifecycleMu.Unlock()

	status := LicenseStatus{Status: "UNPROVISIONED_FREE_CORE"}
	if verifier != nil {
		status = verifier.StatusAt(now, meter)
	}

	if !status.Verified {
		c.mu.Lock()
		wasInitialized := c.initialized
		c.initialized = false
		c.initializedAt = time.Time{}
		c.initializedByLicenseID = ""
		c.lastLockReason = status.Status
		c.appendEventLocked(HookActivationRecord{
			Timestamp: now.UTC(),
			Action:    "INITIALIZE_ATTEMPT",
			Outcome:   "BLOCKED",
			LicenseID: status.LicenseID,
			Reason:    fmt.Sprintf("Blocked hook initialization: license state is %s.", status.Status),
		})
		detachFn := c.onDetach
		events := make([]HookActivationRecord, len(c.events))
		copy(events, c.events)
		hookCount := c.kernelHooksCountLocked()
		c.mu.Unlock()

		if wasInitialized && detachFn != nil {
			_ = detachFn()
		}

		return DataPlaneHookState{
			DeploymentLocked:   true,
			HooksInitialized:   false,
			LockReason:         status.Status,
			LicenseStatus:      status.Status,
			RuntimePlatform:    fmt.Sprintf("%s/%s", runtime.GOOS, runtime.GOARCH),
			KernelMonitorHooks: hookCount,
			Hooks:              c.buildHookDescriptors(false, status.Status),
			RecentEvents:       events,
		}, ErrDeploymentLocked
	}

	if ctx != nil {
		if err := ctx.Err(); err != nil {
			c.mu.Lock()
			initialized := c.initialized
			hookCount := c.kernelHooksCountLocked()
			c.mu.Unlock()
			return DataPlaneHookState{
				DeploymentLocked:   !initialized,
				HooksInitialized:   initialized,
				LockReason:         err.Error(),
				LicenseStatus:      status.Status,
				RuntimePlatform:    fmt.Sprintf("%s/%s", runtime.GOOS, runtime.GOARCH),
				KernelMonitorHooks: hookCount,
				Hooks:              c.buildHookDescriptors(initialized, err.Error()),
			}, err
		}
	}

	c.mu.Lock()
	attachFn := c.onAttach
	detachFn := c.onDetach
	c.mu.Unlock()

	if attachFn != nil {
		if attachErr := attachFn(ctx); attachErr != nil {
			if detachFn != nil {
				_ = detachFn()
			}
			c.mu.Lock()
			c.initialized = false
			c.initializedAt = time.Time{}
			c.initializedByLicenseID = ""
			c.lastLockReason = "KERNEL_HOOK_ATTACH_FAILED"
			c.appendEventLocked(HookActivationRecord{
				Timestamp: now.UTC(),
				Action:    "INITIALIZE_ATTEMPT",
				Outcome:   "FAILED",
				LicenseID: status.LicenseID,
				Reason:    fmt.Sprintf("Sub-kernel attach failed: %v", attachErr),
			})
			events := make([]HookActivationRecord, len(c.events))
			copy(events, c.events)
			hookCount := c.kernelHooksCountLocked()
			c.mu.Unlock()
			return DataPlaneHookState{
				DeploymentLocked:   true,
				HooksInitialized:   false,
				LockReason:         "KERNEL_HOOK_ATTACH_FAILED",
				LicenseStatus:      status.Status,
				RuntimePlatform:    fmt.Sprintf("%s/%s", runtime.GOOS, runtime.GOARCH),
				KernelMonitorHooks: hookCount,
				Hooks:              c.buildHookDescriptors(false, "KERNEL_HOOK_ATTACH_FAILED"),
				RecentEvents:       events,
			}, attachErr
		}
	}

	// Re-check license state in case a concurrent revocation occurred while attaching kernel hooks.
	if verifier != nil {
		latestStatus := verifier.StatusAt(now, meter)
		if !latestStatus.Verified {
			if detachFn != nil {
				_ = detachFn()
			}
			c.mu.Lock()
			c.initialized = false
			c.initializedAt = time.Time{}
			c.initializedByLicenseID = ""
			c.lastLockReason = latestStatus.Status
			c.appendEventLocked(HookActivationRecord{
				Timestamp: now.UTC(),
				Action:    "INITIALIZE_ATTEMPT",
				Outcome:   "BLOCKED",
				LicenseID: latestStatus.LicenseID,
				Reason:    fmt.Sprintf("Aborted hook activation: license transitioned to %s.", latestStatus.Status),
			})
			events := make([]HookActivationRecord, len(c.events))
			copy(events, c.events)
			hookCount := c.kernelHooksCountLocked()
			c.mu.Unlock()
			return DataPlaneHookState{
				DeploymentLocked:   true,
				HooksInitialized:   false,
				LockReason:         latestStatus.Status,
				LicenseStatus:      latestStatus.Status,
				RuntimePlatform:    fmt.Sprintf("%s/%s", runtime.GOOS, runtime.GOARCH),
				KernelMonitorHooks: hookCount,
				Hooks:              c.buildHookDescriptors(false, latestStatus.Status),
				RecentEvents:       events,
			}, ErrDeploymentLocked
		}
		status = latestStatus
	}

	c.mu.Lock()
	c.initialized = true
	c.initializedAt = now.UTC()
	c.initializedByLicenseID = status.LicenseID
	c.lastLockReason = ""
	c.appendEventLocked(HookActivationRecord{
		Timestamp: now.UTC(),
		Action:    "INITIALIZE_HOOKS",
		Outcome:   "UNLOCKED_ACTIVE",
		LicenseID: status.LicenseID,
		Reason:    fmt.Sprintf("Sub-kernel data-plane hooks initialized for %s (%s).", status.Organization, status.LicenseID),
	})

	events := make([]HookActivationRecord, len(c.events))
	copy(events, c.events)
	hookCount := c.kernelHooksCountLocked()
	initID := c.initializedByLicenseID
	initAt := c.initializedAt
	c.mu.Unlock()

	return DataPlaneHookState{
		DeploymentLocked:       false,
		HooksInitialized:       true,
		LicenseStatus:          status.Status,
		InitializedByLicenseID: initID,
		InitializedAt:          initAt,
		RuntimePlatform:        fmt.Sprintf("%s/%s", runtime.GOOS, runtime.GOARCH),
		KernelMonitorHooks:     hookCount,
		Hooks:                  c.buildHookDescriptors(true, ""),
		RecentEvents:           events,
	}, nil
}

// ForceLock immediately disarms sub-kernel data-plane hooks upon license revocation or failed verification.
func (c *DataPlaneHookController) ForceLock(reason, licenseID, detail string, now time.Time) {
	if c == nil {
		return
	}
	c.lifecycleMu.Lock()
	defer c.lifecycleMu.Unlock()

	c.mu.Lock()
	c.initialized = false
	c.initializedAt = time.Time{}
	c.initializedByLicenseID = ""
	c.lastLockReason = reason
	c.appendEventLocked(HookActivationRecord{
		Timestamp: now.UTC(),
		Action:    "FORCE_LOCK",
		Outcome:   "LOCKED",
		LicenseID: licenseID,
		Reason:    detail,
	})
	detachFn := c.onDetach
	c.mu.Unlock()

	if detachFn != nil {
		_ = detachFn()
	}
}
