package main

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The test binary stands in for k6: it writes a summary and waits to be interrupted.
func TestMain(m *testing.M) {
	if out := os.Getenv("FAKE_K6_SUMMARY"); out != "" {
		os.WriteFile(out, []byte(`{"metrics":{"http_reqs":{"count":10},"http_req_failed":{"value":0.5},"http_req_duration":{"p(95)":42}}}`), 0o600)
		time.Sleep(time.Minute)
		return
	}
	os.Exit(m.Run())
}

func TestRunner(t *testing.T) {
	summary := filepath.Join(t.TempDir(), "s.json")
	t.Setenv("FAKE_K6_SUMMARY", summary)
	r := &runner{k6: os.Args[0], summary: summary}
	h := r.handler()
	post := func(path, header string) int {
		req := httptest.NewRequest("POST", path, nil)
		req.Header.Set("X-LoadLab", header)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code
	}
	const good = "routes=cpu,slow&users=5&seconds=60&ramp=10&pause=0.5"
	for _, c := range []struct {
		path, header string
		want         int
	}{
		{"/start?" + good, "", 403},
		{"/start", "1", 400},
		{"/start?routes=cpu,nope&users=5&seconds=60&ramp=0&pause=0", "1", 400},
		{"/start?routes=cpu,cpu&users=5&seconds=60&ramp=0&pause=0", "1", 400},
		{"/start?routes=cpu&users=501&seconds=60&ramp=0&pause=0", "1", 400},
		{"/start?routes=cpu&users=5&seconds=1801&ramp=0&pause=0", "1", 400},
		{"/start?routes=cpu&users=5&seconds=60&ramp=61&pause=0", "1", 400},
		{"/start?routes=cpu&users=5&seconds=60&ramp=0&pause=NaN", "1", 400},
		{"/start?" + good, "1", 202},
		{"/start?" + good, "1", 409},
	} {
		if got := post(c.path, c.header); got != c.want {
			t.Fatalf("POST %s header=%q: got %d, want %d", c.path, c.header, got, c.want)
		}
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(summary); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	post("/stop", "1")
	for time.Now().Before(deadline) {
		r.mu.Lock()
		last := r.last
		r.mu.Unlock()
		if last != nil {
			if *last != (result{config{"cpu,slow", 5, 60, 10, 0.5}, "stopped", 10, 50, 42}) {
				t.Fatalf("unexpected result: %+v", *last)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("test did not stop")
}
