import type { NextConfig } from "next";
import { PHASE_DEVELOPMENT_SERVER } from "next/constants";

export default function nextConfig(phase: string): NextConfig {
  return {
    reactStrictMode: true,
    outputFileTracingRoot: process.cwd(),
    devIndicators: false,
    distDir: phase === PHASE_DEVELOPMENT_SERVER ? ".next-dev" : ".next",
    async redirects() {
      return [
        { source: "/register", destination: "/login", permanent: false },
        { source: "/compare", destination: "/audit", permanent: false },
      ];
    },
  };
}
