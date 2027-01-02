package gateway

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/devloperdevesh/FaultPlane/internal/api"
	"github.com/devloperdevesh/FaultPlane/internal/billing"
	"github.com/devloperdevesh/FaultPlane/internal/telemetry"
)

type meterRequestState struct {
	mu              sync.Mutex
	tenantID        string
	reservedLoops   uint64
	committedMasked uint64
}

func (s *meterRequestState) setTenantID(id string) {
	if s == nil {
		return
	}
	if normalized, ok := billing.NormalizeTenantID(id); ok {
		s.mu.Lock()
		s.tenantID = normalized
		s.mu.Unlock()
	}
}

func (s *meterRequestState) getTenantID() string {
	if s == nil {
		return "default-workspace"
	}
	s.mu.Lock()
	id := s.tenantID
	s.mu.Unlock()
	if id == "" {
		return "default-workspace"
	}
	return id
}

func (s *meterRequestState) addCommittedMasked(delta uint64) {
	if s == nil || delta == 0 {
		return
	}
	s.mu.Lock()
	s.committedMasked += delta
	s.mu.Unlock()
}

func (s *meterRequestState) consumeRemainingReservation() uint64 {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.reservedLoops <= s.committedMasked {
		s.reservedLoops = 0
		s.committedMasked = 0
		return 0
	}
	unused := s.reservedLoops - s.committedMasked
	s.reservedLoops = 0
	s.committedMasked = 0
	return unused
}

type meterRequestStateKey struct{}

func withMeterRequestState(ctx context.Context, state *meterRequestState) context.Context {
	return context.WithValue(ctx, meterRequestStateKey{}, state)
}

func meterRequestStateFromContext(ctx context.Context) *meterRequestState {
	state, _ := ctx.Value(meterRequestStateKey{}).(*meterRequestState)
	return state
}

type countingReadCloser struct {
	inner     io.ReadCloser
	bytesRead atomic.Uint64
}

func (c *countingReadCloser) Read(p []byte) (int, error) {
	n, err := c.inner.Read(p)
	if n > 0 {
		c.bytesRead.Add(uint64(n))
	}
	return n, err
}

func (c *countingReadCloser) Close() error {
	return c.inner.Close()
}

type wireCountingResponseWriter struct {
	http.ResponseWriter
	statusCode   int
	bytesWritten uint64
}

