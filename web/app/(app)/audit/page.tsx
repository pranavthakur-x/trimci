"use client";

import { Suspense, useCallback, useEffect, useRef, useState } from "react";
import Link from "next/link";
import { useSearchParams } from "next/navigation";
import {
  AlertTriangle,
  ArrowRight,
  Check,
  ChevronDown,
  Download,
  FileSearch,
  RotateCcw,
  Sparkles,
  Upload,
} from "lucide-react";
import { DiffView } from "@/components/DiffView";
import { useWorkspace } from "@/components/WorkspaceProvider";
import {
  exampleScenario,
  ProjectionDetails,
  ScenarioFields,
  WorkflowEditor,
} from "@/components/WorkflowTools";
import { api } from "@/lib/api";
import { YAML_PRESETS } from "@/lib/copy";
import { displayTitle, issueSummary, money } from "@/lib/format";
import type { AnalyzeResult, Scenario } from "@/lib/types";

const examples: Record<string, string> = {
  macos_overkill: "Web app on macOS",
  docker_pinned: "Docker build",
  micro_jobs: "Sequential checks",
  secret_guard: "Secret detection",
};
type Source = { yaml: string; file: string; example: string };
const fromExample = (key: string): Source => ({
  yaml: YAML_PRESETS[key] || "",
  file: "ci.yml",
  example: key,
});

export default function AuditPage() {
  return (
    <Suspense>
      <ReviewPage />
    </Suspense>
  );
}

