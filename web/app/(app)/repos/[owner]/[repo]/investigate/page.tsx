"use client";

import { useEffect, useState } from "react";
import { useParams } from "next/navigation";
import { RepoHeader } from "@/components/RepoHeader";
import { useWorkspace } from "@/components/WorkspaceProvider";
import { api } from "@/lib/api";
import { WorkflowEvidence } from "@/components/WorkflowEvidence";
import { StepBreakdown } from "@/components/RunEvidence";
import { runEvidenceEnabled } from "@/lib/runEvidence";
import type { StepProfile } from "@/lib/types";
import { findRepo, repoFindings } from "@/lib/format";

type Report = {
  notes_historical?: boolean;
  profile?: StepProfile;
  workflows: {
    path: string;
    jobs: {
      id: string;
      name: string;
      line: number;
      needs: string[];
      reusable: string;
      actions: string[];
      duration_samples_seconds: number[];
    }[];
  }[];
  failures: {
    workflow: string;
    job: string;
    step: string;
    category: string;
    test: string;
    source_line?: number;
    run_id: number;
    retries: number;
    suspected_flaky: boolean;
  }[];
};

type InvestigationPayload = {
  report: Report;
};

export default function RepoFailuresPage() {
  const params = useParams<{ owner: string; repo: string }>();
  const { dashboard, session } = useWorkspace();
  const rv =
    dashboard &&
    findRepo(
      dashboard,
      decodeURIComponent(params.owner),
      decodeURIComponent(params.repo),
    );
  const id = rv?.repository.id;
  const [result, setResult] = useState<{
    id: number;
    data?: InvestigationPayload;
    error?: string;
  } | null>(null);
  useEffect(() => {
    if (!id) return;
    const controller = new AbortController();
    api<InvestigationPayload>(`/api/v1/investigation?repo_id=${id}`, {
      signal: controller.signal,
    })
      .then((data) => {
        if (!controller.signal.aborted) setResult({ id, data });
      })
      .catch((err) => {
        if (!controller.signal.aborted)
          setResult({
            id,
            error:
              err instanceof Error
                ? err.message
                : "Could not load the run history.",
          });
      });
    return () => controller.abort();
  }, [id]);

  if (!dashboard) return <div className="page-body">Loading repository…</div>;
  if (!rv) return <div className="page-body">Repository not found.</div>;
  const current = result?.id === id ? result : null;
  const { data, error } = current ?? {};
  const report = data?.report;
  const overlaps = repoFindings(dashboard, rv.repository.id).filter(
    (f) => f.status === "open" && f.evidence?.replay?.overlaps,
  );
  return (
    <>
      <RepoHeader dash={dashboard} rv={rv} tab="investigate" />
      <div className="page-body failures-layout">
        {rv.evidence_repo_id && (
          <WorkflowEvidence
            key={[session.workspace?.id, session.login, rv.evidence_repo_id].join("/")}
            repoId={rv.evidence_repo_id}
            repo={rv.repository.full_name}
            findings={repoFindings(dashboard, rv.repository.id)}
          />
        )}
        {!current ? (
          <p role="status">Loading performance and failures…</p>
        ) : error ? (
          <p className="review-warning" role="alert">
            {error}
          </p>
        ) : (
          <>
            {report?.notes_historical && (
              <p role="status">Saved notes are historical. Their workflow revision or evidence has changed.</p>
            )}
            {runEvidenceEnabled && (
              <StepBreakdown
                repo={rv.repository.full_name}
                profile={report?.profile}
                overlaps={overlaps}
              />
            )}
            <section className="card settings-card investigate-failures">
              <h2>Failed jobs &amp; flaky tests</h2>
              {report?.failures?.length ? (
                <div className="investigate-item-list">
                  {report.failures.map((f, i) => (
                    <div key={i} className="investigate-row">
                      <strong className="investigate-row-title">
                        {f.job} {f.step ? `· ${f.step}` : ""}
                      </strong>
                      <p>
                        {f.workflow} {f.category ? `· ${f.category}` : ""}
                        {f.test ? ` · ${f.test}` : ""}
                        {f.source_line ? ` · line ${f.source_line}` : ""}
                      </p>
                      <p className="investigate-row-links">
                        <a
                          href={`https://github.com/${rv.repository.full_name}/actions/runs/${f.run_id}`}
                          target="_blank"
                          rel="noreferrer"
                        >
                          Run #{f.run_id} ↗
                        </a>
                        <span>
                          · {f.retries} {f.retries === 1 ? "retry" : "retries"}
                        </span>
                        {f.suspected_flaky && (
                          <span className="flaky-chip">Suspected flaky</span>
                        )}
                      </p>
                    </div>
                  ))}
                </div>
              ) : (
                <p className="investigate-empty-note">
                  No failed jobs or flaky tests recorded in the current window.
                </p>
              )}
            </section>

            <section className="card settings-card investigate-dependencies">
              <h2>Workflow jobs &amp; dependencies</h2>
              {report?.workflows?.length ? (
                <div className="investigate-item-list">
                  {report.workflows.map((w) => (
                    <div key={w.path} className="investigate-row">
                      <strong className="investigate-row-title">
                        {w.path}
                      </strong>
                      {w.jobs?.map((j) => (
                        <p key={j.id} className="investigate-job-line">
                          <b>{j.name || j.id}</b>
                          {j.line ? ` · line ${j.line}` : ""}
                          {j.needs?.length
                            ? ` · needs ${j.needs.join(", ")}`
                            : ""}
                          {j.reusable ? ` · reusable ${j.reusable}` : ""}
                          {j.actions?.length
                            ? ` · uses ${j.actions.join(", ")}`
                            : ""}
                          {j.duration_samples_seconds?.length
                            ? ` · ${j.duration_samples_seconds.length} duration ${j.duration_samples_seconds.length === 1 ? "sample" : "samples"}`
                            : ""}
                        </p>
                      ))}
                    </div>
                  ))}
                </div>
              ) : (
                <p className="investigate-empty-note">
                  No workflow job telemetry recorded yet.
                </p>
              )}
            </section>
          </>
        )}
      </div>
    </>
  );
}
