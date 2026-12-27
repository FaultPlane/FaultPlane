package gateway

import (
	"bytes"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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

func TestChatCompletionsProxyPreservesAndRedactsHeadersOnFailover(t *testing.T) {
	var backupHeaders http.Header
	primary := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "primary unavailable", http.StatusServiceUnavailable)
		},
	))
	defer primary.Close()

	backup := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			backupHeaders = r.Header.Clone()
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "data: ok\n\n")
		},
	))
	defer backup.Close()

	t.Setenv("OLLAMA_BASE_URL", primary.URL+"/v1")
	t.Setenv("UPSTREAM_BASE_URL", "")
	t.Setenv("BACKUP_UPSTREAM_URL", backup.URL+"/v1")

	var logBuf bytes.Buffer
	prevOut := log.Writer()
	log.SetOutput(&logBuf)
	defer log.SetOutput(prevOut)

	handler := newChatCompletionsProxy()
	request := httptest.NewRequest(
		http.MethodPost,
		"/v1/chat/completions",
		strings.NewReader(`{"model":"llama3.2","stream":true}`),
	)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer sk-secret-live-key")
	request.Header.Set("X-API-Key", "secret-api-key-123")
	request.Header.Set("Idempotency-Key", "idem-42")
	request.Header.Set("X-Request-ID", "req-99")
	request.Header.Set("X-RateLimit-Limit", "100")

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", response.Code)
	}
	for key, want := range map[string]string{
		"Authorization":     "Bearer sk-secret-live-key",
		"X-API-Key":         "secret-api-key-123",
		"Idempotency-Key":   "idem-42",
		"X-Request-ID":      "req-99",
		"X-RateLimit-Limit": "100",
	} {
		if got := backupHeaders.Get(key); got != want {
			t.Fatalf("backup header %s = %q, want %q", key, got, want)
		}
	}

	logged := logBuf.String()
	if !strings.Contains(logged, "[REDACTED]") {
		t.Fatalf("expected redacted auth header in log, got %s", logged)
	}
	if strings.Contains(logged, "sk-secret-live-key") || strings.Contains(logged, "secret-api-key-123") {
		t.Fatalf("sensitive credential leaked in failover log: %s", logged)
	}
	if !strings.Contains(logged, "idem-42") || !strings.Contains(logged, "req-99") {
		t.Fatalf("expected idempotency/request id in log, got %s", logged)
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
