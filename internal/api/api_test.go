package api

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	runtimepkg "github.com/xiaoqianran/mygpt-cf-tunnel-runtime/internal/runtime"
)

func newTestServer() *httptest.Server {
	cfg := runtimepkg.DefaultConfig()
	cfg.ForegroundWait = 500 * time.Millisecond
	cfg.ObserveWait = 2 * time.Second
	cfg.ExecutionLimit = time.Second
	return newTestServerWithConfig(cfg)
}

func newTestServerWithConfig(cfg runtimepkg.Config) *httptest.Server {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return httptest.NewServer(New(runtimepkg.New(cfg), "test-token", logger).Handler())
}

func TestExecuteRequiresAuthentication(t *testing.T) {
	ts := newTestServer()
	defer ts.Close()

	resp, err := http.Post(ts.URL+"/v1/execute", "application/json", bytes.NewBufferString(`{"command":"true"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusUnauthorized)
	}
}

func TestExecuteAPI(t *testing.T) {
	ts := newTestServer()
	defer ts.Close()

	req, err := http.NewRequest(http.MethodPost, ts.URL+"/v1/execute", bytes.NewBufferString(`{"command":"printf api"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer test-token")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	var got taskResponse
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || got.State != "completed" || got.Output != "api" {
		t.Fatalf("status=%d response=%+v", resp.StatusCode, got)
	}
}

func TestExecuteThenObserveLongCommand(t *testing.T) {
	cfg := runtimepkg.DefaultConfig()
	cfg.ForegroundWait = 20 * time.Millisecond
	cfg.ObserveWait = 2 * time.Second
	ts := newTestServerWithConfig(cfg)
	defer ts.Close()

	call := func(path, body string) taskResponse {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, ts.URL+path, bytes.NewBufferString(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer test-token")
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d", resp.StatusCode)
		}
		var got taskResponse
		if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}

	marker := t.TempDir() + "/release"
	command := `while [ ! -e "` + marker + `" ]; do sleep 0.01; done; printf done`
	payload, err := json.Marshal(executeRequest{Command: command})
	if err != nil {
		t.Fatal(err)
	}

	got := call("/v1/execute", string(payload))
	if got.State != "running" || got.TaskID == "" {
		t.Fatalf("execute response = %+v", got)
	}
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	got = call("/v1/observe", `{"task_id":"`+got.TaskID+`"}`)
	if got.State != "completed" || got.Output != "done" || got.TaskID != "" {
		t.Fatalf("observe response = %+v", got)
	}
}

func TestOpenAPIUsesForwardedOrigin(t *testing.T) {
	ts := newTestServer()
	defer ts.Close()

	req, err := http.NewRequest(http.MethodGet, ts.URL+"/openapi.json", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = "runtime.example.com"
	req.Header.Set("X-Forwarded-Proto", "https")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(body, []byte(`"url": "https://runtime.example.com"`)) {
		t.Fatalf("unexpected OpenAPI server: %s", body)
	}
}
