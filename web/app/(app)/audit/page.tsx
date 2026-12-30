"use client";

import { FormEvent, useState } from "react";
import { Check, FileSearch } from "lucide-react";
import { motion } from "motion/react";
import { DiffView } from "@/components/DiffView";
import { useWorkspace } from "@/components/WorkspaceProvider";
import { api } from "@/lib/api";
import { DEFAULT_AUDIT_YAML, YAML_PRESETS } from "@/lib/copy";
import { displayTitle, issueSummary, money } from "@/lib/format";
import type { AnalyzeResult, Finding } from "@/lib/types";

const COMPILER_GATES = ["actionlint AST", "mvdan/sh POSIX", "Secret & Security", "0-Comment-Loss"];

export default function AuditPage() {
  const { showToast } = useWorkspace();
  const [yaml, setYaml] = useState(DEFAULT_AUDIT_YAML);
  const [findings, setFindings] = useState<Finding[] | null>(null);
  const [secretWarning, setSecretWarning] = useState(false);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  async function run(nextYaml = yaml) {
    setBusy(true);
    setError("");
    try {
      const data = await api<AnalyzeResult>("/api/v1/analyze-yaml", {
        method: "POST",
        body: JSON.stringify({ path: ".github/workflows/ci.yml", yaml: nextYaml }),
      });
      setFindings(data.findings || []);
      setSecretWarning(Array.isArray(data.secret_warnings) && data.secret_warnings.length > 0);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not check this workflow");
    } finally {
      setBusy(false);
    }
  }

  function onSubmit(e: FormEvent) {
    e.preventDefault();
    void run();
  }

  return (
    <>
      <header className="page-bar">
        <h1>Check a workflow</h1>
        <p className="summary">Paste a GitHub Actions workflow to see wasted spend and a suggested change.</p>
      </header>
      <div className="page-body">
        <div className="tool-grid">
          <div className="card panel tool-col">
            <div className="panel-head">
              <span>Workflow</span>
              <div className="preset-row">
                <button type="button" className="btn btn-sm" onClick={() => { setYaml(YAML_PRESETS.macos_overkill); void run(YAML_PRESETS.macos_overkill); }}>macOS job</button>
                <button type="button" className="btn btn-sm" onClick={() => { setYaml(YAML_PRESETS.docker_pinned); void run(YAML_PRESETS.docker_pinned); }}>Docker build</button>
                <button type="button" className="btn btn-sm" onClick={() => { setYaml(YAML_PRESETS.micro_jobs); void run(YAML_PRESETS.micro_jobs); }}>Tiny jobs</button>
                <button type="button" className="btn btn-sm" onClick={() => { setYaml(YAML_PRESETS.secret_guard); void run(YAML_PRESETS.secret_guard); }}>Secret</button>
              </div>
            </div>
            <form onSubmit={onSubmit} style={{ display: "flex", flexDirection: "column", flex: 1 }}>
              <textarea
                className="editor"
                value={yaml}
                spellCheck={false}
                onChange={(e) => setYaml(e.target.value)}
                onKeyDown={(e) => {
                  if ((e.metaKey || e.ctrlKey) && e.key === "Enter") {
                    e.preventDefault();
                    void run();
                  }
                }}
              />
              <div className="panel-foot">
                <span className="muted">Ctrl+Enter</span>
                <button className="btn btn-primary" type="submit" disabled={busy}>
                  <FileSearch size={15} aria-hidden="true" />
                  {busy ? "Checking…" : "Check workflow"}
                </button>
              </div>
            </form>
          </div>
          <div className="card panel tool-col">
            <div className="panel-head">
              <span>Results</span>
              {findings ? (
                <div className="gate-pills">
                  {COMPILER_GATES.map((g, idx) => (
                    <motion.span
                      key={g}
                      className="gate-pill"
                      initial={{ opacity: 0, scale: 0.9 }}
                      animate={{ opacity: 1, scale: 1 }}
                      transition={{ duration: 0.2, delay: idx * 0.05 }}
                    >
                      <Check size={11} aria-hidden="true" />
                      {g}
                    </motion.span>
                  ))}
                </div>
              ) : null}
            </div>
            <div className="panel-body">
              {secretWarning ? <p className="warn-text">A hardcoded secret was detected and redacted from the output.</p> : null}
              {error ? <p className="danger-text">{error}</p> : null}
              {findings && !findings.length ? <p className="muted">No issues found across all 14 rules.</p> : null}
              {!findings && !error ? <p className="muted">Check a workflow to see what it wastes and how to fix it.</p> : null}
              {(findings || []).map((f, idx) => (
                <motion.article
                  key={f.id || f.rule_id}
                  initial={{ opacity: 0, y: 10 }}
                  animate={{ opacity: 1, y: 0 }}
                  transition={{ duration: 0.26, delay: idx * 0.05 }}
                >
                  <div className="result-head">
                    <strong>{displayTitle(f)}</strong>
                    <span className="money">{money(f.est_monthly_savings_usd)} / month</span>
                  </div>
                  <p className="muted" style={{ margin: "8px 0 12px" }}>{issueSummary(f)}</p>
                  <DiffView diffText={f.unified_diff_preview} workflowPath={f.workflow_path} onCopied={(msg) => showToast(msg)} />
                </motion.article>
              ))}
            </div>
          </div>
        </div>
      </div>
    </>
  );
}
