"use client";

import React, { useCallback } from "react";
import { motion, useMotionTemplate, useMotionValue } from "motion/react";
import { cn } from "@/lib/utils";

interface MagicCardProps {
  children: React.ReactNode;
  className?: string;
  spotlightColor?: string;
  borderGlow?: string;
}

export function MagicCard({
  children,
  className,
  spotlightColor = "rgba(255, 90, 31, 0.08)",
  borderGlow = "rgba(255, 90, 31, 0.35)",
}: MagicCardProps) {
  const mouseX = useMotionValue(-300);
  const mouseY = useMotionValue(-300);

  const handleMouseMove = useCallback(
    (e: React.MouseEvent<HTMLDivElement>) => {
      const rect = e.currentTarget.getBoundingClientRect();
      mouseX.set(e.clientX - rect.left);
      mouseY.set(e.clientY - rect.top);
    },
    [mouseX, mouseY],
  );

  const handleMouseLeave = useCallback(() => {
    mouseX.set(-300);
    mouseY.set(-300);
  }, [mouseX, mouseY]);

  const borderBg = useMotionTemplate`radial-gradient(260px circle at ${mouseX}px ${mouseY}px, ${borderGlow}, rgba(255,255,255,0.08) 70%)`;
  const innerGlow = useMotionTemplate`radial-gradient(260px circle at ${mouseX}px ${mouseY}px, ${spotlightColor}, transparent 75%)`;

  return (
    <div
      onMouseMove={handleMouseMove}
      onMouseLeave={handleMouseLeave}
      className={cn("group relative rounded-2xl p-px transition-transform duration-200 hover:-translate-y-0.5", className)}
    >
      <motion.div
        aria-hidden="true"
        className="pointer-events-none absolute inset-0 rounded-[inherit]"
        style={{ background: borderBg }}
      />
      <div className="relative flex h-full w-full flex-col overflow-hidden rounded-[calc(1rem-1px)] bg-[#131316]">
        <motion.div
          aria-hidden="true"
          className="pointer-events-none absolute inset-0 opacity-0 transition-opacity duration-300 group-hover:opacity-100"
          style={{ background: innerGlow }}
        />
        <div className="relative z-10 flex h-full flex-col">{children}</div>
      </div>
    </div>
  );
}
