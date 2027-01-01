"use client";

import { useEffect, useState } from "react";
import { InstalledAI } from "./InstalledAI";
import { api } from "@/lib/api";
import type { Finding } from "@/lib/types";
import styles from "./WorkflowEvidence.module.css";

export const goals = {
  feedback: "Get feedback sooner",
  compute: "Reduce runner usage",
  failure: "Understand failures",
};
const reasons = {
  intentional: "Mark intentional",
  wrong_target: "Wrong job",
  missing_context: "Missing context",
};
export type Goal = keyof typeof goals;
type Reason = keyof typeof reasons;
type Workflow = { id: string; path: string };
type Execution = {
  run_id: string;
  attempt: number;
  span_seconds?: number;
  observed_seconds: number;
  jobs: number;
  result: string;
  collection: string;
};
type Citation = {
  run_id: string;
  job_id: string;
  step?: number;
  step_seconds?: number;
  attempt: number;
  seconds: number;
  effect_seconds?: number;
};
type Candidate = {
  target: string;
  samples: number;
  outcome?: string;
  endpoint?: string;
  last_input_runs?: number;
  observed_seconds: number;
  event: string;
  definition: string;
  evidence: Citation[];
  median_first_failure_seconds?: number;
  recovered_changes?: number;
  scenario?: {
    input_seconds: number;
    median_effect_seconds: number;
    zero_effect_runs: number;
  };
};
export type Report = {
  dependencies?: { root: string; partial: boolean; edges: { caller: string; target: string; binding: string }[] | null };
  runtime_calls?: { target: string; commit: string; attempts: number; run_id: string; attempt: number }[];
  snapshot_id: string;
  state: string;
  goal: Goal;
  as_of: string;
  missing_reason?: string;
  next_measurement: string;
  candidate?: Candidate;
  alternatives?: Candidate[];
  executions: Execution[];
  can_respond: boolean;
  feedback?: Reason;
  coverage: {
    selected_runs: number;
    attempts: number;
    trusted_attempts: number;
    job_rows: number;
    matrix_rows: number;
    unresolved: number;
    duplicates: number;
    missing_attempts: number;
    incomplete_attempts: number;
    unknown_attempts: number;
    resolved_attempts: number;
    timing_issues: number;
    unknown_runner_jobs: number;
    truncated: boolean;
    classes: Record<string, { count: number; seconds: number }>;
  };
};

const route = "/api/v1/investigation/evidence";
const seconds = (n: number) => n.toLocaleString() + " s";
const label = (text: string) => text.replaceAll("_", " ");

function useEvidence<T>(path: string) {
  const [response, setResponse] = useState<{ path: string; data?: T; error?: string }>();
  useEffect(() => {
    if (!path) return;
    const controller = new AbortController();
    api<T>(path, { signal: controller.signal, cache: "no-store" })
      .then(data => {
        if (!controller.signal.aborted) setResponse({ path, data });
      })
      .catch(error => {
        if (!controller.signal.aborted)
          setResponse({ path, error: error instanceof Error ? error.message : "Could not load evidence." });
      });
    return () => controller.abort();
  }, [path]);
  return response?.path === path ? response : undefined;
}

export function Result({ item, goal }: { item: Candidate; goal: Goal }) {
  const probe = item.scenario;
  return (
    <div className={styles.result}>
      <h3>{item.target}</h3>
      <p>
        <strong>Observed</strong>{" "}
        {goal === "feedback" && <>Last input to <b>{item.endpoint}</b> in {item.last_input_runs ?? 0} of {item.samples} runs.</>}
        {goal === "compute" && <>{seconds(item.observed_seconds)} across {item.evidence.length} jobs with outcome {label(item.outcome ?? "unknown")} in {item.samples} runs. Parallel jobs can overlap.</>}
        {goal === "failure" && <>First visible failure on {item.samples} distinct changes. {item.median_first_failure_seconds != null && <>Median time from run creation was {seconds(item.median_first_failure_seconds)}. </>}{item.recovered_changes != null && <>{item.recovered_changes} later passed on retry. </>}The underlying cause is unknown.</>}
      </p>
      {probe && (
        <p><strong>Simulated</strong> Reducing the selected work by {seconds(probe.input_seconds)} moved the check earlier by a median of <b>{seconds(probe.median_effect_seconds)}</b>. {probe.zero_effect_runs} of {item.samples} runs showed no change.</p>
      )}
      {goal === "feedback" && !probe && <p>Too few matching runs for a median.</p>}
      <small>{label(item.event)} · Workflow revision {item.definition.slice(0, 10)}</small>
    </div>
  );
}

function Feedback({ report, query }: { report: Report; query: string }) {
  const [saved, setSaved] = useState(report.feedback);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  async function submit(reason: Reason) {
    setBusy(true);
    setError("");
    try {
      await api(route + "/feedback?" + query + "&snapshot_id=" + report.snapshot_id, {
        method: "POST", body: JSON.stringify({ reason }),
      });
      setSaved(reason);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not save feedback.");
    } finally {
      setBusy(false);
    }
  }
  if (saved) return <p role="status">Feedback recorded for this snapshot · {label(saved)}</p>;
  if (!report.can_respond) return null;
  return (
    <div className={styles.buttons}>
      {Object.entries(reasons).map(([value, title]) => (
        <button type="button" key={value} disabled={busy} onClick={() => submit(value as Reason)}>{title}</button>
      ))}
      {error && <p role="alert">{error}</p>}
    </div>
  );
}

