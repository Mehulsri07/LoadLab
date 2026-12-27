import http from "k6/http";
import { check, sleep } from "k6";

// Fixed VUs per run (set with --vus/--duration) so each step gives one clean p95.
const URL = `${__ENV.BASE_URL || "http://localhost"}/api/${__ENV.ROUTE || "cpu"}`;

export default function () {
  const res = http.get(URL, { timeout: "35s" });
  check(res, { "status is 200": (r) => r.status === 200 });
  sleep(1);
}
