"use client";

import {
  AlertTriangle,
  Check,
  ChevronDown,
  CircleDashed,
  Copy,
  ShieldCheck,
} from "lucide-react";
import { useWorkspace } from "@/components/WorkspaceProvider";
import { workflowFile } from "@/lib/format";
import type { Repository, SourceLocation, ValidationCheck } from "@/lib/types";

export function SourceAnchor({
  source,
  repository,
}: {
  source: SourceLocation;
  repository?: Repository;
}) {
  const label = [
    workflowFile(source.path),
    source.job,
    source.line && `line ${source.line}`,
  ]
    .filter(Boolean)
    .join(" · ");
  if (!repository?.default_branch || source.path.includes("[REDACTED"))
    return <span>{label}</span>;
  const path = [
    repository.full_name,
    "blob",
    repository.default_branch,
    source.path,
  ]
    .flatMap((v) => v.split("/").map(encodeURIComponent))
    .join("/");
  return (
    <a
      href={`https://github.com/${path}${source.line ? "#L" + source.line : ""}`}
      target="_blank"
      rel="noreferrer"
      title="Open current default branch on GitHub"
    >
      {label}
    </a>
  );
}

export function WorkflowChecks({
  checks,
  stacks,
  repository,
}: {
  checks?: ValidationCheck[];
  stacks?: string[];
  repository?: Repository;
}) {
  const { showToast } = useWorkspace();
  if (!checks?.length) return null;
  const signals = checks.filter((c) => c.status === "pass");
  const actions = checks.filter((c) => c.status !== "pass");
  async function copy(snippet: string) {
    try {
      await navigator.clipboard.writeText(snippet);
      showToast("YAML copied");
    } catch {
      showToast("Could not copy YAML");
    }
  }
  return (
    <section className="card repo-validation-card" id="workflow-checks">
      <div className="repo-validation-head">
        <div className="repo-validation-title-group">
          <h2>
            <ShieldCheck size={16} />
            {repository ? "Repository checks" : "Workflow checks"}
          </h2>
          <div className="stack-chips">
            {stacks?.map((s) => (
              <span key={s} className="stack-chip">
                {s}
              </span>
            ))}
          </div>
        </div>
        <span className="repo-validation-score">
          {actions.length} to review
        </span>
      </div>
      {signals.length > 0 && (
        <div className="passing-strip">
          <span className="signal-caption">Found in YAML</span>
          {signals.map((c) => (
            <span key={c.id} className="passing-chip" title={c.detail}>
              <Check size={12} /> {c.title}
            </span>
          ))}
        </div>
      )}
      <div className="repo-validation-list">
        {actions.map((c) => (
          <div
            key={c.id}
            id={`check-${c.id}`}
            className={`repo-validation-row is-${c.status}`}
          >
            <span className="repo-validation-icon" aria-hidden>
              {c.status === "warn" ? (
                <AlertTriangle size={15} />
              ) : (
                <CircleDashed size={15} />
              )}
            </span>
            <div className="repo-validation-body">
              <div className="repo-validation-heading">
                <strong>{c.title}</strong>
                <span className="validation-std-pill">{c.standard}</span>
              </div>
              <p>{c.detail}</p>
              {c.locations?.length ? (
                <div className="check-locations">
                  <SourceAnchor
                    source={c.locations[0]}
                    repository={repository}
                  />
                  {(c.count ?? 0) > 1 && <span>+{c.count! - 1} more</span>}
                </div>
              ) : null}
              {(c.verify || c.yaml_snippet) && (
                <details className="check-steps">
                  <summary>
                    {c.yaml_snippet ? "Verify & view YAML" : "How to verify"}{" "}
                    <ChevronDown size={13} />
                  </summary>
                  {c.locations?.slice(1).map((loc, index) => (
                    <div className="check-locations" key={index}>
                      <SourceAnchor source={loc} repository={repository} />
                    </div>
                  ))}
                  {(c.count ?? 0) > (c.locations?.length ?? 0) && (
                    <p>Showing the first {c.locations?.length} locations.</p>
                  )}
                  <p>{c.verify}</p>
                  {c.yaml_snippet && (
                    <div className="validation-yaml-box">
                      <pre>
                        <code>{c.yaml_snippet}</code>
                      </pre>
                      <button
                        type="button"
                        className="btn btn-sm"
                        onClick={() => void copy(c.yaml_snippet!)}
                      >
                        <Copy size={12} /> Copy
                      </button>
                    </div>
                  )}
                </details>
              )}
            </div>
          </div>
        ))}
      </div>
      <p className="validation-scope">
        Static checks on {repository ? "synced workflows" : "this file"} only.
        Confirm behavior in a real run.
      </p>
    </section>
  );
}
