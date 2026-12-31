import type { ConcurrencyReplay } from "./types";

// Compiled into the client bundle at build time; enabled unless explicitly disabled.
export const runEvidenceEnabled = process.env.NEXT_PUBLIC_TRIMCI_RUN_EVIDENCE !== "0";

export function replayReviewReason(replay?: ConcurrencyReplay): string {
  if (replay?.review_reason) return replay.review_reason;
  if (replay?.overlaps && !replay.history_checked)
    return "Run another audit to review the historical jobs before considering cancellation.";
  return "";
}
