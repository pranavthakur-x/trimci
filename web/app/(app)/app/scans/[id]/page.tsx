"use client";

import Link from "next/link";
import { useParams, useRouter } from "next/navigation";
import { useEffect, useState } from "react";
import { Loader2 } from "lucide-react";
import { useWorkspace } from "@/components/WorkspaceProvider";
import { ScanHistory } from "@/components/ScanHistory";
import { ScanAI } from "@/components/ScanAI";
import { startScan, type Scan } from "@/components/PublicScans";
import { EvidenceDetails, Executions, goals, JobRows, Result, type Goal } from "@/components/WorkflowEvidence";
import styles from "@/components/WorkflowEvidence.module.css";
import { api } from "@/lib/api";

export default function ScanPage() {
  const { id } = useParams<{ id: string }>();
  const { session } = useWorkspace();
  const team = session.workspace;
  if (!team) return <p className="page-body">Loading workspace…</p>;
  return <ScanView key={team.id + id} id={id} manager={team.role === "owner" || team.role === "admin"} />;
}

function ScanView({ id, manager }: { id: string; manager: boolean }) {
  const router = useRouter();
  const [scan, setScan] = useState<Scan>();
  const [index, setIndex] = useState(0);
  const [goal, setGoal] = useState<Goal>("feedback");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [reload, setReload] = useState(0);
  const path = "/api/v2/scans/" + encodeURIComponent(id);
  useEffect(() => {
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    let failures = 0;
    async function poll() {
      try {
        const result = await api<Scan>(path, { signal: controller.signal, cache: "no-store" });
        if (controller.signal.aborted) return;
        setScan(result);
        setError("");
        failures = 0;
        if (result.auto_state === "completed") window.dispatchEvent(new Event("workspace:refresh"));
        if (result.state === "queued" && result.retry_at) {
            timer = setTimeout(poll, Math.min(60000, Math.max(2000, Date.parse(result.retry_at) - Date.now())));
            return;
          }
          const pending = result.auto_goal && ["partial", "complete"].includes(result.state) && (!result.auto_state || result.auto_state === "running");
        if (!pending && !["running", "queued"].includes(result.state)) {
          if (result.workflows?.length && result.verified_at) {
            const ttl = Date.parse(result.verified_at) + 300000 - Date.now();
            timer = setTimeout(poll, Math.max(ttl + 500, 15000));
          }
          return;
        }
      } catch (e) {
        if (controller.signal.aborted) return;
        setScan(undefined);
        setError(e instanceof Error ? e.message : "Status unavailable");
        if (++failures >= 3) return;
      }
      timer = setTimeout(poll, document.hidden ? 15000 : 2000);
    }
    void poll();
    return () => { controller.abort(); clearTimeout(timer); };
  }, [path, reload]);

  const running = scan?.state === "running" || scan?.state === "queued";
  async function action(verify = false) {
    if (!scan) return;
    setBusy(true);
    try {
      if (running || verify) {
        await api(path + (verify ? "/revalidate" : "/cancel"), { method: "POST" });
        setReload(n => n + 1);
      } else {
        const next = await startScan(scan.repository);
        router.push("/app/scans/" + next.scan_id);
      }
    } catch (e) {
      setError(e instanceof Error ? e.message : "Could not update scan.");
    } finally {
      setBusy(false);
    }
  }

  const workflow = scan?.workflows?.[index];
  const report = workflow?.reports[goal];
  const casePath = path + "/workflows/" + index + "/" + goal + "/ai";
  return (
    <main className="page-body failures-layout">
      <section className={`card ${styles.panel}`}>
        <Link href="/app">← Overview</Link>
        <div className={styles.header}>
          <h1>{scan?.repository ?? "Public scan"}</h1>
          {manager && scan && <button onClick={() => action()} disabled={busy}>{running ? "Cancel scan" : "Scan again"}</button>}
        </div>
        {error && <p role="alert">{error} <button onClick={() => setReload(n => n + 1)}>Refresh</button></p>}
        <div role="status" className={styles.buttons}>
          {running && <Loader2 size={16} className="spin" />}
          <strong>{running ? scan?.stage || "Queued" : scan?.state ?? "Checking status…"}</strong>
          <span>Public · Read-only</span>
          {scan && (scan.discovered > 0 || scan.state === "complete") &&
            <span> · {scan.workflows?.length ?? 0} of {scan.discovered} workflows · {scan.attempts} attempts</span>}
        </div>
        {scan?.retry_at && <p>Next attempt around {new Date(scan.retry_at).toLocaleTimeString()}</p>}
        {scan?.auto_goal && <p>Automatic AI · first workflow · {goals[scan.auto_goal]} · {scan.auto_state || (running ? "waiting for scan" : scan.state === "partial" || scan.state === "complete" ? "queued" : "skipped")}</p>}
        {scan?.message && <p>{scan.message}</p>}
        {scan?.stage === "verification_required" && <button disabled={busy} onClick={() => action(true)}>{busy ? "Checking…" : "Verify public access"}</button>}
        {scan?.state === "complete" && !scan.discovered && <p>No GitHub Actions workflows found.</p>}
        {running && <small>Reading GitHub Actions history. AI has not run. You can return to this scan from Overview.</small>}
      </section>
      {workflow && report && scan && (
        <section className={`card ${styles.panel}`}>
          <div className={styles.header}>
            <h2>Workflow evidence</h2>
            <select aria-label="Workflow" value={index} onChange={e => setIndex(Number(e.target.value))}>
              {scan.workflows?.map((w,i) => <option key={w.path} value={i}>{w.path}</option>)}
            </select>
          </div>
          <div className={styles.buttons}>
            {Object.entries(goals).map(([value,label]) =>
              <button key={value} aria-pressed={value===goal} onClick={() => setGoal(value as Goal)}>{label}</button>)}
          </div>
          <small>14 days · {report.coverage.selected_runs} sampled runs · {report.coverage.trusted_attempts} same-repository attempts · {report.coverage.job_rows} jobs</small>
          {report.candidate && <Result item={report.candidate} goal={goal} />}
          {report.missing_reason && <p>{report.missing_reason}</p>}
          <p className={styles.next}><b>Next measurement</b> {report.next_measurement}</p>
          <Executions repo={scan.repository} report={report} />
          {!!workflow.jobs?.length && <details><summary>Job and step timings · Up to 50 jobs</summary><JobRows repo={scan.repository} rows={workflow.jobs} /></details>}
          {!!workflow.checks?.length && <details><summary>Default branch checks to review</summary>{workflow.checks.map(item => <p key={item}>{item}</p>)}</details>}
          {!running && <ScanHistory key={index} path={path + "/workflows/" + index + "/history"} dependencies={workflow.dependencies} />}
          <EvidenceDetails report={report} findings={[]} />
        </section>
      )}
      {!running && workflow && <ScanAI key={casePath + scan?.auto_state} path={casePath} jobs={workflow.jobs ?? []} />}
    </main>
  );
}
