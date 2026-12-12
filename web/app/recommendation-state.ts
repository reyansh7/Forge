// Wording for the right-sizing card (7.18). Pure, so it can be tested
// without a browser. Nothing here changes a limit.

export type Recommendation = {
  status: "ok" | "no_change" | "insufficient_data";
  reason: string;
  samples_used: number;
  samples_excluded: number;
  span_seconds: number;
  note: string;
  memory?: { current_mb: number; recommended_mb: number; peak_mb: number; change: boolean };
  cpu?: { current_millis: number; recommended_millis: number; p95_millis: number; change: boolean };
};

export function adviceLines(r: Recommendation): string[] {
  if (r.status === "insufficient_data") return [`Not enough data yet: ${r.reason}`];
  if (r.status === "no_change") return ["Current limits fit: within 20% of what was used."];
  const lines: string[] = [];
  if (r.memory) {
    lines.push(
      r.memory.change
        ? `Memory: ${r.memory.current_mb} MiB -> ${r.memory.recommended_mb} MiB (peak used ${r.memory.peak_mb} MiB)`
        : `Memory: keep ${r.memory.current_mb} MiB (peak used ${r.memory.peak_mb} MiB)`,
    );
  }
  if (r.cpu) {
    lines.push(
      r.cpu.change
        ? `CPU: ${r.cpu.current_millis} -> ${r.cpu.recommended_millis} millicores (p95 used ${r.cpu.p95_millis})`
        : `CPU: keep ${r.cpu.current_millis} millicores (p95 used ${r.cpu.p95_millis})`,
    );
  }
  if (r.samples_excluded > 0) {
    lines.push(`${r.samples_excluded} samples taken under other limits were left out.`);
  }
  return lines;
}