func (w *wireCountingResponseWriter) WriteHeader(code int) {
	w.statusCode = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *wireCountingResponseWriter) Write(p []byte) (int, error) {
	if w.statusCode == 0 {
		w.statusCode = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(p)
	if n > 0 {
		w.bytesWritten += uint64(n)
	}
	return n, err
}

func (w *wireCountingResponseWriter) Flush() {
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (w *wireCountingResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func TelemetryMiddleware(
	collector *telemetry.Collector,
	store *api.TelemetryStore,
	next http.Handler,
) http.Handler {
	return TelemetryMiddlewareWithMeter(collector, store, nil, next)
}

// TelemetryMiddlewareWithMeter wraps HTTP/Layer-4 gateway traffic with latency tracking
// and lock-free CAS volumetric byte & loop consumption metering.
func TelemetryMiddlewareWithMeter(
	collector *telemetry.Collector,
	store *api.TelemetryStore,
	meter *billing.Meter,
	next http.Handler,
) http.Handler {
	return http.HandlerFunc(func(
		w http.ResponseWriter,
		r *http.Request,
	) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		w.Header().Set(
			"Access-Control-Allow-Headers",
			"Content-Type, Authorization, Accept, Stripe-Signature, X-FaultPlane-Tenant-ID, X-FaultPlane-Session-ID",
		)

		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusOK)
			return
		}

		start := time.Now()
		meteredWorkload := meter != nil && !isTelemetryRead(r.URL.Path) && !isBillingRoute(r.URL.Path)
		reservesLoopQuota := meteredWorkload && (strings.HasPrefix(r.URL.Path, "/v1/") || r.URL.Path == "/api/recover")

		reqState := &meterRequestState{
			tenantID: "default-workspace",
		}
		if reservesLoopQuota {
			if allowed, _, _ := meter.ReserveTraffic(1); !allowed {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"error":"enterprise usage quota exceeded under hard-cap enforcement"}`))
				return
			}
			reqState.reservedLoops = 1
			defer func() {
				if unused := reqState.consumeRemainingReservation(); unused > 0 {
					meter.ReleaseReservedTraffic(unused)
				}
			}()
		}

		reqForNext := r.WithContext(withMeterRequestState(r.Context(), reqState))
		var bodyCounter *countingReadCloser
		if meteredWorkload && r.Body != nil && r.ContentLength < 0 {
			bodyCounter = &countingReadCloser{inner: r.Body}
			reqForNext.Body = bodyCounter
		}

		if r.URL.Path != "/api/demo/telemetry" {
			collector.RecordSessionActivity(r.Header.Get("X-FaultPlane-Session-ID"))
		}
		if !isTelemetryRead(r.URL.Path) && r.Header.Get("X-FaultPlane-Session-ID") == "" {
			collector.BeginRequestSession()
			defer collector.EndRequestSession()
		}
		collector.RecordRequest()

		if store != nil {
			store.Add(api.TelemetryEvent{
				Type:      "request",
				Timestamp: time.Now().UTC(),
				Metadata: map[string]string{
					"method": r.Method,
					"path":   r.URL.Path,
				},
			})
		}

		cw := &wireCountingResponseWriter{ResponseWriter: w}
		next.ServeHTTP(cw, reqForNext)

		if meteredWorkload {
			var ingressBytes uint64
			if r.ContentLength > 0 {
				ingressBytes = uint64(r.ContentLength)
			} else if bodyCounter != nil {
				ingressBytes = bodyCounter.bytesRead.Load()
			}
			var maskedLoops uint64
			if r.URL.Path == "/api/recover" && cw.statusCode >= http.StatusOK && cw.statusCode < http.StatusMultipleChoices {
				maskedLoops = 1
				reqState.addCommittedMasked(1)
			}
			var toolHops uint64
			if r.URL.Path == "/api/checkpoint" || r.URL.Path == "/api/recover" || r.URL.Path == "/api/workflows" {
				toolHops = 1
			}
			meter.CommitReservedTenantTraffic(
				reqState.getTenantID(),
				ingressBytes,
				cw.bytesWritten,
				1,
				toolHops,
				maskedLoops,
				toolHops,
			)
			if unused := reqState.consumeRemainingReservation(); unused > 0 {
				meter.ReleaseReservedTraffic(unused)
			}
		}

		collector.RecordRequestLatency(time.Since(start))

		if store != nil {
			store.Add(api.TelemetryEvent{
				Type:      "request_complete",
				Timestamp: time.Now().UTC(),
				Value:     float64(time.Since(start).Microseconds()) / 1000,
				Metadata: map[string]string{
					"method": r.Method,
					"path":   r.URL.Path,
				},
			})
		}
	})
}

func isBillingRoute(path string) bool {
	return path == "/api/billing" ||
		strings.HasPrefix(path, "/api/billing/") ||
		strings.HasPrefix(path, "/api/onboarding/")
}

func isTelemetryRead(path string) bool {
	switch {
	case path == "/health",
		path == "/metrics",
		path == "/api/metrics",
		path == "/api/logs",
		path == "/api/telemetry",
		path == "/api/network/events",
		path == "/api/v1/metrics/prometheus",
		path == "/api/hardware/status",
		path == "/api/demo/telemetry",
		path == "/api/finops",
		strings.HasPrefix(path, "/api/memory/matrix"),
		strings.HasPrefix(path, "/api/workers"):
		return true
	default:
		return false
	}
}
