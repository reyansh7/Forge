/** Pure display rules for the container usage panel (increment 7.17).

The API sends raw numbers. These helpers only choose units and words.
CPU is thousandths of ONE core, the same unit as an application's
cpu_millis setting, so 1000 is one full core.
 */

export const USAGE_WINDOWS = ["1h", "24h", "7d"] as const;
export type UsageWindow = (typeof USAGE_WINDOWS)[number];

export function isUsageWindow(v: string): v is UsageWindow {
  return (USAGE_WINDOWS as readonly string[]).includes(v);
}

export const USAGE_EMPTY_NOTE =
  "No samples in this window. Usage is sampled every 30 seconds for containers started by this version of Forge; an application that was deployed earlier is not sampled until you redeploy it.";

export function formatCores(millis: number): string {
  return `${(millis / 1000).toFixed(2)} cores`;
}

export function formatBytes(n: number): string {
  if (n < 1024) return `${n} B`;
  if (n < 1024 ** 2) return `${Math.round(n / 1024)} KiB`;
  if (n < 1024 ** 3) return `${(n / 1024 ** 2).toFixed(1)} MiB`;
  return `${(n / 1024 ** 3).toFixed(2)} GiB`;
}

/** Percent of the memory cap in use, or null when the cap is unknown. */
export function memoryShare(used: number, limit: number): number | null {
  if (limit <= 0) return null;
  return Math.round((used / limit) * 100);
}

export type UsageView = "loading" | "error" | "empty" | "data";

/** Which of the card's four states to show. series is null until the first response. */
export function usageView(series: readonly unknown[] | null, error: string): UsageView {
  if (error) return "error";
  if (series === null) return "loading";
  return series.length === 0 ? "empty" : "data";
}
