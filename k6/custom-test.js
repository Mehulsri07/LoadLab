import http from "k6/http";
import { check, sleep } from "k6";

// The test behind the dashboard's sliders; every setting comes from -e flags.
// k6 run -e ROUTES=cpu,memory -e USERS=50 -e SECONDS=120 -e RAMP=60 -e PAUSE=1 k6/custom-test.js
const BASE_URL = __ENV.BASE_URL || "http://localhost";
const ROUTES = (__ENV.ROUTES || "health").split(",");
const USERS = Number(__ENV.USERS || 10);
const SECONDS = Number(__ENV.SECONDS || 60);
const RAMP = Math.min(Number(__ENV.RAMP || 0), SECONDS); // part of SECONDS spent building up; 0 starts everyone at once
const PAUSE = Number(__ENV.PAUSE || 0);

export const options = {
  scenarios: {
    custom: {
      executor: "ramping-vus",
      startVUs: RAMP ? 1 : USERS,
      stages: [
        { duration: `${RAMP}s`, target: USERS },
        { duration: `${SECONDS - RAMP}s`, target: USERS },
      ].filter((s) => s.duration !== "0s"),
    },
  },
};

export default function () {
  const route = ROUTES[Math.floor(Math.random() * ROUTES.length)];
  const res = http.get(`${BASE_URL}/api/${route}`, { timeout: "35s" });

  check(res, { "status is 200": (r) => r.status === 200 });

  if (PAUSE) sleep(PAUSE);
}
