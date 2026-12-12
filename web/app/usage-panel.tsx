"use client";

import { useEffect, useState } from "react";
import { getApplicationUsage, type UsageSeries } from "./api";
import {
  USAGE_EMPTY_NOTE,
  USAGE_WINDOWS,
  formatBytes,
  formatCores,
  isUsageWindow,
  memoryShare,
  usageView,
  type UsageWindow,
} from "./usage-state";

/** Read-only container usage card (increment 7.17).

Shows what the application's containers actually used, from samples the
worker took with docker stats. It changes nothing: no limit is edited
here and no recommendation is made (that is a later increment).
 */
export function UsagePanel({ applicationId }: { applicationId: string }) {
  const [span, setSpan] = useState<UsageWindow>("1h");
  const [series, setSeries] = useState<UsageSeries[] | null>(null);
  const [error, setError] = useState("");

  useEffect(() => {
    let cancelled = false;
    setError("");
    setSeries(null); // a new window starts in the loading state, not with the old window's numbers
    void getApplicationUsage(applicationId, span)
      .then((r) => {
        if (!cancelled) setSeries(r.series);
      })
      .catch((e: unknown) => {
        if (!cancelled) setError(e instanceof Error ? e.message : "Could not load usage");
      });
    return () => {
      cancelled = true;
    };
  }, [applicationId, span]);

  const view = usageView(series, error);
  return (
    <div className="card">
      <h2>Resource usage</h2>
      <label>
        Window{" "}
        <select
          value={span}
          onChange={(e) => {
            if (isUsageWindow(e.target.value)) setSpan(e.target.value);
          }}
        >
          {USAGE_WINDOWS.map((w) => (
            <option key={w} value={w}>
              {w}
            </option>
          ))}
        </select>
      </label>
      {view === "loading" ? <p className="muted">Loading usage...</p> : null}
      {view === "error" ? <p className="error">{error}</p> : null}
      {view === "empty" ? <p className="muted">{USAGE_EMPTY_NOTE}</p> : null}
      {view === "data" && series ? (
        <table className="env-table">
          <thead>
            <tr>
              <th>Release</th>
              <th>Samples</th>
              <th>CPU avg / p95 / max</th>
              <th>Memory avg / p95 / max</th>
              <th>Of cap</th>
              <th>Max procs</th>
            </tr>
          </thead>
          <tbody>
            {series.map((s) => {
              const cap = s.points.length ? s.points[s.points.length - 1].mem_limit_bytes : 0;
              const share = memoryShare(s.summary.mem_used_bytes.max, cap);
              return (
                <tr key={s.deployment_id}>
                  <td>{s.deployment_id.slice(0, 8)}</td>
                  <td>{s.summary.samples}</td>
                  <td>
                    {formatCores(s.summary.cpu_millis.avg)} / {formatCores(s.summary.cpu_millis.p95)} /{" "}
                    {formatCores(s.summary.cpu_millis.max)}
                  </td>
                  <td>
                    {formatBytes(s.summary.mem_used_bytes.avg)} / {formatBytes(s.summary.mem_used_bytes.p95)} /{" "}
                    {formatBytes(s.summary.mem_used_bytes.max)}
                  </td>
                  <td>{share === null ? "unknown" : `${share}% of ${formatBytes(cap)}`}</td>
                  <td>{s.summary.pids_max}</td>
                </tr>
              );
            })}
          </tbody>
        </table>
      ) : null}
      <p className="muted">
        Measured by Forge from docker stats every 30 seconds. CPU is in cores: 1.00 is one full core.
      </p>
    </div>
  );
}
