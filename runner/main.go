// LoadLab runner: starts k6 with the load the dashboard asks for, one test at a time.
// Nginx only exposes it to the local machine; see nginx/default.conf.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type config struct {
	Routes  string  `json:"routes"` // comma-separated; each request picks one at random
	Users   int     `json:"users"`
	Seconds int     `json:"seconds"`
	Ramp    int     `json:"ramp"`  // seconds spent building up to Users, out of Seconds
	Pause   float64 `json:"pause"` // seconds each user waits between requests
}

// 500 users is what k6 fits in this container's memory limit; the page's sliders use the same limits
const maxUsers, maxSeconds, maxPause = 500, 1800, 10

// parse is the trust boundary: only known routes and in-range numbers reach the k6 command line.
func parse(q url.Values) (config, error) {
	c := config{Routes: q.Get("routes")}
	seen := map[string]bool{}
	for _, name := range strings.Split(c.Routes, ",") {
		switch name {
		case "health", "cpu", "memory", "slow", "work":
		default:
			return c, errors.New("routes must be some of health, cpu, memory, slow and work")
		}
		if seen[name] {
			return c, errors.New("each route can only be listed once")
		}
		seen[name] = true
	}
	var err error
	if c.Users, err = strconv.Atoi(q.Get("users")); err != nil || c.Users < 1 || c.Users > maxUsers {
		return c, fmt.Errorf("users must be 1 to %d", maxUsers)
	}
	if c.Seconds, err = strconv.Atoi(q.Get("seconds")); err != nil || c.Seconds < 10 || c.Seconds > maxSeconds {
		return c, fmt.Errorf("seconds must be 10 to %d", maxSeconds)
	}
	if c.Ramp, err = strconv.Atoi(q.Get("ramp")); err != nil || c.Ramp < 0 || c.Ramp > c.Seconds {
		return c, errors.New("ramp must be between 0 and the length of the test")
	}
	// Written as "not in range" so that NaN is refused too
	if c.Pause, err = strconv.ParseFloat(q.Get("pause"), 64); err != nil || !(c.Pause >= 0 && c.Pause <= maxPause) {
		return c, fmt.Errorf("pause must be 0 to %d", maxPause)
	}
	return c, nil
}

type result struct {
	config
	Outcome   string  `json:"outcome"` // finished, stopped or error
	Requests  int     `json:"requests"`
	FailedPct float64 `json:"failed_pct"`
	P95Ms     float64 `json:"p95_ms"`
}

type runner struct {
	k6, target, summary string

	mu      sync.Mutex
	cmd     *exec.Cmd // nil when idle
	cfg     config
	started time.Time
	stopped bool
	last    *result
}

func (r *runner) start(c config) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cmd != nil {
		return http.StatusConflict, errors.New("a test is already running")
	}
	os.Remove(r.summary)
	args := []string{"run", "--quiet", "--no-usage-report", "--summary-export", r.summary,
		"-e", "BASE_URL=" + r.target,
		"-e", "ROUTES=" + c.Routes,
		"-e", fmt.Sprintf("USERS=%d", c.Users),
		"-e", fmt.Sprintf("SECONDS=%d", c.Seconds),
		"-e", fmt.Sprintf("RAMP=%d", c.Ramp),
		"-e", fmt.Sprintf("PAUSE=%g", c.Pause),
		"/scripts/custom-test.js"}
	cmd := exec.Command(r.k6, args...)
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return http.StatusInternalServerError, err
	}
	r.cmd, r.cfg, r.started, r.stopped = cmd, c, time.Now(), false
	go r.wait(cmd)
	return http.StatusAccepted, nil
}

func (r *runner) wait(cmd *exec.Cmd) {
	err := cmd.Wait()
	r.mu.Lock()
	defer r.mu.Unlock()

	res := &result{config: r.cfg, Outcome: "error"}
	switch {
	case r.stopped:
		res.Outcome = "stopped"
	case err == nil:
		res.Outcome = "finished"
	}
	var s struct {
		Metrics struct {
			Reqs     struct{ Count float64 } `json:"http_reqs"`
			Failed   struct{ Value float64 } `json:"http_req_failed"`
			Duration struct {
				P95 float64 `json:"p(95)"`
			} `json:"http_req_duration"`
		}
	}
	if b, err := os.ReadFile(r.summary); err == nil && json.Unmarshal(b, &s) == nil {
		res.Requests = int(s.Metrics.Reqs.Count)
		res.FailedPct = s.Metrics.Failed.Value * 100
		res.P95Ms = s.Metrics.Duration.P95
	}
	r.last, r.cmd = res, nil
}

func (r *runner) stop() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cmd == nil {
		return
	}
	// First interrupt lets k6 write its summary; a second one makes it quit at once
	r.stopped = true
	r.cmd.Process.Signal(os.Interrupt)
}

func (r *runner) state(w http.ResponseWriter, code int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := map[string]any{"running": nil, "last": r.last}
	if r.cmd != nil {
		s["running"] = struct {
			config
			Elapsed  int  `json:"elapsed"`
			Stopping bool `json:"stopping"`
		}{r.cfg, int(time.Since(r.started).Seconds()), r.stopped}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(s)
}

func (r *runner) handler() http.Handler {
	// Other websites can't send a custom header cross-origin, so they can't start tests
	guard := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, req *http.Request) {
			if req.Header.Get("X-LoadLab") == "" {
				http.Error(w, "missing X-LoadLab header", http.StatusForbidden)
				return
			}
			h(w, req)
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) { r.state(w, http.StatusOK) })
	mux.HandleFunc("POST /start", guard(func(w http.ResponseWriter, req *http.Request) {
		c, err := parse(req.URL.Query())
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		code, err := r.start(c)
		if err != nil {
			http.Error(w, err.Error(), code)
			return
		}
		r.state(w, code)
	}))
	mux.HandleFunc("POST /stop", guard(func(w http.ResponseWriter, _ *http.Request) {
		r.stop()
		r.state(w, http.StatusOK)
	}))
	return mux
}

func main() {
	r := &runner{k6: "k6", target: "http://nginx", summary: filepath.Join(os.TempDir(), "summary.json")}
	log.Println("LoadLab runner listening on port 4000")
	log.Fatal(http.ListenAndServe(":4000", r.handler()))
}
