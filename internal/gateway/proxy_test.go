package gateway

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/devloperdevesh/FaultPlane/internal/telemetry"
)

func TestChatCompletionsProxyStreamsResponse(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/chat/completions" {
				t.Errorf("unexpected path: %s", r.URL.Path)
			}

			if r.Method != http.MethodPost {
				t.Errorf("unexpected method: %s", r.Method)
			}

			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Cache-Control", "no-cache")

			if _, err := fmt.Fprint(w, "data: {\"choices\":[]}\n\n"); err != nil {
				t.Errorf("failed to write SSE response: %v", err)
			}
			if _, err := fmt.Fprint(w, "data: [DONE]\n\n"); err != nil {
				t.Errorf("failed to write SSE completion marker: %v", err)
			}
		},
	))
	defer upstream.Close()

	t.Setenv("OLLAMA_BASE_URL", upstream.URL+"/v1")
	t.Setenv("UPSTREAM_BASE_URL", "")
	t.Setenv("BACKUP_UPSTREAM_URL", "")

	handler := newChatCompletionsProxy()

	request := httptest.NewRequest(
		http.MethodPost,
		"/v1/chat/completions",
		strings.NewReader(`{"model":"llama3.2","stream":true}`),
	)
	request.Header.Set("Content-Type", "application/json")

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s",
			response.Code, response.Body.String())
	}

	if response.Header().Get("Content-Type") != "text/event-stream" {
		t.Fatalf("expected text/event-stream, got %s",
			response.Header().Get("Content-Type"))
	}

	if !strings.Contains(response.Body.String(), "data: [DONE]") {
		t.Fatalf("expected SSE completion marker, got %s",
			response.Body.String())
	}
}

func TestChatCompletionsProxyFailsOverOn503(t *testing.T) {
	primary := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "primary unavailable",
				http.StatusServiceUnavailable)
		},
	))
	defer primary.Close()

	backup := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			if _, err := fmt.Fprint(w, "data: backup response\n\n"); err != nil {
				t.Errorf("failed to write backup SSE response: %v", err)
			}
			if _, err := fmt.Fprint(w, "data: [DONE]\n\n"); err != nil {
				t.Errorf("failed to write backup SSE completion marker: %v", err)
			}
		},
	))
	defer backup.Close()

	t.Setenv("OLLAMA_BASE_URL", primary.URL+"/v1")
	t.Setenv("UPSTREAM_BASE_URL", "")
	t.Setenv("BACKUP_UPSTREAM_URL", backup.URL+"/v1")

	handler := newChatCompletionsProxy()

	request := httptest.NewRequest(
		http.MethodPost,
		"/v1/chat/completions",
		strings.NewReader(`{"model":"llama3.2","stream":true}`),
	)
	request.Header.Set("Content-Type", "application/json")

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("expected backup status 200, got %d: %s",
			response.Code, response.Body.String())
	}

	if !strings.Contains(response.Body.String(), "backup response") {
		t.Fatalf("expected backup response, got %s",
			response.Body.String())
	}
}

func TestChatCompletionsProxyFailsOverWhenPrimaryUnreachable(t *testing.T) {
	backup := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			if _, err := fmt.Fprint(w, "data: backup response\n\n"); err != nil {
				t.Errorf("failed to write backup response: %v", err)
			}
			if _, err := fmt.Fprint(w, "data: [DONE]\n\n"); err != nil {
				t.Errorf("failed to write done event: %v", err)
			}
		},
	))
	defer backup.Close()

	primary := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "primary unavailable",
				http.StatusServiceUnavailable)
		},
	))
	primaryURL := primary.URL
	primary.Close()

	t.Setenv("OLLAMA_BASE_URL", primaryURL+"/v1")
	t.Setenv("UPSTREAM_BASE_URL", "")
	t.Setenv("BACKUP_UPSTREAM_URL", backup.URL+"/v1")

	handler := newChatCompletionsProxy()

	request := httptest.NewRequest(
		http.MethodPost,
		"/v1/chat/completions",
		strings.NewReader(`{"model":"llama3.2","stream":true}`),
	)
	request.Header.Set("Content-Type", "application/json")

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("expected backup status 200, got %d: %s",
			response.Code, response.Body.String())
	}

	if !strings.Contains(response.Body.String(), "backup response") {
		t.Fatalf("expected backup response, got %s",
			response.Body.String())
	}
}

