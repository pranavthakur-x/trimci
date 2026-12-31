"""Offline evidence checks. Requires only the Python 3.10+ standard library.
This is a reference experiment, separate from TrimCI's Go runtime.
"""
import csv
from collections import Counter, defaultdict
from datetime import datetime
from pathlib import Path
from statistics import median

HERE = Path(__file__).resolve().parent


def read(name):
    with (HERE / name).open(newline="", encoding="utf-8") as f:
        return list(csv.DictReader(f))


def ts(value):
    return int(datetime.fromisoformat(value.replace("Z", "+00:00")).timestamp())


def check(condition, description):
    if not condition:
        raise ValueError(description)


def state(row, prior, boundary):
    """An earlier timestamp is evidence of ambiguity, never proof of zero cost."""
    if row["job_result"] == "skipped":
        return "skipped"
    if not row["started"] or not row["ended"] or ts(row["ended"]) <= ts(row["started"]):
        return "invalid"
    if int(row["attempt"]) > 1:
        if boundary is None:
            return "unknown_boundary"
        if ts(row["started"]) < boundary:
            key = (row["started"], row["ended"])
            if prior[key] and ts(row["ended"]) <= boundary:
                prior[key] -= 1
                return "earlier_interval"
            return "ambiguous"
    if row["job_result"] == "cancelled":
        return "cancelled_span"
    if row["job_result"] not in {"success", "failure", "timed_out"}:
        return "ambiguous"
    return "observed"


def attempt_study():
    rows = read("attempts.csv")
    groups = defaultdict(list)
    identities = set()
    for j in rows:
        key = (j["repository"], j["run_id"], int(j["attempt"]))
        identity = (*key, j["job_id"])
        check(identity not in identities, "unexpected duplicate record")
        identities.add(identity)
        groups[key].append(j)
    check(len(rows) == 140 and len(groups) == 7, "wrong sample")
    count, seconds = Counter(), Counter()
    for (repo, run, attempt), jobs in sorted(groups.items()):
        prev = groups.get((repo, run, attempt - 1), [])
        prior = Counter((j["started"], j["ended"]) for j in prev if j["job_result"] != "skipped")
        check(not ({j["job_id"] for j in jobs} & {j["job_id"] for j in prev}), "shared IDs")
        for j in jobs:
            bound = ts(j["latest_attempt_start"]) if attempt == int(j["latest_attempt"]) else None
            classification = state(j, prior, bound)
            bucket = classification if classification != "observed" else (
                "new_retry_interval" if attempt > 1 else "failed_run" if j["latest_run_result"] == "failure" else "first_attempt")
            count[bucket] += 1
            seconds[bucket] += max(0, ts(j["ended"]) - ts(j["started"]))
    check(count == {"skipped": 2, "failed_run": 44, "first_attempt": 46, "new_retry_interval": 2,
                    "earlier_interval": 44, "cancelled_span": 2}, count)
    check(seconds == {"skipped": 0, "failed_run": 6775, "first_attempt": 7744, "new_retry_interval": 558,
                      "earlier_interval": 7185, "cancelled_span": 5736}, seconds)
    repeated = [j for j in rows if j["prior_name_and_interval_match"] == "1"]
    check(len(repeated) == 44 and all(ts(j["job_created"]) > ts(j["ended"]) and
        j["runner_id_present"] == "1" for j in repeated), "earlier job metadata")
    fresh = [j for j in rows if j["prior_name_and_interval_match"] == "0"]
    check(len(fresh) == 2 and all(j["fresh_role"] == "benchmark-walltime" and
        ts(j["started"]) >= ts(j["latest_attempt_start"]) for j in fresh), "fresh roles")
    cancelled = [j for j in rows if j["job_result"] == "cancelled"]
    check(len(cancelled) == 2 and all(j["runner_id_present"] == "0" and
        j["step_count"] == "0" for j in cancelled), "cancelled observations")
    print("Recheck: 44 same-name prior intervals, 2 fresh benchmarks, 2 unassigned cancellation records")
    print("Attempts", len(groups), "rows", len(rows))
    for k in sorted(count):
        print(f"  {k:21} {count[k]:3} rows {seconds[k]:5} s")
    print("Second-attempt raw / new intervals %.2fx" %
          ((seconds["new_retry_interval"] + seconds["earlier_interval"]) / seconds["new_retry_interval"]))
    j = dict(rows[0], attempt="2", job_result="success")
    prior = Counter({(j["started"], j["ended"]): 1})
    end = ts(j["ended"])
    check(state(j, prior, None) == "unknown_boundary", "unknown boundary")
    check(state(j, prior, end-1) == "ambiguous", "interval straddles boundary")
    check(state(j, prior, end+1) == "earlier_interval", "previous timestamp")
    check(state(j, prior, end+1) == "ambiguous", "do not reuse one match twice")
    check(state(j, prior, ts(j["started"])) == "observed", "fresh at boundary")
    check(state(dict(j, job_result="neutral"), prior, ts(j["started"])) == "ambiguous", "unsupported result")
    check(state(dict(j, started=""), prior, end) == "invalid", "missing start")
    check(state(dict(j, ended=j["started"]), prior, end) == "invalid", "no duration")


