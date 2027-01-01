"use client";

import Link from "next/link";
import { useEffect, useState } from "react";
import { api } from "@/lib/api";

export type Dependency = { name: string; ref: string; pinned: boolean; inherits: boolean };
type Context = {
  history: { scan_id: string; created_at: string; trusted: number; attempts: number; jobs: number }[];
  consumers: { repository: string; path: string; dependency: Dependency }[];
};

function reference(item: Dependency) {
  return `${item.name}@${item.ref} · ${item.pinned ? "pinned" : "moving ref"}${item.inherits ? " · inherits secrets" : ""}`;
}

export function ScanHistory({ path, dependencies }: { path: string; dependencies?: Dependency[] }) {
  const [data, setData] = useState<Context>();
  const [error, setError] = useState(false);
  useEffect(() => {
    const controller = new AbortController();
    api<Context>(path, { signal: controller.signal, cache: "no-store" })
      .then(setData)
      .catch(() => { if (!controller.signal.aborted) setError(true); });
    return () => controller.abort();
  }, [path]);
  return (
    <details>
      <summary>Scan history and reusable workflows</summary>
      <p>Based on the ten most recent public scans with current access. Samples may overlap. Default-branch references do not establish which revision ran.</p>
      {dependencies?.map((item, i) => <p key={i}>Calls {reference(item)}</p>)}
      {error && <p role="alert">History unavailable. Refresh to check access.</p>}
      {data?.consumers.map((item, i) => <p key={i}>Called by {item.repository} · {item.path} · {reference(item.dependency)}</p>)}
      {data?.history.map(item => <p key={item.scan_id}><Link href={"/app/scans/" + item.scan_id}>{new Date(item.created_at).toLocaleString()}</Link> · {item.trusted} of {item.attempts} same-repository attempts · {item.jobs} jobs</p>)}
      {data && !data.history.length && !data.consumers.length && <p>No earlier samples or callers in the verified scans.</p>}
    </details>
  );
}
