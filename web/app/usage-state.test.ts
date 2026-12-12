import assert from "node:assert/strict";
import test from "node:test";
import {
  USAGE_EMPTY_NOTE,
  USAGE_WINDOWS,
  formatBytes,
  formatCores,
  isUsageWindow,
  memoryShare,
  usageView,
} from "./usage-state.ts";

test("cpu is shown in cores from millicores, one core is 1.00", () => {
  assert.equal(formatCores(0), "0.00 cores");
  assert.equal(formatCores(500), "0.50 cores");
  assert.equal(formatCores(1984), "1.98 cores");
});

test("bytes use binary units", () => {
  assert.equal(formatBytes(0), "0 B");
  assert.equal(formatBytes(436 * 1024), "436 KiB");
  assert.equal(formatBytes(64 << 20), "64.0 MiB");
  assert.equal(formatBytes(3 * 1024 ** 3), "3.00 GiB");
});

test("memory share never divides by zero or exceeds what is real", () => {
  assert.equal(memoryShare(64 << 20, 256 << 20), 25);
  assert.equal(memoryShare(1, 0), null);
});

test("windows match the API allow-list and nothing else", () => {
  assert.deepEqual([...USAGE_WINDOWS], ["1h", "24h", "7d"]);
  assert.equal(isUsageWindow("24h"), true);
  assert.equal(isUsageWindow("2h"), false);
});

test("the empty state tells the owner why there may be no data", () => {
  assert.match(USAGE_EMPTY_NOTE, /redeploy/i);
});

test("the card is in exactly one of four states", () => {
  assert.equal(usageView(null, ""), "loading");
  assert.equal(usageView(null, "boom"), "error");
  assert.equal(usageView([], ""), "empty");
  assert.equal(usageView([{}], ""), "data");
  // A failed refresh must not leave old numbers looking current.
  assert.equal(usageView([{}], "boom"), "error");
});
