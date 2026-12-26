package gateway

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/devloperdevesh/FaultPlane/internal/config"
)

func TestGatewayGracefulShutdownDrainsActiveStream(t *testing.T) {
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, nil))
	manager := &Manager{logger: logger}

	streamStarted := make(chan struct{})
	releaseStream := make(chan struct{})

	mux := http.NewServeMux()
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		if flusher, ok := w.(http.Flusher); ok {
			_, _ = io.WriteString(w, "data: {\"chunk\":1}\n\n")
			flusher.Flush()
		}
		close(streamStarted)

		<-releaseStream
		if flusher, ok := w.(http.Flusher); ok {
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
			flusher.Flush()
		}
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen on ephemeral port: %v", err)
	}
	addr := ln.Addr().String()

	server := NewServer(mux, config.Config{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	serveErrCh := make(chan error, 1)
	go func() {
		serveErrCh <- manager.serveWithShutdown(ctx, server, func() error {
			return server.Serve(ln)
		})
	}()

	// Start an active streaming request before triggering shutdown.
	respCh := make(chan *http.Response, 1)
	reqErrCh := make(chan error, 1)
	go func() {
		resp, err := http.Get("http://" + addr + "/v1/chat/completions")
		if err != nil {
			reqErrCh <- err
			return
		}
		respCh <- resp
	}()

	select {
	case <-streamStarted:
	case err := <-reqErrCh:
		t.Fatalf("stream request failed before starting: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for active stream to start")
	}

	// Trigger graceful shutdown (simulating SIGINT/SIGTERM context cancellation).
	cancel()

	// New incoming requests must be rejected once shutdown begins.
	deadline := time.Now().Add(2 * time.Second)
	rejected := false
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if err != nil {
			rejected = true
			break
		}
		_ = conn.Close()
		time.Sleep(20 * time.Millisecond)
	}
	if !rejected {
		t.Fatal("expected new connections to be rejected after shutdown started")
	}

	// Release the active stream and verify it drains cleanly within the 5s timeout.
	close(releaseStream)

	select {
	case resp := <-respCh:
		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			t.Fatalf("failed reading drained stream body: %v", err)
		}
		if !strings.Contains(string(body), "data: [DONE]") {
			t.Fatalf("expected active stream to drain completely, got %q", string(body))
		}
	case err := <-reqErrCh:
		t.Fatalf("active stream failed during graceful shutdown: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for active stream to drain")
	}

	select {
	case err := <-serveErrCh:
		if err != nil {
			t.Fatalf("expected nil shutdown error, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for gateway server to stop")
	}

	logs := logBuf.String()
	if !strings.Contains(logs, "gateway shutdown initiated") {
		t.Errorf("expected shutdown initiated log, got %q", logs)
	}
	if !strings.Contains(logs, "gateway shutdown completed cleanly") {
		t.Errorf("expected clean shutdown log, got %q", logs)
	}
}