export function Executions({ repo, report }: {repo: string; report: Report}) {
  const [limit, setLimit] = useState(20);
  const rows = report.candidate?.evidence ?? report.executions ?? [];
  if (!rows.length) return null;
  const base = "https://github.com/" + repo + "/actions/runs/";
  return (
    <details>
      <summary>Inspect executions ({rows.length})</summary>
      {rows.slice(0, limit).map(row => {
        const job = "job_id" in row;
        const url = base + row.run_id + (job ? "/job/" + row.job_id : "/attempts/" + row.attempt);
        return (
          <div className={styles.row} key={url}>
            <a href={url} target="_blank" rel="noreferrer">Run {row.run_id} · attempt {row.attempt} ↗</a>
            {job ? (
              <span>Job {row.job_id}{row.step ? " · step " + row.step : ""}{row.step_seconds != null && " (" + seconds(row.step_seconds) + ")"} · {seconds(row.seconds)} job time
                {row.effect_seconds != null && <> · {seconds(row.effect_seconds)} simulated effect</>}
              </span>
            ) : (
              <span>{label(row.result)} · {row.jobs} jobs · {row.span_seconds == null ? "Span unknown" : seconds(row.span_seconds) + " span"} · {label(row.collection)} collection</span>
            )}
          </div>
        );
      })}
      {rows.length > limit && <button type="button" onClick={() => setLimit(limit + 20)}>Show more</button>}
    </details>
  );
}

export type JobRow = {
  run_id: string;
  attempt: number;
  job_id: string;
  role?: string;
  time_class: string;
  result: string;
  start?: string;
  seconds?: number;
  steps?: { number: number; seconds: number; result: string }[];
};

function JobTimeline({ repo, query, snapshot }: { repo: string; query: string; snapshot: string }) {
  const [open, setOpen] = useState(false);
  const [cursors, setCursors] = useState([""]);
  const cursor = cursors[cursors.length - 1];
  const path = route + "/jobs?" + query + "&snapshot_id=" + snapshot + (cursor ? "&cursor=" + cursor : "");
  const page = useEvidence<{ rows: JobRow[]; next_cursor?: string }>(open ? path : "");
  const next = page?.data?.next_cursor;
  return (
    <details onToggle={event => setOpen(event.currentTarget.open)}>
      <summary>All trusted jobs and step timings</summary>
      {open && !page && <p role="status">Reading timings…</p>}
      {page?.error && <p role="alert">{page.error}</p>}
      {page?.data?.rows.length === 0 && <p>No trusted jobs were recorded.</p>}
      <JobRows repo={repo} rows={page?.data?.rows ?? []} />
      <div className={styles.buttons}>
        {cursors.length > 1 && <button type="button" onClick={() => setCursors(cursors.slice(0, -1))}>Previous jobs</button>}
        {next && <button type="button" onClick={() => setCursors([...cursors, next])}>Next jobs</button>}
      </div>
    </details>
  );
}

export function EvidenceDetails({ report, findings }: { report: Report; findings: Finding[] }) {
  const c = report.coverage;
  return (
    <>
      <details>
        <summary>Coverage and assumptions</summary>
        <p>As of {new Date(report.as_of).toLocaleString()}. The sample may omit runs. Required checks, historical prices and billing are unverified.</p>
        <p>{c.resolved_attempts} attempts with a workflow revision · {c.matrix_rows} matrix jobs · {c.unresolved} unresolved jobs · {c.duplicates} duplicates removed</p>
        <p>{c.missing_attempts} missing attempts · {c.incomplete_attempts} incomplete · {c.unknown_attempts} with unknown coverage · {c.timing_issues} timing issues · {c.unknown_runner_jobs} trusted jobs with unknown runner labels</p>
        {Object.entries(c.classes).map(([kind, bucket]) => (
          <div className={styles.row} key={kind}>
            <span>{label(kind)}</span>
            <span>{bucket.count} jobs {["observed", "cancelled_span", "earlier_interval"].includes(kind) && " · " + seconds(bucket.seconds)}</span>
          </div>
        ))}
        <p>Counts include unverified origins. Only same-repository attempts appear in execution links. Earlier intervals and cancellation spans are excluded from fresh job time.</p>
        {report.goal === "feedback" && <p>The replay shortens one job or report step per run, holds observed delays fixed and recalculates each dependency. For a matrix it probes the longest leg. Actual capacity and merge requirements may differ.</p>}
      </details>
      {!!report.alternatives?.length && (
        <details>
          <summary>Other jobs and groups</summary>
          {report.alternatives.map((item, index) => <Result key={index} item={item} goal={report.goal} />)}
        </details>
      )}
      {findings.length > 0 && (
        <details>
          <summary>Compare with open findings ({findings.length})</summary>
          <p>The workflow rules use their own samples. A finding may affect runner usage without changing when a check finishes.</p>
          {findings.map(f => <p key={f.id}><b>{f.job_id || "Workflow"}</b> · {f.title}</p>)}
        </details>
      )}
    </>
  );
}

