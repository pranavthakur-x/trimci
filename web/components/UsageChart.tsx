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
      totals.set(day.date, row);
    }
  const days = [...totals.values()].sort((a, b) => a.date.localeCompare(b.date));
  const total = days.reduce((sum, d) => sum + d[mode], 0);
  const count = days.reduce((sum, d) => sum + d.job_count, 0);
  const selected = totals.get(active);
  const max = Math.max(0.001, ...days.map((day) => day[mode]));
  const value = (n: number) => (mode === "cost" ? money(n) : n.toLocaleString("en-US") + " min");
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
              {selected && !selected.job_count ? "—" : value(selected ? selected[mode] : total)}
            </strong>
            <span>
              {selected ? label(selected) : "Last 14 days"} ·{" "}
              {selected && !selected.job_count
                ? "No samples"
                : `${selected?.job_count ?? count} sampled job${selected?.job_count === 1 ? "" : "s"}`}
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
                  (day.job_count ? `, ${value(day[mode])} across ${day.job_count} jobs` : ", no sampled jobs")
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
