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
