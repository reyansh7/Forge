"use client";

import { useEffect, useState } from "react";
import { getApplicationRecommendation } from "./api";
import { adviceLines, type Recommendation } from "./recommendation-state";

/** Read-only right-sizing card (increment 7.18). It suggests limits from
measured production usage and never applies them: there is no button here. */
export function RecommendationPanel({ applicationId }: { applicationId: string }) {
  const [rec, setRec] = useState<Recommendation | null>(null);
  const [error, setError] = useState("");

  useEffect(() => {
    let cancelled = false;
    void getApplicationRecommendation(applicationId)
      .then((r) => {
        if (!cancelled) setRec(r);
      })
      .catch((e: unknown) => {
        if (!cancelled) setError(e instanceof Error ? e.message : "Could not load the suggestion");
      });
    return () => {
      cancelled = true;
    };
  }, [applicationId]);

  return (
    <div className="card">
      <h2>Right-sizing</h2>
      {error ? <p className="error">{error}</p> : null}
      {!rec && !error ? <p className="muted">Loading suggestion...</p> : null}
      {rec ? (
        <>
          {adviceLines(rec).map((line) => (
            <p key={line}>{line}</p>
          ))}
          <p className="muted">{rec.note}</p>
        </>
      ) : null}
    </div>
  );
}
