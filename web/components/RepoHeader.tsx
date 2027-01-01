"use client";

import Link from "next/link";
import {
  Activity,
  CircleDollarSign,
  Database,
  ListTodo,
} from "lucide-react";
import { motion } from "motion/react";
import { SPRING_SNAPPY } from "./MotionPrimitives";
import {
  confirmedSavings,
  money,
  openIssueCount,
  possibleSavings,
  repoHref,
  splitRepo,
} from "@/lib/format";
import type { Dashboard, RepoView } from "@/lib/types";

export function RepoHeader({
  dash,
  rv,
  tab,
}: {
  dash: Dashboard;
  rv: RepoView;
  tab: "issues" | "savings" | "cache" | "investigate";
}) {
  const { owner, name } = splitRepo(rv.repository.full_name);
  const open = openIssueCount(dash, rv.repository.id);
  const checks =
    rv.validation_checks?.filter((c) => c.status !== "pass").length ?? 0;
  const possible = possibleSavings(dash, rv.repository.id);
  const confirmed = confirmedSavings(dash, rv.repository.id);

  const tabs = [
    {
      key: "issues" as const,
      label: "Issues",
      href: repoHref(rv.repository.full_name),
      icon: ListTodo,
      count: open + checks,
    },
    {
      key: "investigate" as const,
      label: "Performance",
      href: repoHref(rv.repository.full_name, "/investigate"),
      icon: Activity,
    },
    {
      key: "savings" as const,
      label: "Savings",
      href: repoHref(rv.repository.full_name, "/savings"),
      icon: CircleDollarSign,
    },
    {
      key: "cache" as const,
      label: "Cache",
      href: repoHref(rv.repository.full_name, "/cache"),
      icon: Database,
    },
  ];

  return (
    <header className="page-bar">
      <nav className="crumbs">
        <Link href="/app">Overview</Link>
        <span>/</span>
        <span>{owner}</span>
      </nav>
      <div className="page-title">
        <h1>{name}</h1>
      </div>
      <div className="meta-line">
        {rv.workflow_count != null && (
          <span>
            <strong>{rv.workflow_count}</strong>{" "}
            {rv.workflow_count === 1 ? "workflow" : "workflows"}
          </span>
        )}
        <span>
          <strong>{open}</strong> {open === 1 ? "open issue" : "open issues"}
        </span>
        {checks > 0 && (
          <Link href={repoHref(rv.repository.full_name, "#workflow-checks")}>
            <strong>{checks}</strong> {checks === 1 ? "check" : "checks"} to
            review
          </Link>
        )}
        {possible > 0 && (
          <span>
            <strong>{money(possible)}</strong> estimated savings / mo
          </span>
        )}
        {dash.realized_savings?.some((s) => s.repo_id === rv.repository.id) && (
          <span>
            <strong>{money(confirmed)}</strong> projected / mo
          </span>
        )}
      </div>
      <nav className="tabs" aria-label="Repository">
        {tabs.map((item) => {
          const Icon = item.icon;
          const isCurrent = tab === item.key;
          return (
            <Link
              key={item.key}
              className="tab"
              href={item.href}
              aria-current={isCurrent ? "page" : undefined}
            >
              <Icon size={15} aria-hidden="true" />
              {item.label}
              {typeof item.count === "number" ? (
                <span
                  className={`count-chip${item.count === 0 ? " is-zero" : ""}`}
                >
                  {item.count}
                </span>
              ) : null}
              {isCurrent ? (
                <motion.span
                  layoutId="repo-tab-underline"
                  className="tab-underline"
                  transition={SPRING_SNAPPY}
                />
              ) : null}
            </Link>
          );
        })}
      </nav>
    </header>
  );
}
