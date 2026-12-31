package gateway

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/devloperdevesh/FaultPlane/internal/api"
	"github.com/devloperdevesh/FaultPlane/internal/telemetry"
)

func TestTelemetryMiddlewareTracksInFlightSessions(t *testing.T) {
	registry := telemetry.NewRegistry()
	collector := telemetry.NewCollector(registry)
	entered := make(chan struct{})
	release := make(chan struct{})
	handler := TelemetryMiddleware(collector, nil, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(entered)
		<-release
		w.WriteHeader(http.StatusOK)
	}))

	done := make(chan struct{})
	go func() {
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/workflows", nil))
		close(done)
	}()

	<-entered
	if got := registry.Snapshot().ActiveSessions; got != 1 {
		t.Fatalf("active sessions during request = %d, want 1", got)
	}

	close(release)
	<-done
	if got := registry.Snapshot().ActiveSessions; got != 0 {
		t.Fatalf("active sessions after request = %d, want 0", got)
	}
}

func TestTelemetryMiddlewarePopulatesComponentAndOperationAttributes(t *testing.T) {
	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"id":"backup-ok"}`)
	}))
	defer backup.Close()

	t.Setenv("OLLAMA_BASE_URL", "http://127.0.0.1:1/v1")
	t.Setenv("UPSTREAM_BASE_URL", "")
	t.Setenv("BACKUP_UPSTREAM_URL", backup.URL+"/v1")

	registry := telemetry.NewRegistry()
	collector := telemetry.NewCollector(registry)
	store := api.NewTelemetryStore()
	proxy := newChatCompletionsProxy()
	handler := TelemetryMiddleware(collector, store, proxy)

	req := httptest.NewRequest(
		http.MethodPost,
		"/v1/chat/completions",
		strings.NewReader(`{"model":"llama3.2","stream":true}`),
	)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 after failover, got %d", rec.Code)
	}

	events := store.Snapshot()
	if len(events) < 2 {
		t.Fatalf("expected at least 2 telemetry events, got %d", len(events))
	}
	var sawComplete bool
	for _, ev := range events {
		if ev.Metadata["component_name"] == "" || ev.Metadata["operation_name"] == "" {
			t.Fatalf("expected component_name and operation_name on event %+v", ev)
		}
		if ev.Type == "request_complete" {
			sawComplete = true
			if ev.Metadata["operation_name"] != "failover.backup_switch" {
				t.Fatalf("expected operation_name=failover.backup_switch, got %q", ev.Metadata["operation_name"])
			}
		}
	}
	if !sawComplete {
		t.Fatalf("expected request_complete telemetry event")
	}
}