function ReviewPage() {
  const { session, showToast } = useWorkspace();
  const params = useSearchParams();
  const initialKey = params.get("example") || "";
  const example = Object.hasOwn(examples, initialKey) ? initialKey : "macos_overkill";
  const [source, setSource] = useState(() => fromExample(example));
  const [history, setHistory] = useState<Source[]>([]);
  const [scenario, setScenario] = useState({
    ...exampleScenario,
    monthly_runs: Number(params.get("runs")) || 500,
  });
  const [report, setReport] = useState<AnalyzeResult | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [ai, setAI] = useState(false);
  const [expanded, setExpanded] = useState("");
  const results = useRef<HTMLDivElement>(null);
  const file = useRef<HTMLInputElement>(null);
  const form = useRef<HTMLFormElement>(null);
  const request = useRef<AbortController | null>(null);
  const canUseAI = session.ai_configured && (!session.oauth_required || session.signed_in);

  const clear = useCallback(() => {
    request.current?.abort();
    setReport(null);
    setError("");
    setBusy(false);
  }, []);
  const run = useCallback(
    async (input: Source, options: Scenario, includeAI: boolean, focus = false) => {
      clear();
      const controller = new AbortController();
      request.current = controller;
      setBusy(true);
      try {
        const data = await api<AnalyzeResult>("/api/v1/analyze-yaml", {
          method: "POST",
          signal: controller.signal,
          body: JSON.stringify({
            path: ".github/workflows/" + input.file,
            yaml: input.yaml,
            ...options,
            include_patches: true,
            ai_review: includeAI,
          }),
        });
        if (controller.signal.aborted) return;
        data.findings.sort((a, b) => b.est_monthly_savings_usd - a.est_monthly_savings_usd);
        setReport(data);
        setExpanded(data.findings[0]?.id || "");
      } catch (e) {
        if (!controller.signal.aborted)
          setError(e instanceof Error ? e.message : "Review failed. Check the workflow and try again.");
      } finally {
        if (!controller.signal.aborted) {
          setBusy(false);
          if (focus && window.innerWidth < 961)
            results.current?.scrollIntoView({ block: "start", behavior: "smooth" });
        }
      }
    },
    [clear],
  );

  useEffect(() => {
    const input = fromExample(example);
    const runs = Number(params.get("runs"));
    const next = {
      ...exampleScenario,
      monthly_runs: [100, 250, 500, 1000, 2500].includes(runs) ? runs : exampleScenario.monthly_runs,
    };
    setScenario(next);
    setSource(input);
    setHistory([]);
    void run(input, next, false);
    return () => request.current?.abort();
  }, [example, params, run]);

  function changeSource(next: Source) {
    clear();
    setHistory([]);
    setSource(next);
  }
  function loadExample(key: string) {
    const next = fromExample(key);
    changeSource(next);
    if (key && form.current?.checkValidity()) void run(next, scenario, false);
  }
  function apply(next: Source, undo = false) {
    setHistory(undo ? history.slice(0, -1) : [...history.slice(-9), source]);
    setSource(next);
    showToast(undo ? "Change undone" : "Applied to the editor. Running checks…");
    void run(next, scenario, false);
  }
  function download() {
    const url = URL.createObjectURL(new Blob([source.yaml], { type: "text/yaml" }));
    const a = document.createElement("a");
    a.href = url;
    a.download = source.file;
    a.click();
    URL.revokeObjectURL(url);
  }
  return (
    <>
      <header className="page-bar">
        <div className="page-bar-row">
          <div>
            <h1>Workflow review</h1>
            <p className="summary">
              Paste or upload GitHub Actions YAML. Try each fix in the editor before downloading.
            </p>
          </div>
          <div className="actions">
            <input
              ref={file}
              type="file"
              hidden
              accept=".yml,.yaml"
              aria-label="Select workflow file"
              onChange={async (e) => {
                const picked = e.target.files?.[0];
                e.target.value = "";
                if (!picked) return;
                if (picked.size > 262144 || !/\.ya?ml$/i.test(picked.name)) {
                  clear();
                  setError("Choose a YAML file up to 256 KB.");
                  return;
                }
                try {
                  changeSource({ yaml: await picked.text(), file: picked.name, example: "" });
                } catch {
                  clear();
                  setError("Could not read this file.");
                }
              }}
            />
            <button type="button" className="btn" onClick={() => file.current?.click()}>
              <Upload size={15} />
              Upload YAML
            </button>
            <button
              className="btn btn-primary"
              disabled={!source.yaml.trim()}
              type="button"
              onClick={download}
            >
              <Download size={15} />
              Download
            </button>
          </div>
        </div>
      </header>
      <div className="page-body">
        <form
          className="scenario-bar"
          ref={form}
          onSubmit={(e) => {
            e.preventDefault();
            if (!busy && source.yaml.trim()) void run(source, scenario, ai && canUseAI, true);
          }}
        >
          <ScenarioFields
            value={scenario}
            disabled={busy}
            onChange={(value) => {
              clear();
              setScenario(value);
            }}
          />
          <div className="review-actions">
            {canUseAI ? (
              <label className="ai-toggle">
                <input
                  type="checkbox"
                  checked={ai}
                  disabled={busy}
                  onChange={(e) => setAI(e.target.checked)}
                />
                <Sparkles size={15} />
                AI review
              </label>
            ) : (
              <Link href="/settings#ai" className="link-ai">
                <Sparkles size={15} />
                {session.ai_configured ? "Sign in for AI" : "Set up AI"}
              </Link>
            )}
            <button className="btn btn-primary" type="submit" disabled={busy || !source.yaml.trim()}>
              <FileSearch size={15} />
              {busy ? "Reviewing…" : "Run review"}
            </button>
          </div>
          {ai && canUseAI ? (
            <p className="ai-consent">
              Run review sends job structure, action names and known commands to the configured AI provider.
              Applying changes only reruns local checks.
            </p>
          ) : null}
        </form>
        {report && (
          <a href="#review-results" className="jump-results">
            <span>
              {report.secret_warnings?.length
                ? "View credential warnings"
                : `${report.findings.length} suggested ${report.findings.length === 1 ? "change" : "changes"}`}
            </span>
            <strong>
              View review <ChevronDown size={14} />
            </strong>
          </a>
        )}
        <div className="tool-grid review-grid">
          <div className="card review-source">
            <WorkflowEditor
              value={source.yaml}
              label={source.file}
              onChange={(yaml) => changeSource({ ...source, yaml, example: "" })}
              onRun={() => form.current?.requestSubmit()}
              toolbar={
                <select
                  className="view-select"
                  aria-label="Load example"
                  value={source.example}
                  onChange={(e) => loadExample(e.target.value)}
                >
                  <option value="">Custom YAML</option>
                  {Object.entries(examples).map(([id, title]) => (
                    <option value={id} key={id}>
                      {title}
                    </option>
                  ))}
                </select>
              }
            />
            <div className="review-source-actions">
              <button type="button" className="text-action" onClick={() => changeSource(fromExample(""))}>
                Clear editor
              </button>
              {history.length ? (
                <button
                  type="button"
                  className="text-action"
                  onClick={() => apply(history[history.length - 1], true)}
                >
                  <RotateCcw size={14} />
                  Undo fix
                </button>
              ) : null}
              <span>Ctrl / ⌘ + Enter to review</span>
            </div>
          </div>
          <div id="review-results" className="review-results" ref={results} aria-live="polite">
            {error && (
              <p role="alert" className="review-warning">
                {error}
              </p>
            )}
            {busy && (
              <div className="card review-empty">
                <FileSearch size={25} />
                <h2>Reviewing {source.file}…</h2>
                <p>Checking workflow structure and testing proposed edits.</p>
              </div>
            )}
            {!report && !busy && !error ? (
              <div className="card review-empty">
                <FileSearch size={25} />
                <h2>Ready to review</h2>
                <p>Run the review to see estimated runner costs and suggested edits for this version.</p>
              </div>
            ) : null}
            {report && (
              <>
                {report.secret_warnings?.map((w) => (
                  <div className="review-warning" role="alert" key={w.line}>
                    <AlertTriangle size={16} />
                    Possible {w.kind.replaceAll("_", " ")} on line {w.line}. Remove and rotate the credential
                    before sharing this workflow.
                  </div>
                ))}
                {report.diagnostics?.map((d, i) => (
                  <p key={i} className="review-warning">
                    {d}
                  </p>
                ))}
                <ProjectionDetails projection={report.projection} />
                {report.ai_notice ? <p className="review-warning">{report.ai_notice}</p> : null}
                {report.ai_review ? (
                  <section className="card model-notes">
                    <h2>
                      <Sparkles size={16} />
                      AI review
                    </h2>
                    <p>Inspected {report.ai_review.inspected.join(", ")}. Verify suggestions in CI.</p>
                    {report.ai_review.notes.length === 0 ? (
                      <p>No additional suggestions for the inspected jobs.</p>
                    ) : (
                      report.ai_review.notes.map((note, i) => (
                        <div key={i}>
                          <small>
                            {note.job} · line {note.line}
                          </small>
                          <h3>{note.title}</h3>
                          <p>{note.reason}</p>
                          <p>
                            <strong>How to check</strong> {note.check}
                          </p>
                        </div>
                      ))
                    )}
                  </section>
                ) : null}
                <h2 className="report-heading">
                  Suggested changes <span className="count-chip">{report.findings.length}</span>
                </h2>
                {report.findings.length === 0 ? (
                  <p className="muted">No patch passed the automated checks for this workflow.</p>
                ) : null}
                {report.findings.map((f) => (
                  <article className="card suggestion" key={f.id}>
                    <button
                      type="button"
                      className="suggestion-head"
                      aria-expanded={expanded === f.id}
                      onClick={() => setExpanded(expanded === f.id ? "" : f.id)}
                    >
                      <span>
                        <strong>{displayTitle(f)}</strong>
                        <small>
                          {f.job_id ? `Job · ${f.job_id}` : "Workflow"} · {f.confidence} confidence
                        </small>
                      </span>
                      {f.est_monthly_savings_usd > 0 ? (
                        <b>Save {money(f.est_monthly_savings_usd)}/mo</b>
                      ) : null}
                      <ChevronDown size={16} />
                    </button>
                    {expanded === f.id ? (
                      <div className="suggestion-detail">
                        <p>{issueSummary(f)}</p>
                        {f.unified_diff_preview ? (
                          <DiffView
                            diffText={f.unified_diff_preview}
                            workflowPath={f.workflow_path}
                            onCopied={showToast}
                          />
                        ) : (
                          <p className="muted">Remove credentials to preview this patch.</p>
                        )}
                        <div className="apply-row">
                          <span>
                            <Check size={14} /> Patch checked
                          </span>
                          {report.patches?.[f.id] && (
                            <button
                              type="button"
                              className="btn btn-sm"
                              onClick={() => apply({ ...source, example: "", yaml: report.patches![f.id] })}
                            >
                              Apply in editor <ArrowRight size={14} />
                            </button>
                          )}
                        </div>
                      </div>
                    ) : null}
                  </article>
                ))}
                {report.withheld > 0 && (
                  <p className="muted">
                    {report.withheld} additional changes were omitted because verification failed or the
                    review limit was reached.
                  </p>
                )}
                <p className="review-help">
                  Prices assume unchanged job duration, before allowances. Timing and cache changes require
                  run history. Patches pass static checks and still need testing in CI.
                </p>
              </>
            )}
          </div>
        </div>
      </div>
    </>
  );
}
