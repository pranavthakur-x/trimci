# /// script
# requires-python = ">=3.11"
# dependencies = ["jsonschema==4.26.0"]
# ///
"""Offline contract examples for the production design, independent of the Go service."""
import csv
import json
import math
import re
from collections import defaultdict
from pathlib import Path
from urllib.parse import unquote

from jsonschema import Draft202012Validator

HERE = Path(__file__).resolve().parent


def check(condition, message):
    if not condition:
        raise ValueError(message)


def strict_object(pairs):
    obj = dict(pairs)
    check(len(obj) == len(pairs), "duplicate key")
    return obj


def decision_examples():
    schema = json.loads((HERE / "decision.schema.json").read_text(), object_pairs_hook=strict_object)
    Draft202012Validator.check_schema(schema)
    validator = Draft202012Validator(schema)
    example = (HERE / "ai.md").read_text().split("```json\n")[1].split("```")[0]
    good = json.loads(example, object_pairs_hook=strict_object)
    validator.validate(good)

    # Independent, frozen case facts. No expectation is derived from the model answer.
    facts = {"e_slice", "e_join", "e_commands"}
    mechanisms = {"single_component_dominates", "work_is_distributed"}
    preserve = {"summary", "artifact", "threshold", "allowed_skips"}
    stops = {"lost_failure", "lost_output", "changed_result"}
    gaps = {"component_times", "effective_checks"}

    def eligible(p, current=True):
        return (current and validator.is_valid(p) and p["target_id"] == "t_report"
                and p["decision"] == "measure" and p["probe"] == "time_subcommands"
                and set(p["evidence_ids"]) == facts
                and {p["hypothesis"], p["alternative"]} == mechanisms
                and set(p["preserve"]) == preserve and set(p["stop_if"]) == stops
                and set(p["missing"]) == gaps)

    check(eligible(good), "report proposal rejected")
    check(not eligible(good, current=False), "accepted revoked case")
    mutations = [
        {"patch": "write"}, {"savings": 10}, {"target_id": "t_neighbor"},
        {"probe": "compare_cache"}, {"probe": "none"}, {"probe": "run_shell"},
        {"evidence_ids": ["e_slice", "e_commands", "e_other_target"]},
        {"evidence_ids": ["e_slice", "e_join", "e_join", "e_commands"]},
        {"hypothesis": "intentional_validation"}, {"alternative": good["hypothesis"]},
        {"stop_if": ["lost_failure"]}, {"preserve": ["artifact"]},
        {"missing": []}, {"decision": "no_change"}, {"decision": "explain"},
    ]
    for change in mutations:
        check(not eligible(good | change), f"accepted mutation {change}")
    try:
        json.loads('{"probe":"none","probe":"compare_cache"}', object_pairs_hook=strict_object)
    except ValueError:
        pass
    else:
        raise ValueError("accepted duplicate keys")
    for state in ("explain", "no_change"):
        validator.validate(good | {"decision": state, "probe": "none"})
    print(f"Schema and report case: {len(mutations)} mutations, revocation and duplicate keys rejected")


def rounding_study():
    # Same selected physical job per run as ../replay.py. No actual billing inference.
    groups = defaultdict(list)
    with (HERE / "../../job-sample.csv").open(newline="") as source:
        for row in csv.DictReader(source):
            if row["same_repo"] == "1":
                groups[row["run_id"]].append(row)
    check(len(groups) == 8 and sum(map(len, groups.values())) == 184, "changed cohort")
    for role, expected in (("coverage-combine", 4), ("test", 5), ("benchmark-walltime", 0)):
        minutes = 0
        for rows in groups.values():
            candidates = [j for j in rows if j["role"] == role]
            j = min(candidates, key=lambda x: (-int(x["duration_s"]), int(x["job_id"])))
            seconds = int(j["duration_s"])
            applicable = int(j["report_s"]) if role == "coverage-combine" else seconds
            check(applicable >= 30, "unsupported probe")
            minutes += math.ceil(seconds / 60) - math.ceil((seconds - 30) / 60)
        check(minutes == expected, f"changed rounding result for {role}")
        print(f"{role}: hypothetical rounded-minute difference {minutes} across eight runs")


def median_bounds(values):
    ordered = sorted(values)
    n = len(ordered)
    # 2 * binomial tail <= 1/20, compared with integer arithmetic.
    cumulative, k = 0, 0
    for index in range(n // 2):
        cumulative += math.comb(n, index)
        if 40 * cumulative > 2**n:
            break
        k = index + 1
    return (ordered[k - 1], ordered[-k]) if k else None


def comparisons():
    check(median_bounds([60] * 5) is None, "tiny sample")
    check(median_bounds(range(1, 7)) == (1, 6), "first finite bound")
    check(median_bounds(range(1, 11)) == (2, 9), "index error")
    check(median_bounds([-8] * 10) == (-8, -8), "lost regression")
    check(median_bounds([-30, 30] * 5) == (-30, 30), "inconclusive")
    print("Median interval: small sample, bounds, regression and mixed examples passed")


def local_links():
    count = 0
    examples = 0
    for doc in HERE.glob("*.md"):
        body = doc.read_text()
        check(body.count("```") % 2 == 0, f"open fence in {doc.name}")
        for kind, content in re.findall(r"^```(json|http)\n(.*?)^```", body, re.MULTILINE | re.DOTALL):
            if kind == "http":
                content = content.split("\n\n", 1)[1]
            json.loads(content, object_pairs_hook=strict_object)
            examples += 1
        columns = None
        for line in body.splitlines():
            if not line.startswith("|"):
                columns = None
                continue
            columns = columns or line.count("|")
            check(line.count("|") == columns, f"uneven table in {doc.name}: {line}")
        for url in re.findall(r"\]\(([^)]+)\)", body):
            if url.startswith(("https://", "http://")):
                continue
            path, _, fragment = unquote(url).partition("#")
            target = (doc.parent / path).resolve() if path else doc
            check(target.exists(), f"{doc.name}: missing {url}")
            if fragment:
                headings = re.findall(r"^#+ (.+)$", target.read_text(), re.MULTILINE)
                anchors = [re.sub(r"[^\w -]", "", h.lower()).replace(" ", "-") for h in headings]
                check(fragment in anchors, f"{doc.name}: missing section {url}")
            count += 1
    check(examples >= 6, "missing API examples")
    print(f"{count} local links, {examples} JSON examples, Markdown tables and fences checked")


if __name__ == "__main__":
    decision_examples()
    rounding_study()
    comparisons()
    local_links()
