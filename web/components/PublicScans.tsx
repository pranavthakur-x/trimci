"use client";

import type { Dependency } from "./ScanHistory";
import Link from "next/link";
import { useEffect, useState } from "react";
import { api } from "@/lib/api";
import type { Goal, JobRow, Report } from "./WorkflowEvidence";
import styles from "./WorkflowEvidence.module.css";

export type Scan = {
  scan_id: string;
  state: "queued" | "running" | "failed" | "partial" | "complete" | "cancelled";
  created_at: string;
  repository: string;
  auto_goal?: Goal;
  auto_state?: "running" | "skipped" | "failed" | "completed";
  stage?: string;
  verified_at?: string;
  retry_at?: string;
  message?: string;
  discovered: number;
  attempts: number;
  workflows?: {
    path: string;
    dependencies?: Dependency[];
    reports: Record<Goal, Report>;
    checks?: string[];
    jobs?: JobRow[];
  }[];
};

type Receipt = Pick<Scan, "scan_id" | "state" | "repository">;

export function startScan(repo: string, auto_goal?: Goal) {
  return api<Receipt>("/api/v2/scans", {
    method: "POST",
    headers: { "Idempotency-Key": crypto.randomUUID() },
    body: JSON.stringify({ source: "public", repo, auto_goal }),
  });
}

export function RecentScans() {
  const [scans, setScans] = useState<Scan[]>([]);
  useEffect(() => {
    const controller = new AbortController();
    api<Scan[]>("/api/v2/scans", { signal: controller.signal })
      .then(setScans)
      .catch(() => setScans([]));
    return () => controller.abort();
  }, []);
  if (!scans.length) return null;
  return (
    <section className={`card ${styles.panel}`}>
      <div className={styles.header}>
        <h2>Public scans</h2>
        <small>Read-only · Last 24 hours</small>
      </div>
      {scans.map(scan => (
        <Link className={styles.row} key={scan.scan_id} href={"/app/scans/" + scan.scan_id}>
          <strong>{scan.repository} ↗</strong>
          <span>{new Date(scan.created_at).toLocaleString()} · {scan.state}</span>
        </Link>
      ))}
    </section>
  );
}
