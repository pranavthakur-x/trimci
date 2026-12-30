"use client";

import { useMemo, useState } from "react";
import { Check, Copy, Download } from "lucide-react";
import { AnimatePresence, motion } from "motion/react";
import { workflowFile } from "@/lib/format";

type Row = {
  kind: "hunk" | "add" | "del" | "ctx";
  oldNum: string;
  newNum: string;
  sign: string;
  text: string;
  highlight?: [number, number];
};

function parseDiff(diffText: string): Row[] {
  const rawLines = diffText.replace(/\r\n/g, "\n").split("\n");
  if (rawLines[rawLines.length - 1] === "") rawLines.pop();

  const marks = new Map<number, [number, number]>();
  for (let i = 0; i < rawLines.length; ) {
    if (!rawLines[i].startsWith("-") || rawLines[i].startsWith("--- ")) {
      i++;
      continue;
    }
    let d = i;
    while (d < rawLines.length && rawLines[d].startsWith("-") && !rawLines[d].startsWith("--- ")) d++;
    let a = d;
    while (a < rawLines.length && rawLines[a].startsWith("+") && !rawLines[a].startsWith("+++ ")) a++;
    const pairs = Math.min(d - i, a - d);
    for (let k = 0; k < pairs; k++) {
      const del = rawLines[i + k].slice(1);
      const add = rawLines[d + k].slice(1);
      let p = 0;
      while (p < del.length && p < add.length && del[p] === add[p]) p++;
      let s = 0;
      while (s < del.length - p && s < add.length - p && del[del.length - 1 - s] === add[add.length - 1 - s]) s++;
      if (p + s < Math.max(del.length, add.length)) {
        marks.set(i + k, [p, s]);
        marks.set(d + k, [p, s]);
      }
    }
    i = a > d ? a : d;
  }

  let oldNum = 0;
  let newNum = 0;
  const rows: Row[] = [];
  for (let idx = 0; idx < rawLines.length; idx++) {
    const line = rawLines[idx];
    if (line.startsWith("--- ") || line.startsWith("+++ ")) continue;
    if (line.startsWith("@@")) {
      const m = /^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@/.exec(line);
      if (m) {
        oldNum = parseInt(m[1], 10);
        newNum = parseInt(m[2], 10);
      }
      rows.push({ kind: "hunk", oldNum: "", newNum: "", sign: "", text: line });
      continue;
    }
    if (line.startsWith("+")) {
      rows.push({ kind: "add", oldNum: "", newNum: String(newNum++), sign: "+", text: line.slice(1), highlight: marks.get(idx) });
    } else if (line.startsWith("-")) {
      rows.push({ kind: "del", oldNum: String(oldNum++), newNum: "", sign: "-", text: line.slice(1), highlight: marks.get(idx) });
    } else {
      const content = line.startsWith(" ") ? line.slice(1) : line;
      rows.push({ kind: "ctx", oldNum: String(oldNum++), newNum: String(newNum++), sign: "", text: content });
    }
  }
  return rows;
}

function renderCodeCell(text: string, highlight?: [number, number]) {
  if (!highlight) return text;
  const [p, s] = highlight;
  const mid = text.slice(p, text.length - s);
  if (!mid) return text;
  return (
    <>
      {text.slice(0, p)}
      <mark className="diff-mark">{mid}</mark>
      {text.slice(text.length - s)}
    </>
  );
}

export function DiffView({
  diffText,
  workflowPath,
  copyPrimary,
  onCopied,
}: {
  diffText?: string;
  workflowPath: string;
  copyPrimary?: boolean;
  onCopied?: (msg: string, err?: boolean) => void;
}) {
  const [copied, setCopied] = useState(false);
  const rows = useMemo(() => (diffText ? parseDiff(diffText) : []), [diffText]);
  const added = useMemo(() => rows.filter((r) => r.kind === "add").length, [rows]);
  const removed = useMemo(() => rows.filter((r) => r.kind === "del").length, [rows]);

  if (!diffText) {
    return <div className="empty-inline">No file change is available for this issue.</div>;
  }

  async function copyPatch() {
    try {
      await navigator.clipboard.writeText(diffText || "");
      setCopied(true);
      onCopied?.("Copied patch to clipboard");
      setTimeout(() => setCopied(false), 1800);
    } catch {
      onCopied?.("Could not copy", true);
    }
  }

  function downloadPatch() {
    const blob = new Blob([diffText || ""], { type: "text/x-diff" });
    const url = URL.createObjectURL(blob);
    const link = document.createElement("a");
    link.href = url;
    link.download = "change.patch";
    link.click();
    URL.revokeObjectURL(url);
  }

  return (
    <motion.div
      className="card diff-block"
      initial={{ opacity: 0, y: 8 }}
      animate={{ opacity: 1, y: 0 }}
      transition={{ duration: 0.28, ease: [0.16, 1, 0.3, 1] }}
    >
      <div className="diff-toolbar">
        <div className="diff-file-meta">
          <span>{workflowFile(workflowPath) || "workflow.yml"}</span>
          <span className="diff-stat">
            <em className="stat-add">+{added}</em>
            <em className="stat-del">-{removed}</em>
          </span>
        </div>
        <div className="diff-actions">
          <button type="button" className={copyPrimary ? "btn btn-primary btn-sm" : "btn btn-sm"} onClick={() => void copyPatch()}>
            <AnimatePresence mode="wait" initial={false}>
              {copied ? (
                <motion.span key="ok" className="btn-inner" initial={{ opacity: 0, scale: 0.85 }} animate={{ opacity: 1, scale: 1 }} exit={{ opacity: 0 }}>
                  <Check size={13} aria-hidden="true" />
                  Copied
                </motion.span>
              ) : (
                <motion.span key="cp" className="btn-inner" initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }}>
                  <Copy size={13} aria-hidden="true" />
                  Copy patch
                </motion.span>
              )}
            </AnimatePresence>
          </button>
          <button type="button" className="btn btn-sm" onClick={downloadPatch}>
            <Download size={13} aria-hidden="true" />
            .patch
          </button>
        </div>
      </div>
      <div className="diff-frame">
        <table className="diff-table">
          <tbody>
            {rows.map((row, i) => (
              <tr key={i} className={row.kind === "hunk" ? "d-hunk" : row.kind === "add" ? "d-add" : row.kind === "del" ? "d-del" : undefined}>
                <td className="diff-num">{row.oldNum}</td>
                <td className="diff-num">{row.newNum}</td>
                <td className="diff-sign">{row.sign}</td>
                <td className="diff-code">{renderCodeCell(row.text, row.highlight)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </motion.div>
  );
}
