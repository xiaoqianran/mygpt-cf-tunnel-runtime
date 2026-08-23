package api

import (
	"bytes"
	"crypto/subtle"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"

	runtimepkg "github.com/xiaoqianran/mygpt-cf-tunnel-runtime/internal/runtime"
)

//go:embed openapi.json
var openAPISpec []byte

type Server struct {
	runtime *runtimepkg.Runtime
	token   string
	logger  *slog.Logger
}

func New(runtime *runtimepkg.Runtime, token string, logger *slog.Logger) *Server {
	return &Server{runtime: runtime, token: token, logger: logger}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", s.health)
	mux.HandleFunc("GET /openapi.json", s.openapi)
	mux.Handle("POST /v1/execute", s.authenticate(http.HandlerFunc(s.execute)))
	mux.Handle("POST /v1/observe", s.authenticate(http.HandlerFunc(s.observe)))
	mux.Handle("DELETE /v1/tasks/{task_id}", s.authenticate(http.HandlerFunc(s.cancelTask)))
	return mux
}

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) openapi(w http.ResponseWriter, r *http.Request) {
	scheme := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto"))
	if scheme != "http" && scheme != "https" {
		if r.TLS != nil {
			scheme = "https"
		} else {
			scheme = "http"
		}
	}
	origin, _ := json.Marshal(scheme + "://" + r.Host)
	spec := bytes.ReplaceAll(openAPISpec, []byte(`"__SERVER_URL__"`), origin)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(spec)
}

type executeRequest struct {
	Command string `json:"command"`
}

type observeRequest struct {
	TaskID string `json:"task_id"`
}

type taskResponse struct {
	TaskID          string `json:"task_id,omitempty"`
	State           string `json:"state"`
	Output          string `json:"output,omitempty"`
	OutputTruncated bool   `json:"output_truncated,omitempty"`
	ExitCode        *int   `json:"exit_code,omitempty"`
	Error           string `json:"error,omitempty"`
}

func (s *Server) execute(w http.ResponseWriter, r *http.Request) {
	var req executeRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(req.Command) == "" {
		writeError(w, http.StatusBadRequest, "command is required")
		return
	}

	snapshot, err := s.runtime.Execute(req.Command)
	if errors.Is(err, runtimepkg.ErrCapacity) {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	if err != nil {
		s.logger.Error("execute command", "error", err)
		writeError(w, http.StatusInternalServerError, "failed to start command")
		return
	}
	writeJSON(w, http.StatusOK, responseFromSnapshot(snapshot))
}

func (s *Server) observe(w http.ResponseWriter, r *http.Request) {
	var req observeRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(req.TaskID) == "" {
		writeError(w, http.StatusBadRequest, "task_id is required")
		return
	}

	snapshot, ok := s.runtime.Observe(req.TaskID)
	if !ok {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}
	writeJSON(w, http.StatusOK, responseFromSnapshot(snapshot))
}

func (s *Server) cancelTask(w http.ResponseWriter, r *http.Request) {
	if !s.runtime.Cancel(r.PathValue("task_id")) {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.token == "" {
			writeError(w, http.StatusServiceUnavailable, "server authentication is not configured")
			return
		}
		const prefix = "Bearer "
		header := r.Header.Get("Authorization")
		if !strings.HasPrefix(header, prefix) || subtle.ConstantTimeCompare([]byte(strings.TrimPrefix(header, prefix)), []byte(s.token)) != 1 {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func responseFromSnapshot(s runtimepkg.Snapshot) taskResponse {
	response := taskResponse{
		State:           string(s.State),
		Output:          s.Output,
		OutputTruncated: s.OutputTruncated,
		ExitCode:        s.ExitCode,
		Error:           s.Error,
	}
	if s.State == runtimepkg.StateRunning {
		response.TaskID = s.TaskID
	}
	return response
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("request body must contain one JSON object")
	}
	return nil
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
