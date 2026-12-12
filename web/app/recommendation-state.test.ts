import assert from "node:assert/strict";
import { test } from "node:test";
import { adviceLines, type Recommendation } from "./recommendation-state.ts";

const base: Recommendation = {
  status: "ok",
  reason: "",
  samples_used: 3000,
  samples_excluded: 0,
  span_seconds: 90000,
  note: "",
};

test("not enough data shows the reason and no numbers", () => {
  const lines = adviceLines({ ...base, status: "insufficient_data", reason: "need at least 24 hours" });
  assert.deepEqual(lines, ["Not enough data yet: need at least 24 hours"]);
});

test("a change names both numbers and the observed peak or p95", () => {
  const lines = adviceLines({
    ...base,
    memory: { current_mb: 256, recommended_mb: 160, peak_mb: 100, change: true },
    cpu: { current_millis: 500, recommended_millis: 500, p95_millis: 480, change: false },
  });
  assert.deepEqual(lines, [
    "Memory: 256 MiB -> 160 MiB (peak used 100 MiB)",
    "CPU: keep 500 millicores (p95 used 480)",
  ]);
});

test("no change says the limits fit", () => {
  const lines = adviceLines({ ...base, status: "no_change" });
  assert.deepEqual(lines, ["Current limits fit: within 20% of what was used."]);
});

test("excluded samples are explained, never silently dropped", () => {
  const lines = adviceLines({
    ...base,
    samples_excluded: 40,
    memory: { current_mb: 256, recommended_mb: 256, peak_mb: 200, change: false },
    cpu: { current_millis: 500, recommended_millis: 500, p95_millis: 400, change: false },
  });
  assert.ok(lines.some((l) => l.includes("40 samples taken under other limits were left out")), lines.join("|"));
});
