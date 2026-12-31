"use client";

import { useMemo, useRef } from "react";
import { ChevronDown, FileCode2 } from "lucide-react";
import { money, money3 } from "@/lib/format";
import type { Projection, Scenario } from "@/lib/types";

export const defaultScenario: Scenario = {
  monthly_runs: 500,
  minutes_per_job: 4,
  public: false,
};

export function ScenarioFields({
  value,
  onChange,
  disabled,
}: {
  value: Scenario;
  onChange: (next: Scenario) => void;
  disabled: boolean;
}) {
  return (
    <fieldset className="scenario-controls" disabled={disabled}>
      <legend className="sr-only">Estimate assumptions</legend>
      <label>
        Repository
        <select
          className="input"
          value={value.public ? "public" : "private"}
          onChange={(e) =>
            onChange({ ...value, public: e.target.value === "public" })
          }
        >
          <option value="private">Private</option>
          <option value="public">Public</option>
        </select>
      </label>
      <label>
        Runs per month
        <input
          className="input"
          type="number"
          min={1}
          max={1000000}
          required
          value={value.monthly_runs || ""}
          onChange={(e) =>
            onChange({ ...value, monthly_runs: Number(e.target.value) })
          }
        />
      </label>
      <label>
        Billed minutes per job
        <input
          className="input"
          type="number"
          min={1}
          max={1440}
          required
          value={value.minutes_per_job || ""}
          onChange={(e) =>
            onChange({ ...value, minutes_per_job: Number(e.target.value) })
          }
        />
      </label>
    </fieldset>
  );
}

export function ProjectionDetails({
  projection,
  label = "Estimated runner cost",
}: {
  projection: Projection;
  label?: string;
}) {
  const jobs = projection.jobs || [];
  return (
    <details className="projection">
      <summary>
        <span>{label}</span>
        <strong>
          {projection.partial
            ? "Partial estimate"
            : money(projection.monthly_usd) + "/mo"}
        </strong>
        <ChevronDown size={15} />
      </summary>
      {jobs.map((j) => (
        <div key={j.job} className="projection-row">
          <div>
            <b>{j.job}</b>
            <span>
              {j.runner}
              {!j.excluded &&
                ` · ${money3(j.rate)}/min × ${j.copies} job${j.copies === 1 ? "" : "s"}`}
            </span>
          </div>
          <strong>{j.excluded || money(j.monthly_usd) + "/mo"}</strong>
        </div>
      ))}
      <p>
        Every priced job runs once per matrix combination, at the duration and
        frequency above. Excludes plan allowances, discounts and storage.{" "}
        <a
          href="https://docs.github.com/en/billing/reference/actions-runner-pricing"
          target="_blank"
          rel="noreferrer"
        >
          GitHub rates ↗
        </a>
      </p>
    </details>
  );
}

// Token coloring stays separate from the native input so editing, selection and undo remain native.
function yamlLine(line: string) {
  if (line.trimStart().startsWith("#"))
    return <span className="yaml-comment">{line}</span>;
  const parts = line.match(/^(\s*(?:-\s*)?)([\w.-]+)(:)(.*)$/);
  if (!parts) return line;
  return (
    <>
      {parts[1]}
      <span className="yaml-key">{parts[2]}</span>:
      <span className="yaml-value">{parts[4]}</span>
    </>
  );
}

export function WorkflowEditor({
  label,
  value,
  onChange,
  onRun,
  disabled,
  toolbar,
}: {
  label: string;
  value: string;
  onChange: (s: string) => void;
  onRun?: () => void;
  disabled?: boolean;
  toolbar?: React.ReactNode;
}) {
  const mirror = useRef<HTMLDivElement>(null);
  const lines = useMemo(() => value.split("\n"), [value]);
  const simple = lines.length > 1200 || value.length > 65536;
  return (
    <div className="source-box">
      <div className="source-head">
        <span>
          <FileCode2 size={16} />
          {label}
        </span>
        {toolbar}
      </div>
      <div className={simple ? "code-area simple" : "code-area"}>
        {!simple && (
          <div className="mirror" ref={mirror} aria-hidden="true">
            {lines.map((line, i) => (
              <div key={i}>
                <i>{i + 1}</i>
                {yamlLine(line)}
                {"\n"}
              </div>
            ))}
          </div>
        )}
        <textarea
          className="source-input"
          aria-label={label}
          placeholder="Paste a GitHub Actions workflow here…"
          spellCheck={false}
          wrap="off"
          autoCapitalize="off"
          autoCorrect="off"
          onScroll={(e) => {
            if (mirror.current) {
              mirror.current.scrollTop = e.currentTarget.scrollTop;
              mirror.current.scrollLeft = e.currentTarget.scrollLeft;
            }
          }}
          disabled={disabled}
          value={value}
          onChange={(e) => onChange(e.target.value)}
          onKeyDown={(e) => {
            if ((e.metaKey || e.ctrlKey) && e.key === "Enter") {
              e.preventDefault();
              onRun?.();
            }
          }}
        />
      </div>
      <div className="source-foot">
        <span>{value ? lines.length : 0} lines</span>
        <span>YAML</span>
      </div>
    </div>
  );
}
