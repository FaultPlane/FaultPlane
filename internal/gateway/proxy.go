package gateway

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/devloperdevesh/FaultPlane/internal/auth"
	"github.com/devloperdevesh/FaultPlane/internal/billing"
)

const (
	defaultOllamaBaseURL = "http://localhost:11434/v1"
	chatCompletionsPath  = "/chat/completions"
)

type chatCompletionsProxy struct {
	client     *http.Client
	primaryURL string
	backupURL  string
	meter      *billing.Meter
	verifier   auth.TokenVerifier
}

func newChatCompletionsProxy() http.Handler {
	return newChatCompletionsProxyWithMeterAndVerifier(nil, nil)
}

func newChatCompletionsProxyWithMeterAndVerifier(meter *billing.Meter, verifier auth.TokenVerifier) http.Handler {
	primaryURL := getProxyEnv(
		"OLLAMA_BASE_URL",
		getProxyEnv("UPSTREAM_BASE_URL", defaultOllamaBaseURL),
	)

	backupURL := getProxyEnv("BACKUP_UPSTREAM_URL", "")

	return &chatCompletionsProxy{
		client: &http.Client{
			Transport: &http.Transport{
				ResponseHeaderTimeout: 30 * time.Second,
			},
		},
		primaryURL: strings.TrimRight(primaryURL, "/"),
		backupURL:  strings.TrimRight(backupURL, "/"),
		meter:      meter,
		verifier:   verifier,
	}
}

func getProxyEnv(key, fallback string) string {
	value := os.Getenv(key)
	if value == "" {
		return fallback
	}
	return value
}

func (p *chatCompletionsProxy) ServeHTTP(
	w http.ResponseWriter,
	r *http.Request,
) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "failed to read request body", http.StatusBadRequest)
		return
	}

	failedOver := false

	primaryResponse, err := p.forward(
		r.Context(),
		p.primaryURL,
		body,
		r,
	)

	if err != nil {
		if p.backupURL == "" {
			http.Error(
				w,
				"primary upstream unavailable: "+err.Error(),
				http.StatusBadGateway,
			)
			return
		}

		failedOver = true
		primaryResponse, err = p.forward(
			r.Context(),
			p.backupURL,
			body,
			r,
		)

		if err != nil {
			http.Error(
				w,
				"primary and backup upstream unavailable",
				http.StatusBadGateway,
			)
			return
		}
	}

	if isFailoverStatus(primaryResponse.StatusCode) &&
		p.backupURL != "" {

		if err := primaryResponse.Body.Close(); err != nil {
			log.Printf("failed to close primary response body: %v", err)
		}

		failedOver = true
		log.Printf(
			"gateway failover: upstream=%s status=%d headers=%v",
			p.backupURL,
			primaryResponse.StatusCode,
			redactHeadersForLog(r.Header),
		)
		backupResponse, backupErr := p.forward(
			r.Context(),
			p.backupURL,
			body,
			r,
		)

		if backupErr != nil {
			http.Error(
				w,
				"backup upstream unavailable",
				http.StatusBadGateway,
			)
			return
		}

		primaryResponse = backupResponse
	}

	defer func() {
		if err := primaryResponse.Body.Close(); err != nil {
			log.Printf("failed to close primary response body: %v", err)
		}
	}()

	if p.meter != nil {
		tenantID := p.resolveAuthenticatedTenant(r)
		reqState := meterRequestStateFromContext(r.Context())
		if reqState != nil {
			reqState.setTenantID(tenantID)
		}

		var masked uint64
		if failedOver && primaryResponse.StatusCode >= http.StatusOK && primaryResponse.StatusCode < http.StatusMultipleChoices {
			masked = 1
		}

		if reqState != nil {
			if masked > 0 {
				reqState.addCommittedMasked(masked)
			}
			// Ingress bytes (including chunked uploads) are captured uniformly by TelemetryMiddlewareWithMeter.
			p.meter.CommitReservedTenantTraffic(tenantID, 0, 0, 0, 1, masked, 1)
		} else {
			p.meter.ObserveTenantTraffic(tenantID, 0, 0, 0, 1, masked, 1)
		}
	}

	copyProxyHeaders(w.Header(), primaryResponse.Header)

	w.WriteHeader(primaryResponse.StatusCode)

	if err := streamResponse(w, primaryResponse.Body); err != nil {
		return
	}
}