type Props = { repoId: string; repo: string; findings: Finding[] };
export function WorkflowEvidence({ repoId, repo, findings }: Props) {
  const [selected, select] = useState("");
  const [goal, setGoal] = useState<Goal>("feedback");
  const options = useEvidence<{ workflows: Workflow[] }>(route + "/workflows?repo_id=" + repoId);
  const workflows = options?.data?.workflows;
  const active = workflows?.find(w => w.id === selected) ?? workflows?.[0];
  const query = new URLSearchParams({ repo_id: repoId, workflow_id: active?.id ?? "", days: "14", goal }).toString();
  const result = useEvidence<Report>(active ? route + "?" + query : "");
  const report = result?.data;
  const error = options?.error || result?.error;
  return (
    <section className={`card ${styles.panel}`} aria-label="Workflow investigation">
      <div className={styles.header}>
        <h2>Investigate a workflow</h2>
        {active && (
          <select aria-label="Workflow" value={active.id} onChange={e => select(e.target.value)}>
            {workflows?.map(w => <option key={w.id} value={w.id}>{w.path || "Workflow " + w.id}</option>)}
          </select>
        )}
      </div>
      <div className={styles.buttons} role="group" aria-label="Investigation goal">
        {Object.entries(goals).map(([value, title]) => (
          <button key={value} type="button" aria-pressed={goal === value} onClick={() => setGoal(value as Goal)}>{title}</button>
        ))}
      </div>
      {error ? <p role="alert">{error}</p> : workflows?.length === 0 ? (
        <p>No workflow IDs were recorded in the past 14 days. Check the workflow structure below and collect a completed run.</p>
      ) : !report ? <p role="status">Reading workflow evidence…</p> : (
        <div key={report.snapshot_id + goal} className={styles.body}>
          <small>14 days · {report.coverage.selected_runs} runs · {report.coverage.trusted_attempts} of {report.coverage.attempts} attempts trusted · {report.coverage.job_rows} jobs {report.coverage.truncated && "· Truncated"} {report.state === "partial" && "· Partial coverage"}</small>
          {report.candidate && <Result item={report.candidate} goal={goal} />}
          {report.missing_reason && <p>{report.missing_reason}</p>}
          <p className={styles.next}><b>Next measurement</b> {report.next_measurement}</p>
          <Executions repo={repo} report={report} />
          {report.dependencies && <details>
            <summary>Workflow callers and dependencies</summary>
            <p>Current definitions in accessible repositories for {report.dependencies.root}. These paths can differ from historical executions.</p>
            {report.dependencies.partial && <p>Some workflow definitions or references could not be resolved.</p>}
            {report.dependencies.edges?.length ? report.dependencies.edges.map(edge => (
              <p key={JSON.stringify(edge)}>{edge.caller} → {edge.target} · <code>{edge.binding}</code></p>
            )) : <p>No visible connections found.</p>}
          </details>}
          {!!report.runtime_calls?.length && <details>
            <summary>Observed reusable workflow revisions</summary>
            <p>Versions reported by GitHub for visible workflows. Nested calls can appear together. Runtime is not attributed to individual calls.</p>
            {report.runtime_calls.map(call => <p key={call.target + call.commit}>
              {call.target} · <code>{call.commit}</code> · {call.attempts} attempts · <a href={`https://github.com/${repo}/actions/runs/${call.run_id}/attempts/${call.attempt}`}>View run</a>
            </p>)}
          </details>}
          {report.coverage.trusted_attempts > 0 && <JobTimeline repo={repo} query={query} snapshot={report.snapshot_id} />}
          <EvidenceDetails report={report} findings={findings.filter(f => f.status === "open" && f.workflow_path === active?.path)} />
          <InstalledAI query={query + "&snapshot_id=" + report.snapshot_id} />
          <Feedback report={report} query={query} />
        </div>
      )}
    </section>
  );
}

export function JobRows({ repo, rows }: { repo: string; rows: JobRow[] }) {
  return <>
      {rows.map(row => (
        <div className={styles.row} key={[row.run_id, row.attempt, row.job_id].join("/")}>
          <a href={`https://github.com/${repo}/actions/runs/${row.run_id}/job/${row.job_id}`} target="_blank" rel="noreferrer">
            {row.role || "Job"} #{row.job_id} · attempt {row.attempt} ↗
          </a>
          <span>
            {label(row.result)} · {label(row.time_class)}
            {row.start && " · " + new Date(row.start).toLocaleString()}
            {row.seconds != null && " · " + seconds(row.seconds)}
          </span>
          {row.steps && (
            <details>
              <summary>Timed steps ({row.steps.length})</summary>
              {row.steps.map(step => <p key={step.number}>Step {step.number} · {label(step.result)} · {seconds(step.seconds)}</p>)}
            </details>
          )}
        </div>
      ))}
  </>;
}
