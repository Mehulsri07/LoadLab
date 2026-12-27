"""Step-load LoadLab: one k6 run per VU level, plus backend CPU/RSS/restarts from Prometheus."""
import json, subprocess, sys, time, urllib.parse, urllib.request
from pathlib import Path

HERE = Path(__file__).parent
OUT = HERE / "results"
OUT.mkdir(exist_ok=True)
PROM = "http://localhost/prometheus/api/v1/query"
DUR = 40  # seconds per step


def prom(q):
    url = PROM + "?" + urllib.parse.urlencode({"query": q})
    try:
        r = json.load(urllib.request.urlopen(url, timeout=10))["data"]["result"]
        return float(r[0]["value"][1]) if r else None
    except Exception:
        return None


def restarts():
    out = subprocess.run(["docker", "inspect", "-f", "{{.RestartCount}}", "loadlab-backend-1"],
                         capture_output=True, text=True).stdout.strip()
    return int(out or 0)


def step(route, vus):
    name = f"{route}-{vus}vu"
    r0 = restarts()
    subprocess.run(["k6", "run", "--quiet", "--vus", str(vus), "--duration", f"{DUR}s",
                    "-e", f"ROUTE={route}", "--summary-export", str(OUT / f"{name}.json"),
                    str(HERE / "step.js")], capture_output=True)
    w = f"{DUR - 5}s"
    cpu = prom(f'max_over_time(rate(process_cpu_seconds_total{{job="backend"}}[15s])[{w}:5s])')
    rss = prom(f'max_over_time(process_resident_memory_bytes{{job="backend"}}[{w}])')
    m = json.loads((OUT / f"{name}.json").read_text())["metrics"]
    d = m["http_req_duration"]
    row = dict(route=route, vus=vus, rps=round(m["http_reqs"]["rate"], 2),
               p50=round(d["med"]), p95=round(d["p(95)"]), max=round(d["max"]),
               err=round(m["http_req_failed"]["value"] * 100, 1),
               cpu=None if cpu is None else round(cpu, 2),
               rss_mb=None if rss is None else round(rss / 2**20),
               oom_restarts=restarts() - r0)
    print(json.dumps(row), flush=True)
    time.sleep(10)  # let the backend drain between steps
    return row


if __name__ == "__main__":
    plan = {"health": [10, 50], "cpu": [1, 2, 4, 8, 16, 32], "memory": [1, 2, 4, 8]}
    rows = [step(r, v) for r, vus in plan.items() for v in vus]
    (OUT / "steps.json").write_text(json.dumps(rows, indent=1))
    print("DONE", flush=True)
