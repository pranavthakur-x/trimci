import Link from "next/link";
import { ArrowUpRight, ChevronDown, GitPullRequest } from "lucide-react";
import { repoHref, workflowFile } from "@/lib/format";
import { replayReviewReason } from "@/lib/runEvidence";
import type { Finding, StepProfile } from "@/lib/types";

function duration(seconds: number) {
  const minutes = Math.floor(seconds / 60);
  const rest = seconds % 60;
  return [minutes && `${minutes}m`, (rest || !minutes) && `${rest}s`]
    .filter(Boolean)
    .join(" ");
}

function date(value: string, clock = false) {
  const iso = new Date(value).toISOString();
  return clock
    ? `${iso.slice(0, 10)} ${iso.slice(11, 19)} UTC`
    : iso.slice(0, 10);
}

function RunLink({
  repo,
  run,
  job,
}: {
  repo: string;
  run: number;
  job?: number;
}) {
  return (
    <a
      className="run-source"
      href={`https://github.com/${repo}/actions/runs/${run}${job ? `/job/${job}` : ""}`}
      target="_blank"
      rel="noreferrer"
    >
      {job ? "Job" : "Run"} #{job || run}{" "}
      <ArrowUpRight size={13} aria-hidden="true" />
    </a>
  );
}

export function StepBreakdown({
  repo,
  profile,
  overlaps,
}: {
  repo: string;
  profile?: StepProfile;
  overlaps: Finding[];
}) {
  const rows = profile?.steps || [];
  return (
    <section className="card step-profile" aria-labelledby="profile-title">
      <div className="profile-heading">
        <div>
          <h2 id="profile-title">Where time went</h2>
          <p>Top steps by total runner time in the last 14 days.</p>
        </div>
        {!!profile?.runs && (
          <div className="profile-coverage">
            <strong>
              {profile.runs} sampled {profile.runs === 1 ? "run" : "runs"} ·{" "}
              {profile.jobs} {profile.jobs === 1 ? "job" : "jobs"}
            </strong>
            {profile.from && profile.to && (
              <span>
                {date(profile.from)}
                {date(profile.from) !== date(profile.to) &&
                  ` – ${date(profile.to)}`}{" "}
                UTC
              </span>
            )}
          </div>
        )}
      </div>
      {rows.length ? (
        <>
          <div aria-hidden="true" className="profile-grid profile-labels">
            <span>Step / Job</span>
            <span>Total time</span>
            <span>Median</span>
            <span>Job share</span>
            <span>Runs</span>
          </div>
          {rows.map((s) => (
            <details
              key={`${s.samples[0].job_id}:${s.number}`}
              className="profile-step"
            >
              <summary className="profile-grid">
                <span className="step-label">
                  <ChevronDown size={15} aria-hidden="true" />
                  <span>
                    <strong>{s.name}</strong>
                    <small title={s.workflow}>
                      {workflowFile(s.workflow)} · {s.job} · {s.runner} ·{" "}
                      {s.event}
                    </small>
                  </span>
                </span>
                <span className="profile-total">
                  <span className="step-track">
                    <span
                      style={{
                        width: `${(100 * s.total_seconds) / rows[0].total_seconds}%`,
                      }}
                    />
                  </span>
                  <b>
                    <span className="profile-unit">Total </span>
                    {duration(s.total_seconds)}
                  </b>
                </span>
                <span>
                  <span className="profile-unit">Median </span>
                  {s.median_seconds == null ? (
                    <small>Small sample</small>
                  ) : (
                    duration(s.median_seconds)
                  )}
                </span>
                <span>
                  <span className="profile-unit">Job share </span>
                  {s.share}%
                </span>
                <span>
                  <span className="profile-unit">Runs </span>
                  {s.count}
                </span>
              </summary>
              <div className="sample-panel">
                <p>
                  Step {s.number} took {duration(s.total_seconds)} of{" "}
                  {duration(s.job_seconds)} across these job executions.
                  {s.count < 5 &&
                    " The median appears after five samples."}{" "}
                  {s.count > 5 && "Showing the five latest measurements."}
                </p>
                {s.samples.map((m) => (
                  <div key={m.job_id} className="sample-line">
                    <RunLink repo={repo} run={m.run_id} job={m.job_id} />
                    <time dateTime={m.at}>{date(m.at, true)}</time>
                    <span>
                      {duration(m.seconds)} of {duration(m.job_seconds)}
                    </span>
                  </div>
                ))}
              </div>
            </details>
          ))}
          <p className="profile-note">
            Only successful first attempts with matching jobs and step sequences
            are compared. Matching labels can hide script changes. Parallel jobs
            can use more runner time than the time you wait.
          </p>
        </>
      ) : (
        <p className="profile-note">
          {profile
            ? "No matching step timings yet. Successful first attempts with identifiable jobs and timestamps will appear here. Forks, retries and ambiguous matrix jobs are excluded."
            : "Step timings are unavailable from this API version."}
        </p>
      )}
      {overlaps.map((f) => (
        <Link
          key={f.id}
          className="overlap-jump"
          href={repoHref(repo, `/issues/${encodeURIComponent(f.id)}`)}
        >
          <GitPullRequest size={16} aria-hidden="true" />
          <span>
            Review overlapping runs in {workflowFile(f.workflow_path)}
          </span>
          <span>{duration(f.evidence.replay!.seconds)} observed</span>
          <ArrowUpRight size={15} aria-hidden="true" />
        </Link>
      ))}
    </section>
  );
}

