// SPDX-License-Identifier: Apache-2.0

package api

import (
	"encoding/json"
	"net/http"
)

const DefaultErrorHelpURL = "https://github.com/FaultPlane/FaultPlane#troubleshooting"

// StructuredError represents a standardized, machine-readable JSON error response.
type StructuredError struct {
	Error     string `json:"error,omitempty"`
	ErrorCode string `json:"error_code"`
	Message   string `json:"message"`
	Reason    string `json:"reason"`
	HelpURL   string `json:"help_url,omitempty"`
}

// WriteStructuredError writes a standardized JSON error payload while preserving
// backward-compatible HTTP status codes and the legacy "error" field.
func WriteStructuredError(
	w http.ResponseWriter,
	status int,
	code string,
	message string,
	reason string,
) {
	payload := StructuredError{
		Error:     message,
		ErrorCode: code,
		Message:   message,
		Reason:    reason,
		HelpURL:   DefaultErrorHelpURL,
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		http.Error(w, message, status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(encoded)
}
