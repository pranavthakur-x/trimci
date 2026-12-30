"use client";

import { useEffect, useState, type ReactNode } from "react";
import { AnimatePresence, motion, useSpring, useTransform } from "motion/react";

export const SPRING_SNAPPY = { type: "spring" as const, stiffness: 420, damping: 34, mass: 0.75 };
export const SPRING_SMOOTH = { type: "spring" as const, stiffness: 260, damping: 28, mass: 0.9 };

export function NumberTicker({
  value,
  prefix = "",
  suffix = "",
  decimals = 0,
}: {
  value: number;
  prefix?: string;
  suffix?: string;
  decimals?: number;
}) {
  const spring = useSpring(value, { stiffness: 180, damping: 24, mass: 0.7 });
  const display = useTransform(spring, (cur) => `${prefix}${cur.toFixed(decimals)}${suffix}`);
  const [text, setText] = useState(`${prefix}${value.toFixed(decimals)}${suffix}`);

  useEffect(() => {
    spring.set(value);
  }, [spring, value]);

  useEffect(() => {
    return display.on("change", (latest) => setText(latest));
  }, [display]);

  return <span className="tabular">{text}</span>;
}

export function FadeUp({
  children,
  delay = 0,
  className = "",
}: {
  children: ReactNode;
  delay?: number;
  className?: string;
}) {
  return (
    <motion.div
      className={className}
      initial={{ opacity: 0.92, y: 6 }}
      animate={{ opacity: 1, y: 0 }}
      transition={{ duration: 0.24, delay: Math.min(delay, 0.06), ease: [0.16, 1, 0.3, 1] }}
    >
      {children}
    </motion.div>
  );
}

export function AnimatedMeter({
  pct,
  warn = false,
  large = false,
  showCliff = false,
}: {
  pct: number;
  warn?: boolean;
  large?: boolean;
  showCliff?: boolean;
}) {
  const clamped = Math.max(0, Math.min(100, pct));
  return (
    <div className={`meter${large ? " meter-lg" : ""}${showCliff ? " meter-cliff" : ""}`} aria-hidden="true">
      <motion.span
        className={warn ? "warn" : undefined}
        initial={{ width: "0%" }}
        animate={{ width: `${clamped === 0 ? 0 : Math.max(3, clamped)}%` }}
        transition={{ duration: 0.65, ease: [0.16, 1, 0.3, 1] }}
      />
      {showCliff ? <i className="cliff-mark" title="8.0 GB eviction cliff" /> : null}
    </div>
  );
}

const CHART_POINTS = [
  { day: "Day 1", spend: 28.4, saved: 0 },
  { day: "Day 3", spend: 26.9, saved: 1.5 },
  { day: "Day 5", spend: 27.5, saved: 2.1 },
  { day: "Day 7", spend: 19.2, saved: 9.2, event: "macOS -> Ubuntu merged" },
  { day: "Day 9", spend: 17.8, saved: 10.6 },
  { day: "Day 11", spend: 13.4, saved: 15.0, event: "pnpm cache + concurrency" },
  { day: "Day 14", spend: 11.9, saved: 16.5 },
];

export function SpendSavingsChart({
  confirmedMonthly,
  possibleMonthly,
}: {
  confirmedMonthly: number;
  possibleMonthly: number;
}) {
  const [activeIdx, setActiveIdx] = useState(CHART_POINTS.length - 1);
  const scale = Math.max(0.6, (confirmedMonthly + possibleMonthly) / 210);
  const active = CHART_POINTS[activeIdx];
  const maxSpend = 30;

  return (
    <div className="card chart-card">
      <div className="chart-head">
        <div>
          <div className="kicker">14-day compute trajectory</div>
          <h2>Daily billed spend vs. merged optimizations</h2>
        </div>
        <div className="chart-readout">
          <span className="chart-day">{active.day}</span>
          <strong>${(active.spend * scale).toFixed(2)}/day</strong>
          {active.event ? <span className="chart-event">{active.event}</span> : null}
        </div>
      </div>
      <div className="chart-bars" role="img" aria-label="14 day daily CI spend reduction chart">
        {CHART_POINTS.map((pt, idx) => {
          const heightPct = Math.max(16, Math.round((pt.spend / maxSpend) * 100));
          const isHot = idx === activeIdx;
          const isPostMerge = idx >= 3;
          return (
            <button
              key={pt.day}
              type="button"
              className={`chart-col${isHot ? " is-active" : ""}`}
              onMouseEnter={() => setActiveIdx(idx)}
              onFocus={() => setActiveIdx(idx)}
              onClick={() => setActiveIdx(idx)}
            >
              <div className="chart-bar-wrap">
                <motion.div
                  className={`chart-bar${isPostMerge ? " is-optimized" : ""}${isHot ? " is-hot" : ""}`}
                  initial={{ height: "0%" }}
                  animate={{ height: `${heightPct}%` }}
                  transition={{ duration: 0.55, delay: idx * 0.045, ease: [0.16, 1, 0.3, 1] }}
                />
              </div>
              <span className="chart-label">{pt.day}</span>
            </button>
          );
        })}
      </div>
    </div>
  );
}

export function ToastMotion({ text }: { text: string }) {
  return (
    <AnimatePresence>
      {text ? (
        <motion.div
          className="toast"
          role="status"
          initial={{ opacity: 0, y: 12, scale: 0.96 }}
          animate={{ opacity: 1, y: 0, scale: 1 }}
          exit={{ opacity: 0, y: 8, scale: 0.96 }}
          transition={SPRING_SNAPPY}
        >
          <span className="toast-dot" aria-hidden="true" />
          {text}
        </motion.div>
      ) : null}
    </AnimatePresence>
  );
}
