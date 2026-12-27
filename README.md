# LoadLab

**A Dockerized system built to fail on purpose.** LoadLab pairs an intentionally expensive Go backend with a full observability stack, so you can push it over with k6 and watch exactly how, and where, it degrades.

Understanding how systems break is the best way to make them resilient. This project is a sandbox for practising SRE fundamentals: load testing, telemetry, bottleneck hunting and capacity limits, on real cloud infrastructure rather than `localhost`.

## Architecture

```mermaid
flowchart LR
    K6["k6 load generator"]
    U(["You"])

    subgraph EC2["AWS EC2 (Docker Compose)"]
        N["Nginx<br/>reverse proxy :80"]
        B["Go backend<br/>1 CPU, 512 MiB"]
        NE["Node Exporter<br/>host metrics"]
        P["Prometheus"]
        G["Grafana"]
    end

    K6 -->|"/api/*"| N
    U -->|"/ , /grafana/ , /prometheus/"| N
    N --> B
    N --> G
    N --> P
    P -->|"scrape"| B
    P -->|"scrape"| NE
    G -->|"PromQL"| P
```

Nginx is the only container with a published port. It serves the dashboard page at `/`, proxies `/api/*` to the backend, and proxies Grafana and Prometheus under `/grafana/` and `/prometheus/`. Prometheus scrapes the backend and the host every 5 seconds.

## What breaking looks like

![Grafana during a stepped load test: latency stays flat, then jumps to the 5-second timeout as the backend reaches one full CPU core](docs/img/grafana-breaking-point.png)

One minute each at 10, 20, 30, 40 and 50 requests a second against `/api/work`, on the full Docker Compose stack. Latency stays flat until the backend runs out of CPU. Then requests pile up, hit the 5-second deadline and come back as 504s. Memory never gets near its limit.

| Requests a second | p95, backend on its own | p95, full stack |
|---|---|---|
| 10 | 65 ms | 68 ms |
| 20 | 67 ms | 66 ms |
| 30 | 59 ms | 59 ms |
| 40 | 57 ms | **21.8 s** |
| 50 | **14.8 s** | **17.2 s** |

Both runs were on the same laptop, one after the other, with p95 measured by k6. On its own the backend holds 40 requests a second, the same as the saved result in [`results/capacity.json`](results/capacity.json). With Nginx, Prometheus and Grafana running alongside, it gave way one step earlier. A full-stack run the day before broke at 30, and what else the laptop was doing then wasn't recorded. The limit moves with conditions, so measure it where the service will run.

<details>
<summary>Prometheus targets</summary>

![Prometheus targets page with the backend and Node Exporter both up](docs/img/prometheus-targets.png)

</details>

## Key features

- **Intentionally expensive endpoints:** a Go backend, instrumented with the Prometheus Go client, with routes designed to burn CPU, memory and time.
- **Hard resource limits:** every container has a CPU and memory cap, so the backend saturates at a known point and the monitoring stack survives when it does.
- **Dashboard as code:** Grafana's data source and the LoadLab dashboard are provisioned from files. `docker compose up` gives you the graphs with no clicking.
- **Four k6 scripts:** from a 10-user baseline to a 300-user stress test.
- **Realistic remote testing:** deployed to AWS so load crosses a real network instead of loopback.

## Tech stack

| Layer | Tools |
|---|---|
| App | Go, Nginx |
| Load testing | k6 |
| Observability | Prometheus, Grafana, Node Exporter |
| Packaging | Docker, Docker Compose |
| Cloud | AWS EC2 |

## Run it locally

```bash
git clone https://github.com/Mehulsri07/LoadLab.git
cd LoadLab
docker compose up -d --build
```

| Service | URL |
|---|---|
| Dashboard page | http://localhost |
| Backend API | http://localhost/api/health |
| Grafana (opens on the LoadLab dashboard) | http://localhost/grafana/ |
| Prometheus | http://localhost/prometheus/ |

Grafana allows anonymous read-only access. The default admin login is `admin` / `admin`.

## Desktop app

