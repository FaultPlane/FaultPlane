// SPDX-License-Identifier: Apache-2.0

package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestWriteStructuredError(t *testing.T) {
	cases := []struct {
		status int
		code   string
		msg    string
		reason string
	}{
		{http.StatusBadRequest, "ERR_INVALID_PAYLOAD", "invalid meter event payload", "MALFORMED_JSON"},
		{http.StatusUnauthorized, "ERR_UNAUTHORIZED", "invalid signature", "INVALID_SIGNATURE"},
		{http.StatusForbidden, "ERR_TENANT_MISMATCH", "tenant_id does not match authenticated user", "TENANT_FORBIDDEN"},
		{http.StatusTooManyRequests, "ERR_QUOTA_EXCEEDED", "enterprise usage quota exceeded", "HARD_CAP_REACHED"},
		{http.StatusBadGateway, "ERR_UPSTREAM_UNAVAILABLE", "primary upstream unavailable", "UPSTREAM_CONNECT_FAILED"},
		{http.StatusServiceUnavailable, "ERR_SERVICE_UNAVAILABLE", "billing meter unavailable", "METER_UNAVAILABLE"},
	}

	for _, tc := range cases {
		rec := httptest.NewRecorder()
		WriteStructuredError(rec, tc.status, tc.code, tc.msg, tc.reason)

		if rec.Code != tc.status {
			t.Fatalf("status = %d, want %d", rec.Code, tc.status)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
			t.Fatalf("Content-Type = %q, want application/json", ct)
		}

		var got StructuredError
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("failed to decode JSON: %v", err)
		}
		if got.ErrorCode != tc.code || got.Message != tc.msg || got.Reason != tc.reason || got.Error != tc.msg {
			t.Fatalf("unexpected payload: %+v", got)
		}
		if got.HelpURL == "" {
			t.Fatalf("expected non-empty help_url")
		}
	}
}