def path_study():
    """Manual mapping applies only to the inspected FastAPI workflow definition."""
    runs = read("../run-sample.csv")
    jobs = read("../job-sample.csv")
    check(len(runs) == 20 and len(jobs) == 229, "first-attempt fixture")
    deltas = defaultdict(list)
    for r in runs:
        js = [j for j in jobs if j["run_id"] == r["run_id"]]
        check(sum(ts(j["ended"]) - ts(j["started"]) for j in js) == int(r["runner_s"]), "job sum")
        if r["repository"] != "fastapi/fastapi" or r["same_repo"] != "1" or int(r["matrix_jobs"]) == 0:
            continue
        matrix = [j for j in js if j["role"] == "test"]
        check(len(matrix) == 17, "study matrix changed")
        by_role = {j["role"]: j for j in js if j["role"] != "test"}
        for role in ("benchmark-walltime", "benchmark", "regression-test", "coverage-combine", "test-alls-green"):
            check(sum(j["role"] == role for j in js) == 1, "role missing or ambiguous")
        longest = min(matrix, key=lambda j: (-int(j["duration_s"]), int(j["job_id"])))
        end = lambda j: ts(j["ended"])
        start = lambda j: ts(j["started"])
        cov, gate = by_role["coverage-combine"], by_role["test-alls-green"]
        other = max(end(by_role[k]) for k in ("benchmark", "regression-test"))
        last_test = max(map(end, matrix))
        wait_cov = start(cov) - last_test
        wait_gate = start(gate) - max(other, last_test, end(cov))
        check(min(wait_cov, wait_gate) >= 0, "clock order")
        check(min(int(longest["duration_s"]), int(cov["report_s"]), int(by_role["benchmark-walltime"]["duration_s"])) >= 30, "intervention exceeds observed work")
        for choice in ("unchanged", "benchmark-walltime", "longest-test", "report"):
            test_end = max(end(j) - 30 * (choice == "longest-test" and j is longest) for j in matrix)
            cov_end = test_end + wait_cov + int(cov["duration_s"]) - 30 * (choice == "report")
            # benchmark-walltime does not feed this aggregate. Hold observed delays fixed.
            gate_end = max(other, test_end, cov_end) + wait_gate + int(gate["duration_s"])
            deltas[choice].append(end(gate) - gate_end)
    check(len(deltas["unchanged"]) == 8 and not any(deltas["unchanged"]), "baseline mismatch")
    check(deltas["longest-test"] == [22, 13, 30, 0, 0, 30, 0, 30], "matrix order or fixture changed")
    check(deltas["benchmark-walltime"] == [0] * 8 and deltas["report"] == [30] * 8, "graph mismatch")
    print("Eight runs, equal 30 s intervention per run, simulated aggregator improvement")
    for name, items in deltas.items():
        print(f"  {name:21} total {sum(items):3} s  median {median(items):4.1f} s  zero delta {items.count(0)}/8")


if __name__ == "__main__":
    attempt_study()
    path_study()