`desktop/` wraps the stack in a small [Tauri](https://tauri.app) app. On launch it starts Docker Desktop if needed, runs `docker compose up -d --build`, waits for the backend and Grafana to report healthy, then opens the dashboard in its own window. Grafana and Prometheus links open in separate windows.

Building it needs Rust and, on Windows, the MSVC build tools:

```bash
cd desktop
cargo build --release
```

Then run `desktop/target/release/loadlab-desktop.exe`. It finds `docker-compose.yml` by walking up from its own folder; set `LOADLAB_DIR` if you move the executable elsewhere. Closing the window leaves the containers running; stop them with `docker compose down`.

## Backend endpoints

All routes are reached through Nginx under `/api/`.

| Route | What it does | What it stresses |
|---|---|---|
| `GET /api/work` | Burns `WORK_CPU_MS` of CPU, then waits `WORK_DURATION_MS`; cancelled after `WORK_TIMEOUT_MS` | A realistic mixed request; the autoscaling target |
| `GET /api/health` | Returns `{"status":"ok"}` | Nothing; the baseline |
| `GET /api/livez` | Liveness probe | — |
| `GET /api/readyz` | Readiness probe; fails while the server drains on shutdown | — |
| `GET /api/cpu` | Counts primes up to 1,000,000 by trial division | One CPU core per request |
| `GET /api/memory` | Allocates a slice of 1,000,000 structs | Heap and garbage collector |
| `GET /api/slow` | Sleeps for 3 seconds | Open connections and goroutines |
| `GET /api/info` | Go version, uptime, environment | — |
| `GET /api/status` | Probes Prometheus and Grafana from inside the Docker network | — |
| `GET /api/metrics` | Prometheus metrics: request count and latency histogram per route | — |

### Admin port (internal only)

The backend also listens on `:9091` for fault switches. It is not published by Compose and must never be exposed publicly; the same paths on `:3000` return 404.

| Route | What it does |
|---|---|
| `POST /admin/leak?mb_per_min=N` | Starts leaking N MiB of memory per minute |
| `POST /admin/leak/stop` | Stops the leak |

### Configuration

| Env var | Default | Meaning |
|---|---|---|
| `WORK_CPU_MS` | 20 | CPU time burned per `/work` request (0–1000) |
| `WORK_DURATION_MS` | 30 | Wait time per `/work` request (0–10000) |
| `WORK_TIMEOUT_MS` | 5000 | `/work` deadline (100–30000) |
| `FAULT_LATENCY_MS` | 0 | Extra latency per request, except probes, `/health` and `/metrics` (0–10000) |
| `FAULT_ERROR_RATE` | 0 | Fraction of those requests answered with 500 (0–1) |
| `APP_VERSION` | build version | Version reported by `/info` and metrics |
| `SHUTDOWN_DRAIN_S` | 20 | Seconds to drain in-flight requests on SIGTERM (1–25) |
| `STATUS_TARGETS` | Prometheus and Grafana | `name=url,...` probed by `/status` |

Invalid values fall back to the default with a warning; values above the range are clamped.

### Images

The backend image is a static binary on distroless, running as non-root. The `:bad` image is the same code with faults baked in, for testing rollbacks:

```bash
docker build -t loadlab-backend:local --build-arg VERSION=local backend
docker build -t loadlab-backend:bad --build-arg VERSION=bad --build-arg FAULT_LATENCY_MS=300 --build-arg FAULT_ERROR_RATE=0.1 backend
```

## Load tests

On the dashboard page you set the load yourself: which routes to request, how many users (1 to 500), how long to run (10 seconds to 30 minutes), how gradually to build up, and how long each user pauses between requests. Press **Run** and watch the charts below it. A `runner` container starts k6, one test at a time. Nginx only lets the machine hosting the stack use it, so visitors to a public deployment can't start tests; there, the page shows the matching k6 command to copy instead.

To run tests from a terminal:

Scripts target `http://localhost` by default. Pass `-e BASE_URL=...` to aim them elsewhere.

| Script | Load | Target |
|---|---|---|
| `k6/health-test.js` | 10 users for 1 minute | `/api/health` |
| `k6/cpu-test.js` | Ramps to 50 users over 2 minutes | `/api/cpu` |
| `k6/load-test.js` | Ramps to 100 users over 3 minutes | One route, chosen with `-e ROUTE=health\|cpu\|memory\|slow` |
| `k6/custom-test.js` | Whatever you pass: `-e ROUTES=cpu,memory -e USERS=50 -e SECONDS=120 -e RAMP=60 -e PAUSE=1` | The routes you list; the dashboard uses this script |
| `k6/stress-test.js` | Ramps to 300 users over 8 minutes, no pause between requests | Random mix of health, memory, slow and cpu |

```bash
k6 run k6/health-test.js
```

```bash
k6 run -e ROUTE=memory k6/load-test.js
```

Keep Grafana open while a test runs. That's the fun part.

## Resource limits

Limits are set in `docker-compose.yml` and sized so the whole stack fits a 2 GB `t3.small`.

| Service | CPU | Memory |
|---|---|---|
| backend | 1.0 | 512 MiB |
| nginx | 0.5 | 128 MiB |
| prometheus | 0.5 | 384 MiB |
| grafana | 0.5 | 512 MiB |
| node-exporter | 0.25 | 64 MiB |
| runner (k6) | 1.0 | 384 MiB |

The backend is the part meant to break. When it exceeds 512 MiB the kernel kills it, and `restart: unless-stopped` brings it back, so you can watch both the failure and the recovery. Change the backend's numbers to see how the breaking point moves.

## Grafana dashboard

The LoadLab dashboard is defined in `monitoring/grafana/dashboards/loadlab.json` and loaded at startup.

| Panel | Shows |
|---|---|
| Request rate by route | Requests per second reaching the backend |
| Latency percentiles | p50, p95 and p99 across all routes |
| p95 latency by route | Which route is slow |
| Responses by status code | Status codes returned by the backend |
| Backend CPU | Cores in use; flat at 1.0 means saturated |
| Backend memory | Resident memory and Go heap against the 512 MiB limit |
| Goroutines | Roughly the number of in-flight requests |
| Backend up | Drops to 0 while the backend is restarting |
| Host CPU and memory | Whole-machine usage from Node Exporter |

Latency here is measured inside the backend. Time a request spends queueing in Nginx, and the 502/504 responses Nginx returns while the backend is down, only show up in k6's own summary. Comparing the two is part of the exercise.

The dashboard is read-only in the UI. To change it, edit the JSON file and restart Grafana.

## Deploy to AWS EC2

On an Ubuntu EC2 instance with Docker and Docker Compose installed, run the same three commands as above, then point k6 at the instance's public address from your own machine:

```bash
k6 run -e BASE_URL=http://<ec2-public-ip> k6/stress-test.js
```

Run k6 from a different machine than the one under test. On the same box, k6 competes with the backend for CPU and the numbers stop meaning anything.

Only port 80 needs to be open to the internet: the app, Grafana and Prometheus are all served through Nginx, and no other container port is published. Keep SSH (22) restricted to your own IP in the security group. Tell Grafana its public address by putting `PUBLIC_URL=http://<ec2-public-ip>` in a `.env` file next to `docker-compose.yml`; it defaults to `http://localhost`.

A `t3.small` is a good size: a `t3.micro` runs out of CPU credits quickly under the stress test, which muddies the results. Stop the instance when you're done so you're not paying for an idle box.

## What to look for

Run `health-test`, then `load-test` against one route at a time, then `stress-test`, and compare:

- Where does p95 latency start to climb, and does it climb gradually or fall off a cliff?
- Which resource saturates first: CPU, memory, or Nginx connections?
- Once the error rate rises, does the system recover on its own when load drops?
- How far apart are the latency k6 reports and the latency the backend reports?

Handy host-level queries (Node Exporter):

```promql
100 - (avg by (instance) (rate(node_cpu_seconds_total{mode="idle"}[1m])) * 100)
node_memory_MemAvailable_bytes / node_memory_MemTotal_bytes
```

## Tear down

```bash
docker compose down
```

Add `-v` to also delete Grafana's stored data.
