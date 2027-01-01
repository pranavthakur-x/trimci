"use client";

import { useEffect, useState } from "react";
import { ExperimentSchedule } from "./ExperimentSchedule";
import { api } from "@/lib/api";
import type { JobRow } from "./WorkflowEvidence";
import styles from "./WorkflowEvidence.module.css";

type Decision = {
  status: "not_requested" | "sending" | "completed" | "failed";
  reason?: string;
  turns?: number;
  assessment?: string;
  protocol?: { probe: string; endpoint: string; intervention: string; control: string; preserve: string[]; stop: string[] };
  probe?: { hypothesis: string; alternative: string; measurement: string };
  sample?: { index: number; duration_seconds: number; step_test?: { step: number; supporting_runs: number; contradicting_runs: number; unresolved_runs: number } };
};

export function ScanAI({ path, jobs }: { path: string; jobs: JobRow[] }) {
  const [decision, setDecision] = useState<Decision>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  useEffect(() => {
    const controller = new AbortController();
    api<Decision>(path, { signal: controller.signal })
      .then(setDecision)
      .catch(() => {
        if (!controller.signal.aborted) setError("Could not load investigation status.");
      });
    return () => controller.abort();
  }, [path]);

  async function investigate() {
    setBusy(true);
    setError("");
    try {
      const result = await api<Decision>(path, { method: "POST" });
      setDecision(result);
      if (result.status === "completed") window.dispatchEvent(new Event("workspace:refresh"));
    } catch (e) {
      setError(e instanceof Error ? e.message : "Investigation unavailable.");
    } finally {
      setBusy(false);
    }
  }

  const probe = decision?.probe;
  const sample = decision?.sample;
  const job = sample && jobs.filter(row => row.time_class === "observed")[sample.index - 1];
  return (
    <section className={`card ${styles.panel}`} aria-live="polite">
      <div className={styles.header}>
        <h2>AI investigation</h2>
        <small>{busy ? "Analyzing…" : decision?.status.replaceAll("_", " ")}</small>
      </div>
      {error && <p role="alert">{error}</p>}
      {decision?.status === "not_requested" && (
        <>
          <p>No decision yet for this goal. {decision.reason}</p>
          {!decision.reason && (
            <>
              <small>Send up to 20 anonymous job timing summaries and workflow counts to the configured model to select a next measurement. No repository files are sent.</small>
              <button disabled={busy} onClick={investigate}>Investigate with AI · 1 credit</button>
            </>
          )}
        </>
      )}
      {decision?.status === "failed" && <p>No verified answer was available. No credit charged.</p>}
      {decision?.status === "sending" && <p>Awaiting a verified result. Refresh to check status. Another request will not be sent.</p>}
      {probe && (
        <div className={styles.result}>
          <p><strong>Hypothesis</strong> {probe.hypothesis}</p>
          <p><strong>Alternative</strong> {probe.alternative}</p>
          <p className={styles.next}>{probe.measurement}</p>
          {decision?.protocol && <details>
            <summary>Review proposed experiment · {decision.turns} model requests</summary>
            <p>Probe <code>{decision.protocol.probe}</code></p>
            <ExperimentSchedule probe={decision.protocol.probe} />
            <p><strong>Measure</strong> {decision.protocol.endpoint}</p>
            <p>{decision.protocol.intervention}</p>
            <p>{decision.protocol.control}</p>
            <strong>Preserve</strong>
            <ul>{decision.protocol.preserve.map(item => <li key={item}>{item}</li>)}</ul>
            <strong>Stop conditions</strong>
            <ul>{decision.protocol.stop.map(item => <li key={item}>{item}</li>)}</ul>
            <p>Set the independent sample count, budget and acceptable loss before running. No repository changes have been made.</p>
          </details>}
          {decision?.assessment && <p>{decision.assessment}</p>}
          {job && <small>Supporting observation · Run {job.run_id}, job {job.job_id} · {sample.duration_seconds} s</small>}
        </div>
      )}
    </section>
  );
}