func (p *chatCompletionsProxy) resolveAuthenticatedTenant(r *http.Request) string {
	if userID, ok := auth.UserIDFromContext(r.Context()); ok {
		if normalized, valid := billing.NormalizeTenantID("user:" + userID); valid {
			return normalized
		}
	}
	if p.verifier != nil && p.verifier.Configured() {
		authValues := r.Header.Values("Authorization")
		if len(authValues) == 1 {
			parts := strings.Fields(authValues[0])
			if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") && parts[1] != "" {
				if userID, err := p.verifier.Verify(r.Context(), parts[1]); err == nil && userID != "" {
					if normalized, valid := billing.NormalizeTenantID("user:" + userID); valid {
						return normalized
					}
				}
			}
		}
	}
	return "default-workspace"
}

func (p *chatCompletionsProxy) forward(
	ctx context.Context,
	baseURL string,
	body []byte,
	incoming *http.Request,
) (*http.Response, error) {
	targetURL, err := buildUpstreamURL(baseURL)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		targetURL,
		bytes.NewReader(body),
	)
	if err != nil {
		return nil, err
	}

	contentType := incoming.Header.Get("Content-Type")
	if contentType == "" {
		contentType = "application/json"
	}
	req.Header.Set("Content-Type", contentType)

	accept := incoming.Header.Get("Accept")
	if accept == "" {
		accept = "text/event-stream"
	}
	req.Header.Set("Accept", accept)

	for _, key := range forwardedControlHeaders {
		for _, val := range incoming.Header.Values(key) {
			if val != "" {
				req.Header.Add(key, val)
			}
		}
	}
	for key, vals := range incoming.Header {
		if strings.HasPrefix(strings.ToLower(key), "x-ratelimit-") {
			for _, val := range vals {
				if val != "" {
					req.Header.Add(key, val)
				}
			}
		}
	}

	return p.client.Do(req)
}

var forwardedControlHeaders = []string{
	"Authorization",
	"X-API-Key",
	"Idempotency-Key",
	"X-Request-ID",
	"X-Correlation-ID",
	"X-FaultPlane-Tenant-ID",
	"X-FaultPlane-Session-ID",
	"OpenAI-Organization",
	"OpenAI-Project",
}

func redactHeadersForLog(headers http.Header) map[string]string {
	out := make(map[string]string, len(headers))
	for key, vals := range headers {
		if len(vals) == 0 {
			continue
		}
		lower := strings.ToLower(key)
		if lower == "authorization" || lower == "x-api-key" || lower == "proxy-authorization" || lower == "cookie" {
			out[key] = "[REDACTED]"
			continue
		}
		out[key] = strings.Join(vals, ",")
	}
	return out
}

func buildUpstreamURL(baseURL string) (string, error) {
	parsed, err := url.Parse(baseURL)
	if err != nil {
		return "", err
	}

	if parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("invalid upstream URL: %s", baseURL)
	}

	parsed.Path = strings.TrimRight(parsed.Path, "/") +
		chatCompletionsPath

	return parsed.String(), nil
}

func isFailoverStatus(status int) bool {
	return status == http.StatusBadGateway ||
		status == http.StatusServiceUnavailable
}

func copyProxyHeaders(
	destination http.Header,
	source http.Header,
) {
	for _, key := range []string{
		"Content-Type",
		"Cache-Control",
		"X-Accel-Buffering",
	} {
		if value := source.Get(key); value != "" {
			destination.Set(key, value)
		}
	}
}

func streamResponse(
	w http.ResponseWriter,
	body io.Reader,
) error {
	flusher, ok := w.(http.Flusher)
	if !ok {
		return fmt.Errorf("response writer does not support streaming")
	}

	buffer := make([]byte, 32*1024)

	for {
		n, readErr := body.Read(buffer)

		if n > 0 {
			if _, writeErr := w.Write(buffer[:n]); writeErr != nil {
				return writeErr
			}

			flusher.Flush()
		}

		if readErr == io.EOF {
			return nil
		}

		if readErr != nil {
			return readErr
		}
	}
}