func TestChatCompletionsProxyReturns502WhenBothUpstreamsFail(t *testing.T) {
	primary := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "primary unavailable",
				http.StatusServiceUnavailable)
		},
	))
	defer primary.Close()

	backup := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "backup unavailable",
				http.StatusServiceUnavailable)
		},
	))
	backupURL := backup.URL
	backup.Close()

	t.Setenv("OLLAMA_BASE_URL", primary.URL+"/v1")
	t.Setenv("UPSTREAM_BASE_URL", "")
	t.Setenv("BACKUP_UPSTREAM_URL", backupURL+"/v1")

	handler := newChatCompletionsProxy()

	request := httptest.NewRequest(
		http.MethodPost,
		"/v1/chat/completions",
		strings.NewReader(`{"model":"llama3.2","stream":true}`),
	)
	request.Header.Set("Content-Type", "application/json")

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)

	if response.Code != http.StatusBadGateway {
		t.Fatalf("expected status 502, got %d: %s",
			response.Code, response.Body.String())
	}
}

func TestChatCompletionsProxyRejectsNonPost(t *testing.T) {
	t.Setenv("OLLAMA_BASE_URL", "http://localhost:11434/v1")
	t.Setenv("UPSTREAM_BASE_URL", "")
	t.Setenv("BACKUP_UPSTREAM_URL", "")

	handler := newChatCompletionsProxy()

	request := httptest.NewRequest(
		http.MethodGet,
		"/v1/chat/completions",
		nil,
	)

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)

	if response.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected status 405, got %d",
			response.Code)
	}
}

func TestChatCompletionsProxyRejectsOversizedPayloadWith413(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{"id":"ok"}`)
		},
	))
	defer upstream.Close()

	t.Setenv("OLLAMA_BASE_URL", upstream.URL+"/v1")
	t.Setenv("UPSTREAM_BASE_URL", "")
	t.Setenv("BACKUP_UPSTREAM_URL", "")
	t.Setenv("MAX_STREAM_PAYLOAD_BYTES", "64")

	beforeCount := telemetry.PayloadLimitExceededTotal()
	handler := newChatCompletionsProxy()

	oversized := `{"model":"llama3.2","prompt":"` + strings.Repeat("a", 128) + `"}`
	reqTooLarge := httptest.NewRequest(
		http.MethodPost,
		"/v1/chat/completions",
		strings.NewReader(oversized),
	)
	resTooLarge := httptest.NewRecorder()
	handler.ServeHTTP(resTooLarge, reqTooLarge)

	if resTooLarge.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected status 413, got %d: %s",
			resTooLarge.Code, resTooLarge.Body.String())
	}
	if !strings.Contains(resTooLarge.Body.String(), "payload too large") {
		t.Fatalf("expected 413 JSON error body, got %s", resTooLarge.Body.String())
	}
	if telemetry.PayloadLimitExceededTotal() <= beforeCount {
		t.Fatalf("expected payload limit exceeded counter to increment")
	}

	reqValid := httptest.NewRequest(
		http.MethodPost,
		"/v1/chat/completions",
		strings.NewReader(`{"model":"llama3.2"}`),
	)
	resValid := httptest.NewRecorder()
	handler.ServeHTTP(resValid, reqValid)

	if resValid.Code != http.StatusOK {
		t.Fatalf("expected subsequent valid request to succeed with 200, got %d: %s",
			resValid.Code, resValid.Body.String())
	}
}
