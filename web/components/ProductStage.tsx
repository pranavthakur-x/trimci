"use client";

import { useState } from "react";
import { ArrowUpRight, Check, ChevronDown, Copy, FileCode2, GitBranch, TrendingDown } from "lucide-react";
import Link from "next/link";
import { GitHubMark } from "./Brand";
import { money } from "@/lib/format";

// A transparent example of the runner-only model. Keep the two rates in sync with internal/pricing.
const MAC = 0.062;
const LINUX = 0.006;
const minutes = 4;
const lines = [
  ["", "jobs:"],
  ["", "  build:"],
  ["-", "    runs-on: macos-latest"],
  ["+", "    runs-on: ubuntu-latest"],
  ["", "    steps:"],
  ["", "      - uses: actions/checkout@v4"],
  ["", "        with:"],
  ["", "          fetch-depth: 0"],
];

export function ProductStage() {
  const [runs, setRuns] = useState(500);
  const [copy, setCopy] = useState("Copy change");
  const before = runs * minutes * MAC;
  const after = runs * minutes * LINUX;

  async function copyLine() {
    try {
      await navigator.clipboard.writeText("    runs-on: ubuntu-latest");
      setCopy("Copied");
    } catch {
      setCopy("Copy unavailable");
    }
    window.setTimeout(() => setCopy("Copy change"), 1800);
  }

  return (
    <section className="example-frame" id="example" aria-label="Interactive sample workflow review">
      <div className="example-surface">
        <div className="example-bar">
          <div className="sample-repo">
            <GitHubMark size={21} />
            <span>acme</span>
            <b>/</b>
            <strong>web-app</strong>
            <span className="sample-branch">
              <GitBranch size={13} /> main
            </span>
          </div>
          <span className="sample-stamp">Example review</span>
        </div>
        <div className="example-content">
          <div className="example-cost">
            <div className="sample-label">
              <TrendingDown size={17} />
              Estimated savings
            </div>
            <p className="sample-amount" aria-live="polite">
              {money(before - after)}
              <span>/mo</span>
            </p>
            {[
              [before, "macOS"],
              [after, "Linux"],
            ].map(([cost, label]) => (
              <div className="sample-comparison" key={label}>
                <span>{label}</span>
                <div>
                  <i style={{ width: `${(Number(cost) / before) * 100}%` }} />
                </div>
                <strong>{money(Number(cost))}</strong>
              </div>
            ))}
            <div className="sample-assumptions">
              <label>
                <select
                  aria-label="Example monthly workflow runs"
                  value={runs}
                  onChange={(e) => setRuns(Number(e.target.value))}
                >
                  {[100, 250, 500, 1000, 2500].map((n) => (
                    <option key={n} value={n}>
                      {n.toLocaleString("en-US")} runs/mo
                    </option>
                  ))}
                </select>
                <ChevronDown size={13} />
              </label>
              <span>× {minutes} min per run</span>
            </div>
          </div>
          <div className="example-fix">
            <div className="sample-file">
              <FileCode2 size={16} />
              <span>
                .github/workflows/<strong>ci.yml</strong>
              </span>
              <button type="button" onClick={() => void copyLine()} aria-label={copy} title={copy}>
                {copy === "Copied" ? <Check size={15} /> : <Copy size={15} />}
                {copy !== "Copy change" ? copy : null}
              </button>
            </div>
            <div className="sample-lines">
              {lines.map(([sign, code], i) => {
                const [key, value] = code.split(":");
                return (
                  <div key={i} data-sign={sign}>
                    <b>{[4, 5, 6, 6, 7, 8, 9, 10][i]}</b>
                    <i>{sign || " "}</i>
                    <code>
                      <span>{key}</span>:{value}
                    </code>
                  </div>
                );
              })}
            </div>
          </div>
        </div>
        <div className="example-foot">
          <p>Private repository rates. Check that the build works on Linux before switching.</p>
          <Link href={`/audit?example=macos_overkill&runs=${runs}`}>
            Run this example <ArrowUpRight size={15} />
          </Link>
        </div>
      </div>
    </section>
  );
}
