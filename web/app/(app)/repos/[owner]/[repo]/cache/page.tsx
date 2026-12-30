"use client";

import { useParams } from "next/navigation";
import { AnimatedMeter, NumberTicker } from "@/components/MotionPrimitives";
import { RepoHeader } from "@/components/RepoHeader";
import { useWorkspace } from "@/components/WorkspaceProvider";
import { cacheSentence, findRepo } from "@/lib/format";

export default function RepoCachePage() {
  const params = useParams<{ owner: string; repo: string }>();
  const { dashboard, error, loading, showToast } = useWorkspace();
  if (loading || !dashboard)
    return (
      <div className="page-body">
        <p className="muted">{error || "Loading…"}</p>
      </div>
    );
  const rv = findRepo(dashboard, decodeURIComponent(params.owner), decodeURIComponent(params.repo));
  if (!rv) {
    return (
      <>
        <header className="page-bar">
          <h1>Repository not found</h1>
        </header>
        <div className="page-body">
          <p className="muted">That repository is not in this workspace.</p>
        </div>
      </>
    );
  }
  const used = Number(rv.cache_active_gb || 0);
  const pct = Math.max(0, Math.min(100, Number(rv.cache_usage_pct || 0)));
  return (
    <>
      <RepoHeader dash={dashboard} rv={rv} tab="cache" />
      <div className="page-body">
        <div className="card cache-card">
          <div>
            <span className="cache-figure">
              <NumberTicker value={used} suffix=" GB" decimals={1} />
            </span>
            <span className="cache-of">of 10 GB by default · warning at 8 GB</span>
          </div>
          <AnimatedMeter pct={pct} warn={rv.near_ten_gb_cliff} large showCliff />
          <p className={`cache-copy${rv.near_ten_gb_cliff ? " is-warn" : ""}`}>{cacheSentence(rv)}</p>
        </div>
        <details className="card snippet-card">
          <summary>Runner stats snippet</summary>
          <div className="snippet-inner">
            <p>Add these steps to a workflow if you want CPU and memory readings from the runner.</p>
            <textarea className="snippet-box" readOnly value={dashboard.probe_snippet_yaml || ""} />
            <p>
              <button
                type="button"
                className="btn"
                onClick={() => {
                  void navigator.clipboard.writeText(dashboard.probe_snippet_yaml || "").then(
                    () => showToast("Copied"),
                    () => showToast("Could not copy"),
                  );
                }}
              >
                Copy snippet
              </button>
            </p>
          </div>
        </details>
      </div>
    </>
  );
}
