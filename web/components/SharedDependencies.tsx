"use client";

import { useState } from "react";
import Link from "next/link";
import { ChevronDown, Network } from "lucide-react";
import { SourceAnchor } from "@/components/WorkflowChecks";
import { displayTitle, repoHref, workflowFile } from "@/lib/format";
import type { Finding, RepoView, SharedDependency } from "@/lib/types";

type Recurring = {
  title: string;
  kind: "Warning" | "Open patch";
  targets: Map<
    number,
    { name: string; href: string; label: string; count: number }
  >;
};

// Group by rule and repository. Several jobs in one repo count only once.
function recurringIssues(repos: Map<number, RepoView>, findings: Finding[]) {
  const groups = new Map<string, Recurring>();
  function add(
    id: number,
    key: string,
    title: string,
    kind: Recurring["kind"],
    anchor: string,
    label: string,
  ) {
    const repo = repos.get(id)?.repository;
    if (!repo?.is_enabled || repo.backfill_status === "scanning") return;
    const group = groups.get(key) ?? { title, kind, targets: new Map() };
    const target = group.targets.get(id);
    if (target) target.count++;
    else
      group.targets.set(id, {
        name: repo.full_name,
        href: repoHref(repo.full_name, anchor),
        label,
        count: 1,
      });
    groups.set(key, group);
  }

  for (const [id, rv] of repos) {
    for (const c of rv.validation_checks ?? []) {
      if (c.status !== "warn") continue;
      const loc = c.locations?.[0];
      add(
        id,
        c.id,
        c.title,
        "Warning",
        "#check-" + c.id,
        loc
          ? [workflowFile(loc.path), loc.job, loc.line && `line ${loc.line}`]
              .filter(Boolean)
              .join(" · ")
          : "Review check",
      );
    }
  }
  for (const f of findings) {
    if (f.status !== "open") continue;
    add(
      f.repo_id,
      f.rule_id,
      displayTitle(f),
      "Open patch",
      "/issues/" + encodeURIComponent(f.id),
      [workflowFile(f.workflow_path), f.job_id].filter(Boolean).join(" · "),
    );
  }
  return [...groups.values()]
    .filter((group) => group.targets.size >= 2)
    .sort(
      (a, b) =>
        Number(a.kind !== "Warning") - Number(b.kind !== "Warning") ||
        b.targets.size - a.targets.size ||
        a.title.localeCompare(b.title),
    );
}

export function SharedDependencies({
  items = [],
  repos,
  findings,
}: {
  items?: SharedDependency[];
  repos: Map<number, RepoView>;
  findings: Finding[];
}) {
  const [expanded, setExpanded] = useState(false);
  const [showRepeats, setShowRepeats] = useState(false);
  const repeats = recurringIssues(repos, findings);
  const recurring = repeats.length > 0 && (showRepeats || items.length === 0);
  const total = recurring ? repeats.length : items.length;
  if (!total) return null;
  const limit = expanded ? total : 3;
  return (
    <section className="card shared-deps">
      <div className="section-head">
        <h2>
          <Network size={16} />
          Across repositories
        </h2>
        {items.length > 0 && repeats.length > 0 ? (
          <div className="segment">
            {["Dependencies", "Repeated issues"].map((label, i) => (
              <button
                type="button"
                key={label}
                aria-pressed={recurring === (i === 1)}
                onClick={() => {
                  setShowRepeats(i === 1);
                  setExpanded(false);
                }}
              >
                {label}
              </button>
            ))}
          </div>
        ) : (
          <span>
            {recurring ? "Repeated issues" : "Shared actions and workflows"}
          </span>
        )}
      </div>
      {recurring
        ? repeats.slice(0, limit).map(({ title, kind, targets }) => (
            <details className="shared-item" key={kind + title}>
              <summary>
                <strong>{title}</strong>
                <span>{targets.size} repos</span>
                <ChevronDown size={15} />
                <small>{kind}</small>
              </summary>
              {[...targets.values()].map(({ name, href, label, count }) => (
                <div className="shared-caller" key={name}>
                  <Link href={href}>{name}</Link>
                  <span>
                    {label}
                    {count > 1 && ` +${count - 1} more`}
                  </span>
                </div>
              ))}
            </details>
          ))
        : items.slice(0, limit).map((item) => (
            <details className="shared-item" key={item.name + item.workflow}>
              <summary>
                <strong>
                  {item.name.split("/").map((part, i) => (
                    <span key={i}>
                      {i ? (
                        <>
                          /<wbr />
                        </>
                      ) : null}
                      {part}
                    </span>
                  ))}
                </strong>
                <span>
                  {item.repos} repos · {item.versions}{" "}
                  {item.versions === 1 ? "ref" : "refs"}
                </span>
                <ChevronDown size={15} />
                <small>
                  {item.inheriting_repos > 0 &&
                    `Secrets inherited in ${item.inheriting_repos} · `}
                  {item.unpinned_repos > 0
                    ? `No pin detected in ${item.unpinned_repos}`
                    : item.versions > 1
                      ? "Compare pinned versions"
                      : "Shared workflow"}
                </small>
              </summary>
              <p>
                {item.inheriting_repos > 0 &&
                  "Check which secrets each caller needs. "}
                {item.unpinned_repos > 0 &&
                  (item.workflow
                    ? "Verify each upstream commit before pinning the workflow. "
                    : "Check action lockfile coverage or verify the upstream commit before pinning. ")}
                {item.versions > 1
                  ? "Compare inputs and runner compatibility before aligning versions."
                  : "Test changes in each caller before rollout."}
              </p>
              {item.callers.map((caller, i) => {
                const repo = repos.get(caller.repo_id)?.repository;
                if (!repo) return null;
                return (
                  <div className="shared-caller" key={i}>
                    <Link href={repoHref(repo.full_name, "#workflow-checks")}>
                      {repo.full_name}
                    </Link>
                    <code title={caller.ref}>
                      @{caller.pinned ? caller.ref.slice(0, 12) : caller.ref}
                      {caller.inherits && " · inherits secrets"}
                    </code>
                    <SourceAnchor source={caller} repository={repo} />
                  </div>
                );
              })}
              {item.total > item.callers.length && (
                <p>
                  Showing {item.callers.length} of {item.total} calls.
                </p>
              )}
            </details>
          ))}
      {total > 3 && (
        <button className="scan-inline" onClick={() => setExpanded(!expanded)}>
          {expanded
            ? "Show fewer"
            : `Show all ${total} ${recurring ? "repeated issues" : "dependencies"}`}
        </button>
      )}
    </section>
  );
}
