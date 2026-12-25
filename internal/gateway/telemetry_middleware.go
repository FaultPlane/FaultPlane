package gateway

import (
	"net/http"
	"strings"
	"time"

	"github.com/devloperdevesh/FaultPlane/internal/api"
	"github.com/devloperdevesh/FaultPlane/internal/billing"
	"github.com/devloperdevesh/FaultPlane/internal/telemetry"
)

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
		tenantID := strings.TrimSpace(r.Header.Get("X-FaultPlane-Tenant-ID"))
		if tenantID == "" {
			tenantID = "default-workspace"
		}

		meteredWorkload := meter != nil && !isTelemetryRead(r.URL.Path) && !isBillingRoute(r.URL.Path)
		if meteredWorkload && strings.HasPrefix(r.URL.Path, "/v1/") {
			if allowed, _, _ := meter.AllowTraffic(1); !allowed {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"error":"enterprise usage quota exceeded under hard-cap enforcement"}`))
				return
			}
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
		next.ServeHTTP(cw, r)

		if meteredWorkload {
			var ingressBytes uint64
			if r.ContentLength > 0 {
				ingressBytes = uint64(r.ContentLength)
			}
			var maskedLoops uint64
			if r.URL.Path == "/api/recover" && cw.statusCode >= 200 && cw.statusCode < 300 {
				maskedLoops = 1
			}
			var toolHops uint64
			if r.URL.Path == "/api/checkpoint" || r.URL.Path == "/api/recover" || r.URL.Path == "/api/workflows" {
				toolHops = 1
			}
			meter.ObserveTenantTraffic(
				tenantID,
				ingressBytes,
				cw.bytesWritten,
				1,
				toolHops,
				maskedLoops,
				toolHops,
			)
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
	return path == "/api/billing" || strings.HasPrefix(path, "/api/billing/")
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
