package gateway

import (
	"context"
	"net"
	"net/http"
	"time"

	"github.com/devloperdevesh/FaultPlane/internal/config"
)

// Server represents the FaultPlane HTTP gateway server.
type Server struct {
	httpServer *http.Server
}

// NewServer creates a production HTTP server using the runtime configuration.
func NewServer(
	handler http.Handler,
	cfg config.Config,
) *Server {
	return &Server{
		httpServer: &http.Server{
			Addr: cfg.Host + ":" + cfg.Port,

			Handler: handler,

			ReadTimeout:  10 * time.Second,
			WriteTimeout: 0,
			IdleTimeout:  60 * time.Second,
		},
	}
}

// Start starts the gateway HTTP server.
func (s *Server) Start() error {
	return s.httpServer.ListenAndServe()
}

// Serve starts the gateway HTTP server on the provided listener.
func (s *Server) Serve(l net.Listener) error {
	return s.httpServer.Serve(l)
}

// Shutdown gracefully stops the server.
func (s *Server) Shutdown(ctx context.Context) error {
	return s.httpServer.Shutdown(ctx)
}
