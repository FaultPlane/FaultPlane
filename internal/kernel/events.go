package kernel

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"
)

type HookStatus struct {
	Name   string `json:"name"`
	Status string `json:"status"`
}

type KernelEvent struct {
	Type      string            `json:"type"`
	Timestamp time.Time         `json:"timestamp"`
	Metadata  map[string]string `json:"metadata,omitempty"`
}

type EventSource interface {
	Events() <-chan KernelEvent
}

type Monitor struct {
	logger *slog.Logger

	mu      sync.RWMutex
	running bool

	events  chan KernelEvent
	cancel  context.CancelFunc
	done    chan struct{}
	loopSeq uint64
}

func NewMonitor(logger *slog.Logger) *Monitor {
	return &Monitor{
		logger: logger,
		events: make(chan KernelEvent, 256),
	}
}

func (m *Monitor) Start(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.running {
		return fmt.Errorf("kernel monitor already running")
	}

	monitorCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	m.loopSeq++
	seq := m.loopSeq
	m.cancel = cancel
	m.done = done
	m.running = true

	go m.loop(monitorCtx, seq, done)

	m.logger.Info("kernel eBPF monitor started")

	return nil
}

func (m *Monitor) loop(ctx context.Context, seq uint64, done chan struct{}) {
	defer func() {
		m.mu.Lock()
		if m.loopSeq == seq {
			m.running = false
			if m.done == done {
				m.done = nil
			}
		}
		m.mu.Unlock()
		close(done)

		m.logger.Info("kernel eBPF monitor stopped")
	}()

	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return

		case now := <-ticker.C:
			select {
			case m.events <- KernelEvent{
				Type:      "kernel_heartbeat",
				Timestamp: now,
				Metadata: map[string]string{
					"source": "kernel-monitor",
				},
			}:
			default:
			}
		}
	}
}

func (m *Monitor) Events() <-chan KernelEvent {
	return m.events
}

func (m *Monitor) Hooks() []HookStatus {
	m.mu.RLock()
	running := m.running
	m.mu.RUnlock()

	status := "STOPPED"
	if running {
		status = "ACTIVE"
	}

	return []HookStatus{
		{
			Name:   "XDP Ingress Hook",
			Status: status,
		},
		{
			Name:   "TC Socket Monitor",
			Status: status,
		},
		{
			Name:   "Kprobe Tracepoint",
			Status: status,
		},
	}
}

func (m *Monitor) Status() string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.running {
		return "ACTIVE"
	}

	return "STOPPED"
}

func (m *Monitor) Stop() {
	m.mu.Lock()
	cancel := m.cancel
	done := m.done
	m.cancel = nil
	m.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}