export function ReplayEvidence({
  repo,
  finding,
}: {
  repo: string;
  finding: Finding;
}) {
  const r = finding.evidence.replay;
  const reviewReason = replayReviewReason(r);
  const minutes = reviewReason ? undefined : r?.rounded_minutes;
  return (
    <section className="card replay-card">
      <h2>Why cancel this run?</h2>
      {r?.overlaps ? (
        <>
          <p>
            In {r.overlaps} of {r.eligible_runs} sampled PR runs, older jobs
            kept running after a newer revision arrived.
          </p>
          <div className="replay-stats">
            <div>
              <span>Observed overlap</span>
              <b>{duration(r.seconds)}</b>
              <small>Across affected jobs</small>
            </div>
            <div>
              <span>Immediate cancellation</span>
              <b>
                {minutes == null
                  ? "Review needed"
                  : minutes
                    ? `Up to ${minutes} min`
                    : "0 min"}
              </b>
              <small>
                {minutes == null
                  ? "Estimate withheld"
                  : "Potential reduction after rounding"}
              </small>
            </div>
          </div>
          <p>
            {reviewReason ||
              "GitHub rounds each job up to a minute. Cancellation can take time, so this estimate is an upper bound for the sample. Actual savings are unverified."}
          </p>
          <h3>Run evidence</h3>
          {r.overlaps > 5 && <p>Showing the five most recent pairs.</p>}
          {r.pairs?.map((pair) => (
            <details key={pair.older_id} className="replay-pair">
              <summary>
                <ChevronDown size={15} aria-hidden="true" />
                <strong>PR #{pair.pr}</strong>
                <span>{date(pair.replaced_at)}</span>
                <b>{duration(pair.seconds)} overlap</b>
              </summary>
              <div className="sample-panel">
                <div className="sample-line">
                  <span>Older</span>
                  <RunLink repo={repo} run={pair.older_id} />
                  <time dateTime={pair.created_at}>
                    {date(pair.created_at, true)}
                  </time>
                </div>
                <div className="sample-line">
                  <span>Newer</span>
                  <RunLink repo={repo} run={pair.newer_id} />
                  <time dateTime={pair.replaced_at}>
                    {date(pair.replaced_at, true)}
                  </time>
                </div>
                <p>
                  Older run ended {date(pair.completed_at, true)}.{" "}
                  {pair.jobs > 5 &&
                    `Showing the five largest overlaps across ${pair.jobs} jobs.`}
                </p>
                {pair.examples.map((j) => (
                  <div key={j.id} className="sample-line">
                    <RunLink repo={repo} run={pair.older_id} job={j.id} />
                    <span>Ended {date(j.completed_at, true)}</span>
                    <b>{duration(j.seconds)}</b>
                  </div>
                ))}
              </div>
            </details>
          ))}
        </>
      ) : (
        <p>
          {r
            ? finding.evidence.summary
            : "Run a new audit with the updated API to check for overlapping PR runs."}
        </p>
      )}
      {r && r.overlaps > 0 && !reviewReason && finding.unified_diff_preview && (
        <a className="replay-preview" href="#cancellation-preview">
          Preview YAML change <ChevronDown size={14} aria-hidden="true" />
        </a>
      )}
    </section>
  );
}
