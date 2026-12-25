package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
)

const serviceName = "iranstock-watcher-go"

type Server struct {
	mux *http.ServeMux
}

type response struct {
	Service   string `json:"service"`
	Status    string `json:"status"`
	Transport string `json:"transport,omitempty"`
	Message   string `json:"message,omitempty"`
}

func New() *Server {
	s := &Server{mux: http.NewServeMux()}

	s.mux.HandleFunc("GET /", s.root)
	s.mux.HandleFunc("GET /healthz", s.health)
	s.mux.HandleFunc("GET /readyz", s.ready)
	s.mux.HandleFunc("GET /api/v1/info", s.info)

	return s
}

func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// WebSocket is an HTTP Upgrade mechanism, but it is explicitly outside
		// this project's transport policy.
		if strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), "websocket") {
			writeJSON(w, http.StatusUpgradeRequired, response{
				Service: serviceName,
				Status:  "rejected",
				Message: "WebSocket is not supported; use HTTP.",
			})
			return
		}

		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		s.mux.ServeHTTP(w, r)
	})
}

func (s *Server) root(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, response{
		Service:   serviceName,
		Status:    "running",
		Transport: "HTTP",
		Message:   "Go service is running.",
	})
}

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, response{
		Service: serviceName,
		Status:  "ok",
	})
}

func (s *Server) ready(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, response{
		Service: serviceName,
		Status:  "ready",
	})
}

func (s *Server) info(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, response{
		Service:   serviceName,
		Status:    "ok",
		Transport: "HTTP",
		Message:   "WebSocket and non-HTTP transports are disabled.",
	})
}

func writeJSON(w http.ResponseWriter, status int, value response) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
