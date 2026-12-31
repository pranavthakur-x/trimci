"use client";

import { useState } from "react";
import { Activity } from "lucide-react";
import { money } from "@/lib/format";
import type { RepoView, UsageDay } from "@/lib/types";

const label = (day: UsageDay) =>
  new Date(day.date + "T00:00:00Z").toLocaleDateString("en-US", {
    month: "short",
    day: "numeric",
    timeZone: "UTC",
  });

export function UsageChart({ repos }: { repos: RepoView[] }) {
  const [mode, setMode] = useState<"cost" | "minutes">("cost");
  const [active, setActive] = useState("");
  const totals = new Map<string, UsageDay>();
  for (const repo of repos)
    for (const day of repo.usage || []) {
      const row = totals.get(day.date) || { date: day.date, cost: 0, minutes: 0, job_count: 0 };
      row.cost += day.cost;
      row.minutes += day.minutes;
      row.job_count += day.job_count;
      row.unknown_rate_jobs = (row.unknown_rate_jobs || 0) + (day.unknown_rate_jobs || 0);
      totals.set(day.date, row);
    }
  const days = [...totals.values()].sort((a, b) => a.date.localeCompare(b.date));
  const total = days.reduce((sum, d) => sum + d[mode], 0);
  const count = days.reduce((sum, d) => sum + d.job_count, 0);
  const unknown = days.reduce((sum, d) => sum + (d.unknown_rate_jobs || 0), 0);
  const selected = totals.get(active);
  const max = Math.max(0.001, ...days.map((day) => day[mode]));
  const value = (n: number, jobs: number, unknownJobs: number) => {
    if (mode === "minutes") return n.toLocaleString("en-US") + " min";
    if (unknownJobs >= jobs && jobs > 0) return "Unknown";
    return unknownJobs > 0 ? `${money(n)} known subtotal` : money(n);
  };
  const unknownLabel = (n: number) =>
    n > 0 && mode === "cost" ? ` · ${n} job${n === 1 ? "" : "s"} with unknown rate` : "";
  return (
    <section className="card usage-card">
      <div className="usage-heading">
        <h2>
          <Activity size={17} />
          Runner usage
        </h2>
        <div className="segment" aria-label="Runner usage metric">
          <button type="button" aria-pressed={mode === "cost"} onClick={() => setMode("cost")}>
            Cost
          </button>
          <button type="button" aria-pressed={mode === "minutes"} onClick={() => setMode("minutes")}>
            Minutes
          </button>
        </div>
      </div>
      {count > 0 ? (
        <>
          <div className="usage-figure">
            <strong>
              {selected && !selected.job_count ? "—" : value(selected ? selected[mode] : total, selected?.job_count ?? count, selected?.unknown_rate_jobs ?? unknown)}
            </strong>
            <span>
              {selected ? label(selected) : "Last 14 days"} ·{" "}
              {selected && !selected.job_count
                ? "No samples"
                : `${selected?.job_count ?? count} sampled job${(selected?.job_count ?? count) === 1 ? "" : "s"}${unknownLabel(selected?.unknown_rate_jobs ?? unknown)}`}
            </span>
          </div>
          <div className="usage-plot" onMouseLeave={() => setActive("")}>
            {days.map((day, i) => (
              <button
                key={day.date}
                className={active === day.date ? "selected" : ""}
                type="button"
                aria-label={
                  label(day) +
                  (day.job_count ? `, ${value(day[mode], day.job_count, day.unknown_rate_jobs || 0)} across ${day.job_count} jobs${unknownLabel(day.unknown_rate_jobs || 0)}` : ", no sampled jobs")
                }
                onFocus={() => setActive(day.date)}
                onBlur={() => setActive("")}
                onMouseEnter={() => setActive(day.date)}
                onClick={() => setActive(day.date)}
              >
                <span className="usage-slot">
                  <i
                    style={{ height: `${Math.max(day.job_count ? 3 : 1, (100 * day[mode]) / max)}%` }}
                    data-empty={!day.job_count}
                  />
                </span>
                <small>{i % 3 === 0 ? label(day) : ""}</small>
              </button>
            ))}
          </div>
        </>
      ) : (
        <div className="empty-inline">
          No billed jobs were sampled in the last 14 days. Workflow checks are still available.
        </div>
      )}
    </section>
  );
}
