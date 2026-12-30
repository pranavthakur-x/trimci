"use client";

import { useEffect, useState } from "react";
import { Check, GitPullRequest } from "lucide-react";
import { AnimatePresence, motion } from "motion/react";
import { NumberTicker, SPRING_SNAPPY } from "./MotionPrimitives";
import { BorderBeam } from "./ui/border-beam";

const SCENARIOS = [
  {
    id: "runner",
    label: "Wrong runner",
    file: ".github/workflows/frontend-ci.yml",
    saveMonthly: 164.3,
    minsSaved: 1840,
    badge: "CI checked · 71% faster",
    diff: [
      { kind: "hunk", text: "@@ -6,5 +6,5 @@ jobs:" },
      { kind: "ctx", text: "   frontend-ci:" },
      { kind: "del", text: "-    runs-on: macos-latest # copied from mobile repo" },
      { kind: "add", text: "+    runs-on: ubuntu-latest # copied from mobile repo" },
      { kind: "add", text: "+    timeout-minutes: 20" },
    ],
  },
  {
    id: "duplicate",
    label: "Duplicate runs",
    file: ".github/workflows/ci.yml",
    saveMonthly: 68.4,
    minsSaved: 920,
    badge: "Draft PR #214 · quiet",
    diff: [
      { kind: "hunk", text: "@@ -3,3 +3,7 @@ on: [pull_request]" },
      { kind: "add", text: "+ concurrency:" },
      { kind: "add", text: "+   group: ${{ github.workflow }}-${{ github.ref }}" },
      { kind: "add", text: "+   cancel-in-progress: ${{ github.event_name == 'pull_request' }}" },
      { kind: "ctx", text: " jobs:" },
    ],
  },
  {
    id: "cache",
    label: "Missing cache",
    file: ".github/workflows/container.yml",
    saveMonthly: 94.8,
    minsSaved: 1120,
    badge: "CI checked · 58% faster",
    diff: [
      { kind: "hunk", text: "@@ -11,4 +11,8 @@" },
      { kind: "add", text: "+      - name: Set up Docker Buildx" },
      { kind: "add", text: "+        uses: docker/setup-buildx-action@v3" },
      { kind: "ctx", text: "       - uses: docker/build-push-action@v6" },
      { kind: "add", text: "+          cache-from: type=gha" },
      { kind: "add", text: "+          cache-to: type=gha,mode=max" },
    ],
  },
];

export function ProductStage() {
  const [activeIdx, setActiveIdx] = useState(0);
  const [paused, setPaused] = useState(false);

  useEffect(() => {
    if (paused) return;
    if (window.matchMedia("(prefers-reduced-motion: reduce)").matches) return;
    const id = window.setInterval(() => {
      setActiveIdx((n) => (n + 1) % SCENARIOS.length);
    }, 3800);
    return () => window.clearInterval(id);
  }, [paused]);

  const current = SCENARIOS[activeIdx];

  return (
    <div
      className="relative overflow-hidden rounded-2xl border border-white/10 bg-[#121215] shadow-[0_24px_80px_-24px_rgba(0,0,0,0.85)]"
      onMouseEnter={() => setPaused(true)}
      onMouseLeave={() => setPaused(false)}
    >
      <BorderBeam size={140} duration={9} colorFrom="#ff5a1f" colorTo="#fb923c" borderWidth={1.2} />

      {/* Top Interactive Bar */}
      <div className="flex flex-wrap items-center justify-between gap-3 border-b border-white/8 px-4 py-3 sm:px-5">
        <div className="flex items-center gap-1 rounded-lg border border-white/8 bg-[#0b0b0c] p-1" role="tablist">
          {SCENARIOS.map((sc, idx) => {
            const isOn = idx === activeIdx;
            return (
              <button
                key={sc.id}
                type="button"
                role="tab"
                aria-selected={isOn}
                onClick={() => setActiveIdx(idx)}
                className={`relative rounded-md px-3 py-1.5 text-[12.5px] font-medium transition-colors ${
                  isOn ? "text-zinc-50" : "text-zinc-400 hover:text-zinc-200"
                }`}
              >
                {isOn ? (
                  <motion.span
                    layoutId="hero-scenario-pill"
                    className="absolute inset-0 rounded-md border border-white/10 bg-zinc-800/90"
                    transition={SPRING_SNAPPY}
                  />
                ) : null}
                <span className="relative z-10">{sc.label}</span>
              </button>
            );
          })}
        </div>

        <div className="flex items-center gap-3 font-mono text-xs">
          <span className="inline-flex items-center gap-1.5 rounded-full border border-emerald-400/25 bg-emerald-400/10 px-2.5 py-1 font-semibold text-emerald-300">
            -<NumberTicker value={current.saveMonthly} prefix="$" suffix="/mo" decimals={2} />
          </span>
          <span className="text-zinc-400">
            <NumberTicker value={current.minsSaved} suffix=" min/mo" />
          </span>
        </div>
      </div>

      {/* File Header */}
      <div className="flex items-center justify-between border-b border-white/6 bg-[#0d0d10] px-5 py-2.5 text-xs">
        <span className="inline-flex items-center gap-2 font-mono text-zinc-300">
          <GitPullRequest size={13} className="text-[#ff5a1f]" aria-hidden="true" />
          {current.file}
        </span>
        <span className="inline-flex items-center gap-1.5 font-mono text-[11.5px] text-emerald-400">
          <Check size={12} aria-hidden="true" />
          {current.badge}
        </span>
      </div>

      {/* Animated Diff Body */}
      <div className="min-h-[172px] bg-[#0a0a0c] py-3">
        <AnimatePresence mode="wait">
          <motion.div
            key={current.id}
            initial={{ opacity: 0, y: 5 }}
            animate={{ opacity: 1, y: 0 }}
            exit={{ opacity: 0, y: -5 }}
            transition={{ duration: 0.18, ease: [0.16, 1, 0.3, 1] }}
            className="flex flex-col"
          >
            {current.diff.map((line, i) => (
              <code
                key={`${current.id}-${i}`}
                className={`block overflow-x-auto whitespace-pre px-5 py-0.5 font-mono text-[12.5px] leading-6 ${
                  line.kind === "add"
                    ? "bg-emerald-500/12 text-emerald-300"
                    : line.kind === "del"
                      ? "bg-rose-500/12 text-rose-300"
                      : line.kind === "hunk"
                        ? "text-zinc-500"
                        : "text-zinc-400"
                }`}
              >
                {line.text}
              </code>
            ))}
          </motion.div>
        </AnimatePresence>
      </div>
    </div>
  );
}
