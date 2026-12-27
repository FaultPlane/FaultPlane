package gateway

import (
	"fmt"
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

func TestShouldTriggerFailoverConsistency(t *testing.T) {
	cases := []struct {
		name       string
		statusCode int
		bodyEmpty  bool
		want       bool
	}{
		{name: "empty status", statusCode: 0, bodyEmpty: false, want: true},
		{name: "empty 200 body", statusCode: http.StatusOK, bodyEmpty: true, want: true},
		{name: "502 bad gateway", statusCode: http.StatusBadGateway, bodyEmpty: false, want: true},
		{name: "503 unavailable", statusCode: http.StatusServiceUnavailable, bodyEmpty: false, want: true},
		{name: "504 gateway timeout", statusCode: http.StatusGatewayTimeout, bodyEmpty: false, want: true},
		{name: "200 with body", statusCode: http.StatusOK, bodyEmpty: false, want: false},
		{name: "400 bad request with body", statusCode: http.StatusBadRequest, bodyEmpty: false, want: false},
	}

	for _, tc := range cases {
		if got := ShouldTriggerFailover(tc.statusCode, tc.bodyEmpty); got != tc.want {
			t.Fatalf("%s: ShouldTriggerFailover(%d, %v) = %v, want %v",
				tc.name, tc.statusCode, tc.bodyEmpty, got, tc.want)
		}
	}
}

func TestChatCompletionsProxyFailsOverOnEmpty200And504(t *testing.T) {
	var primaryMode string
	primary := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			if primaryMode == "504" {
				w.WriteHeader(http.StatusGatewayTimeout)
				return
			}
			w.WriteHeader(http.StatusOK)
		},
	))
	defer primary.Close()

	backup := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{"id":"from-backup"}`)
		},
	))
	defer backup.Close()

	t.Setenv("OLLAMA_BASE_URL", primary.URL+"/v1")
	t.Setenv("UPSTREAM_BASE_URL", "")
	t.Setenv("BACKUP_UPSTREAM_URL", backup.URL+"/v1")

	handler := newChatCompletionsProxy()

	for _, mode := range []string{"empty200", "504"} {
		primaryMode = mode
		req := httptest.NewRequest(
			http.MethodPost,
			"/v1/chat/completions",
			strings.NewReader(`{"model":"llama3.2"}`),
		)
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)

		if res.Code != http.StatusOK {
			t.Fatalf("mode %s: expected failover 200, got %d: %s", mode, res.Code, res.Body.String())
		}
		if !strings.Contains(res.Body.String(), "from-backup") {
			t.Fatalf("mode %s: expected backup body, got %s", mode, res.Body.String())
		}
	}
}
