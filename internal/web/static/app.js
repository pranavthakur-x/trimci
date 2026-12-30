(() => {
  "use strict";

  const YAML_PRESETS = {
    macos_overkill: `name: Web App CI
on: [push, pull_request]

jobs:
  build:
    runs-on: macos-latest
    steps:
      - uses: actions/checkout@v4
        with:
          fetch-depth: 0
      - uses: actions/setup-node@v4
        with:
          node-version: 22
      - run: |
          npm ci
          npm run build
`,
    docker_pinned: `name: Container Build
on:
  pull_request:

jobs:
  container:
    runs-on: ubuntu-latest-8-cores
    steps:
      - uses: actions/checkout@v4
      - uses: docker/build-push-action@v6
        with:
          context: .
          push: false
`,
    micro_jobs: `name: Checks
on:
  pull_request:

jobs:
  format-check:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - run: npm run fmt:check
  type-check:
    runs-on: ubuntu-latest
    needs: format-check
    steps:
      - uses: actions/checkout@v4
      - run: npm run typecheck
`,
    secret_guard: `name: Deploy
on: [push]

jobs:
  deploy:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - run: echo "Token ghp_1234567890abcdefghijklmnopqrstuvwx"
`
  };

  const RULE_TITLES = {
    CONCURRENCY_CANCEL: "Cancel outdated runs",
    DUPLICATE_PUSH_PR_TRIGGER: "Stop running CI twice",
    MISSING_PATH_FILTERS: "Skip CI for docs-only changes",
    MISSING_DEP_CACHE: "Cache dependencies",
    BROKEN_OR_THRASHING_CACHE: "Fix the dependency cache",
    MISSING_DOCKER_GHA_CACHE: "Cache Docker layers",
    MISSING_JOB_TIMEOUT: "Add a time limit",
    ARTIFACT_RETENTION_BLOAT: "Keep artifacts for 7 days",
    MICRO_JOB_ROUNDING_TAX: "Combine tiny jobs",
    MACOS_WINDOWS_OVERKILL: "Use Linux runners",
    ARM64_RUNNER_ARBITRAGE: "Use cheaper ARM runners",
    OVERSIZED_RUNNER_RIGHTSIZE: "Use a smaller runner",
    SHALLOW_CHECKOUT_OPTIMIZATION: "Clone less git history",
    CRITICAL_PATH_PARALLEL_SHARD: "Run jobs in parallel"
  };

  const RULE_SUMMARIES = {
    CONCURRENCY_CANCEL: "When a pull request gets a new commit, older runs of this workflow keep going. Canceling those outdated runs saves the minutes they would have used.",
    DUPLICATE_PUSH_PR_TRIGGER: "This workflow runs on every push and on every pull request. For commits that already have a pull request, the same work runs twice.",
    MISSING_PATH_FILTERS: "Pull requests that only change documentation still run the full workflow. Skipping those runs avoids paying for checks that cannot fail on docs.",
    MISSING_DEP_CACHE: "Dependencies are downloaded from scratch on every run. Caching them against the lockfile skips that download when nothing changed.",
    BROKEN_OR_THRASHING_CACHE: "The cache key changes too often, or later runs rarely reuse what was saved. Fixing the key lets later runs restore the earlier cache.",
    MISSING_DOCKER_GHA_CACHE: "The Docker build rebuilds layers that have not changed. Saving those layers in the GitHub Actions cache speeds up later builds.",
    MISSING_JOB_TIMEOUT: "This job has no time limit, so a hung test can run for up to 6 hours. A timeout stops the job when it has clearly stalled.",
    ARTIFACT_RETENTION_BLOAT: "Uploaded artifacts are kept for 90 days by default. Test and pull request artifacts rarely need more than 7 days.",
    MICRO_JOB_ROUNDING_TAX: "Several very short jobs each get billed for a full minute. Combining them into one job avoids paying that rounding more than once.",
    MACOS_WINDOWS_OVERKILL: "This job does not use macOS or Windows tools, but it runs on those more expensive machines. Moving it to Linux keeps the same checks at a lower rate.",
    ARM64_RUNNER_ARBITRAGE: "This job runs on a large x64 Linux machine. The same size ARM machine costs less per minute for this kind of work.",
    OVERSIZED_RUNNER_RIGHTSIZE: "This job uses a large runner that it does not fill. A smaller runner costs less and is enough for the work.",
    SHALLOW_CHECKOUT_OPTIMIZATION: "Checkout downloads the full git history, but no step in this job reads that history. A shallow clone is enough.",
    CRITICAL_PATH_PARALLEL_SHARD: "This job waits for a lint or format job that does not produce files it needs. Running them at the same time shortens the pull request wait."
  };

  const ISSUE_GROUPS = [
    { key: "open", title: "To do", status: "open" },
    { key: "pr_created", title: "In progress", status: "pr_created" },
    { key: "snoozed", title: "Later", status: "snoozed" },
    { key: "resolved", title: "Done", status: "resolved" }
  ];

  let state = {
    dashboard: null,
    session: { oauth_required: false, signed_in: false, login: "", orgs: [], billing_configured: false },
    loadError: "",
    loading: true,
    showDismissed: false,
    addError: "",
    addLoading: false,
    studioRan: false,
    compareRan: false,
    explainText: "",
    chatAnswer: "",
    chatBusy: false,
    chatQuestion: "",
    settingsError: "",
    settingsNote: ""
  };

  function esc(str) {
    return String(str ?? "")
      .replace(/&/g, "&amp;")
      .replace(/</g, "&lt;")
      .replace(/>/g, "&gt;")
      .replace(/"/g, "&quot;");
  }

  function plain(str) {
    return String(str ?? "").replace(/`/g, "");
  }

  function money(n) {
    return "$" + Number(n || 0).toFixed(2);
  }

  function money3(n) {
    return "$" + Number(n || 0).toFixed(3);
  }

  function toast(msg, isErr = false) {
    const stack = document.getElementById("toast-container");
    if (!stack) return;
    const el = document.createElement("div");
    el.className = "toast" + (isErr ? " err" : "");
    el.textContent = msg;
    stack.appendChild(el);
    setTimeout(() => el.remove(), 2800);
  }

  function displayTitle(f) {
    return RULE_TITLES[f.rule_id] || plain(f.title);
  }

  function issueSummary(f) {
    if (RULE_SUMMARIES[f.rule_id]) return RULE_SUMMARIES[f.rule_id];
    return firstSentences(f.rationale, 2);
  }

  function firstSentences(text, count) {
    const clean = plain(text).replace(/\s+/g, " ").trim();
    if (!clean) return "";
    const parts = [];
    let buf = "";
    for (let i = 0; i < clean.length; i++) {
      const ch = clean[i];
      buf += ch;
      if (ch !== "." && ch !== "!" && ch !== "?") continue;
      const prev = i > 0 ? clean[i - 1] : "";
      const next = i + 1 < clean.length ? clean[i + 1] : "";
      if (ch === "." && /\d/.test(prev) && /\d/.test(next)) continue;
      if (next && !/\s/.test(next)) continue;
      parts.push(buf.trim());
      buf = "";
      if (parts.length >= count) break;
    }
    if (parts.length < count && buf.trim()) parts.push(buf.trim());
    return parts.join(" ");
  }

  function splitRepo(fullName) {
    const parts = String(fullName || "").split("/");
    if (parts.length < 2) return { owner: "", name: fullName || "" };
    return { owner: parts[0], name: parts.slice(1).join("/") };
  }

  function repoHref(fullName, suffix) {
    const { owner, name } = splitRepo(fullName);
    let href = "/#/repo/" + encodeURIComponent(owner) + "/" + encodeURIComponent(name);
    if (suffix) href += suffix;
    return href;
  }

  function findRepoView(dash, owner, name) {
    const full = owner + "/" + name;
    return (dash.repositories || []).find((rv) => rv.repository && rv.repository.full_name === full) || null;
  }

  function repoFindings(dash, repoID) {
    return (dash.findings || []).filter((f) => f.repo_id === repoID);
  }

  function repoSavings(dash, repoID) {
    return (dash.realized_savings || []).filter((rs) => rs.repo_id === repoID);
  }

  function findPR(prs, findingID) {
    return (prs || []).find((p) => p.finding_id === findingID) || null;
  }

  function workflowFile(path) {
    const p = String(path || "");
    const parts = p.split("/");
    return parts[parts.length - 1] || p;
  }

  function possibleSavings(dash, repoID) {
    return repoFindings(dash, repoID)
      .filter((f) => f.status === "open" || f.status === "pr_created")
      .reduce((sum, f) => sum + Number(f.est_monthly_savings_usd || 0), 0);
  }

  function confirmedSavings(dash, repoID) {
    return repoSavings(dash, repoID).reduce((sum, rs) => sum + Number(rs.realized_monthly_usd || 0), 0);
  }

  function openIssueCount(dash, repoID) {
    return repoFindings(dash, repoID).filter((f) => f.status === "open").length;
  }

  function topIssue(dash, repoID) {
    const open = repoFindings(dash, repoID)
      .filter((f) => f.status === "open")
      .sort((a, b) => Number(b.est_monthly_savings_usd || 0) - Number(a.est_monthly_savings_usd || 0));
    return open[0] || null;
  }

  function moneyCell(n, cls) {
    const v = Number(n || 0);
    const zero = v === 0 ? " is-zero" : "";
    return `<span class="money ${cls || ""}${zero}">${money(v)}</span>`;
  }

  function meterFill(rv) {
    const pct = Math.max(0, Math.min(100, Number(rv.cache_usage_pct || 0)));
    const width = pct === 0 ? 0 : Math.max(2, pct);
    const warn = rv.near_ten_gb_cliff ? " warn" : "";
    return `<span class="${warn.trim()}" style="width:${width}%"></span>`;
  }

  function statusTitle(status) {
    if (status === "ignored") return "Dismissed";
    const g = ISSUE_GROUPS.find((x) => x.status === status);
    return g ? g.title : status;
  }

  function repoInitial(name) {
    const ch = String(name || "").trim().charAt(0);
    return ch ? ch.toUpperCase() : "?";
  }

  function parseRoute() {
    const path = location.pathname;
    let hash = location.hash || "";
    if (hash.startsWith("#")) hash = hash.slice(1);

    if (path === "/settings") return { view: "settings" };
    if (hash === "cache" || hash === "/cache") return { view: "home", rewrite: "/" };
    if (hash === "firewall" || hash === "/firewall") return { view: "compare", rewrite: "/#/compare" };

    if (path === "/audit") return { view: "audit" };
    if (hash === "/compare" || hash === "compare") return { view: "compare" };
    if (!hash || hash === "/" || hash === "/repos") return { view: "home" };

    const issue = hash.match(/^\/repo\/([^/]+)\/([^/]+)\/issue\/(.+)$/);
    if (issue) {
      return {
        view: "issue",
        owner: decodeURIComponent(issue[1]),
        name: decodeURIComponent(issue[2]),
        issueID: decodeURIComponent(issue[3])
      };
    }
    const tab = hash.match(/^\/repo\/([^/]+)\/([^/]+)(?:\/(savings|cache))?$/);
    if (tab) {
      return {
        view: "repo",
        owner: decodeURIComponent(tab[1]),
        name: decodeURIComponent(tab[2]),
        tab: tab[3] || "issues"
      };
    }
    return { view: "notfound" };
  }

  function applyRewrite(route) {
    if (route.rewrite && window.history.replaceState) {
      window.history.replaceState(null, "", route.rewrite);
    }
  }

  function setCurrentNav(route) {
    document.querySelectorAll("[data-nav]").forEach((el) => {
      const isHome = el.dataset.nav === "home" && (route.view === "home" || route.view === "repo" || route.view === "issue");
      const isTool = (el.dataset.nav === "audit" && route.view === "audit") ||
        (el.dataset.nav === "compare" && route.view === "compare") ||
        (el.dataset.nav === "settings" && route.view === "settings");
      if (isHome || isTool) el.setAttribute("aria-current", "page");
      else el.removeAttribute("aria-current");
    });
    document.querySelectorAll(".side-repo").forEach((el) => {
      const match = (route.view === "repo" || route.view === "issue") &&
        el.dataset.owner === route.owner && el.dataset.name === route.name;
      if (match) el.setAttribute("aria-current", "page");
      else el.removeAttribute("aria-current");
    });
  }

  function renderAccount() {
    const signedIn = !!state.session.signed_in;
    const oauth = !!state.session.oauth_required;
    const html = oauth
      ? (signedIn
        ? `<span class="side-login">${esc(state.session.login)}</span> <a class="text-btn" href="/auth/logout">Sign out</a>`
        : `<a class="text-btn" href="/auth/github">Sign in with GitHub</a>`)
      : "";
    ["side-account", "mobile-account"].forEach((id) => {
      const el = document.getElementById(id);
      if (el) el.innerHTML = html;
    });
    const hideSample = oauth;
    ["btn-reset-sample", "btn-reset-sample-mobile"].forEach((id) => {
      const btn = document.getElementById(id);
      if (btn) btn.hidden = hideSample;
    });
  }

  function renderSidebar(dash) {
    const el = document.getElementById("sidebar-repo-list");
    if (!el) return;
    const repos = (dash && dash.repositories) || [];
    if (!repos.length) {
      el.innerHTML = "";
      return;
    }
    el.innerHTML = repos.map((rv) => {
      const full = rv.repository.full_name;
      const { owner, name } = splitRepo(full);
      const open = openIssueCount(dash, rv.repository.id);
      const count = open > 0
        ? `<span class="side-count">${open}<span class="sr-only"> open issues</span></span>`
        : "";
      return `<a class="side-link side-repo" href="${esc(repoHref(full))}" data-owner="${esc(owner)}" data-name="${esc(name)}" title="${esc(full)}"><span class="side-repo-copy"><span class="side-repo-name">${esc(name)}</span><span class="side-repo-owner">${esc(owner)}</span></span>${count}</a>`;
    }).join("");
  }

  function showTool(route) {
    const root = document.getElementById("app-root");
    const audit = document.getElementById("pane-audit");
    const compare = document.getElementById("pane-compare");
    if (root) root.hidden = route.view === "audit" || route.view === "compare";
    if (audit) {
      const on = route.view === "audit";
      audit.hidden = !on;
      audit.classList.toggle("active", on);
    }
    if (compare) {
      const on = route.view === "compare";
      compare.hidden = !on;
      compare.classList.toggle("active", on);
    }
  }

  function renderLoading() {
    const root = document.getElementById("app-root");
    if (!root) return;
    root.innerHTML = `<div class="page-body"><p class="muted">Loading…</p></div>`;
  }

  function renderError() {
    const root = document.getElementById("app-root");
    if (!root) return;
    root.innerHTML = `
      <header class="page-bar"><h1>Repositories</h1></header>
      <div class="page-body">
        <div class="card empty-state">
          <h2>Could not load repositories</h2>
          <p>The workspace list did not load. Try again.</p>
          <button type="button" class="btn btn-primary" id="btn-retry-load">Retry</button>
        </div>
      </div>`;
    document.getElementById("btn-retry-load")?.addEventListener("click", () => {
      state.loading = true;
      state.loadError = "";
      render();
      fetchDashboard();
    });
  }

  function renderNotFound(kind) {
    const root = document.getElementById("app-root");
    if (!root) return;
    const title = kind === "issue" ? "Issue not found" : "Repository not found";
    const body = kind === "issue"
      ? "That issue is not in this repository."
      : "That repository is not in this workspace.";
    root.innerHTML = `
      <header class="page-bar">
        <nav class="crumbs"><a href="/">Repositories</a></nav>
        <h1>${esc(title)}</h1>
      </header>
      <div class="page-body">
        <p class="muted">${esc(body)}</p>
      </div>`;
  }

  function renderHome(dash) {
    const root = document.getElementById("app-root");
    if (!root) return;
    const repos = [...(dash.repositories || [])].sort((a, b) => {
      return possibleSavings(dash, b.repository.id) - possibleSavings(dash, a.repository.id);
    });

    let list = "";
    if (!repos.length) {
      list = `
        <div class="card empty-state">
          <h2>Add your first repository</h2>
          <p>Enter a GitHub repository as owner/repo. TrimCI reads its workflows and lists changes that lower the cost.</p>
          <button type="button" class="btn js-focus-add">Enter a repository</button>
        </div>`;
    } else {
      const totals = repos.reduce((acc, rv) => {
        acc.open += openIssueCount(dash, rv.repository.id);
        acc.possible += possibleSavings(dash, rv.repository.id);
        acc.confirmed += confirmedSavings(dash, rv.repository.id);
        return acc;
      }, { open: 0, possible: 0, confirmed: 0 });
      const repoWord = repos.length === 1 ? "repository" : "repositories";
      list = `
        <div class="metric-row">
          <div class="card metric-card"><div class="metric-label">Repositories</div><div class="metric-value">${repos.length}</div><div class="metric-note">In this workspace</div></div>
          <div class="card metric-card"><div class="metric-label">Open issues</div><div class="metric-value">${totals.open}</div><div class="metric-note">Waiting for a change</div></div>
          <div class="card metric-card"><div class="metric-label">Possible savings</div><div class="metric-value">${esc(money(totals.possible))}</div><div class="metric-note">Per month, if applied</div></div>
          <div class="card metric-card"><div class="metric-label">Confirmed savings</div><div class="metric-value">${esc(money(totals.confirmed))}</div><div class="metric-note">Measured after merge</div></div>
        </div>
        <div class="card repo-table">
          <div class="repo-head">
            <div>Repository</div>
            <div class="col-top">Top issue</div>
            <div class="col-num">Open issues</div>
            <div class="col-num">Possible savings</div>
            <div class="col-num">Confirmed savings</div>
            <div class="col-num">Cache</div>
          </div>
          ${repos.map((rv) => {
            const full = rv.repository.full_name;
            const { owner, name } = splitRepo(full);
            const cache = Number(rv.cache_active_gb || 0).toFixed(1);
            const open = openIssueCount(dash, rv.repository.id);
            const top = topIssue(dash, rv.repository.id);
            const warn = rv.near_ten_gb_cliff ? " is-warn" : "";
            const topHtml = top
              ? `<div class="repo-top"><div class="repo-top-title">${esc(displayTitle(top))}</div><span class="repo-top-file">${esc(workflowFile(top.workflow_path))}</span></div>`
              : `<div class="repo-top muted">No open issues</div>`;
            return `
              <a class="repo-row" href="${esc(repoHref(full))}">
                <div class="repo-id">
                  <span class="repo-avatar" aria-hidden="true">${esc(repoInitial(name))}</span>
                  <div class="repo-text">
                    <div class="repo-name-row">
                      <span class="repo-name">${esc(name)}</span>
                      ${rv.is_sample ? `<span class="chip">Sample</span>` : ""}
                    </div>
                    <span class="repo-owner">${esc(owner)}</span>
                  </div>
                </div>
                ${topHtml}
                <div class="col-num"><span class="mobile-label">Open issues</span><span class="count-chip${open === 0 ? " is-zero" : ""}">${open}</span></div>
                <div class="col-num"><span class="mobile-label">Possible savings</span>${moneyCell(possibleSavings(dash, rv.repository.id), "is-possible")}</div>
                <div class="col-num"><span class="mobile-label">Confirmed savings</span>${moneyCell(confirmedSavings(dash, rv.repository.id), "is-confirmed")}</div>
                <div class="cache-cell${warn}"><span class="mobile-label">Cache</span><div class="cache-label">${esc(cache)} / 10 GB</div><div class="meter" aria-hidden="true">${meterFill(rv)}</div></div>
              </a>`;
          }).join("")}
          <div class="repo-foot">
            <div>${repos.length} ${repoWord}</div>
            <div class="col-top"></div>
            <div class="col-num num">${totals.open}</div>
            <div class="col-num">${moneyCell(totals.possible, "is-possible")}</div>
            <div class="col-num">${moneyCell(totals.confirmed, "is-confirmed")}</div>
            <div class="cache-cell"></div>
          </div>
        </div>`;
    }

    root.innerHTML = `
      <header class="page-bar">
        <div class="page-bar-row">
          <div class="page-title">
            <h1>Repositories</h1>
            ${repos.length ? `<span class="count-chip">${repos.length}</span>` : ""}
          </div>
          <form id="add-repo-form" class="add-form">
            <label class="sr-only" for="add-repo-input">Repository</label>
            <input id="add-repo-input" class="input" type="text" placeholder="owner/repo" autocomplete="off" />
            <button id="btn-add-repo" type="submit" class="btn btn-primary"${state.addLoading ? " disabled" : ""}>${state.addLoading ? "Adding…" : "Add repository"}</button>
          </form>
        </div>
        ${state.addError ? `<p class="add-error" role="alert">${esc(state.addError)}</p>` : ""}
      </header>
      <div class="page-body">${list}</div>`;

    document.getElementById("add-repo-form")?.addEventListener("submit", addRepository);
    document.querySelector(".js-focus-add")?.addEventListener("click", () => {
      document.getElementById("add-repo-input")?.focus();
    });
  }

  function repoSummaryLine(dash, rv) {
    const id = rv.repository.id;
    const open = openIssueCount(dash, id);
    const possible = possibleSavings(dash, id);
    const confirmed = confirmedSavings(dash, id);
    const issueWord = open === 1 ? "open issue" : "open issues";
    const confirmedClass = confirmed > 0 ? " is-confirmed" : "";
    return `<span><strong>${open}</strong> ${issueWord}</span><span><strong>${esc(money(possible))}</strong> possible savings per month</span><span class="${confirmedClass}"><strong>${esc(money(confirmed))}</strong> confirmed savings per month</span>`;
  }

  function renderRepo(dash, route) {
    const root = document.getElementById("app-root");
    if (!root) return;
    const rv = findRepoView(dash, route.owner, route.name);
    if (!rv) {
      renderNotFound("repo");
      return;
    }
    const full = rv.repository.full_name;
    const { owner, name } = splitRepo(full);
    const tab = route.tab || "issues";
    const issuesHref = repoHref(full);
    const savingsHref = repoHref(full, "/savings");
    const cacheHref = repoHref(full, "/cache");
    const open = openIssueCount(dash, rv.repository.id);

    let body = "";
    if (tab === "savings") body = renderSavingsTab(dash, rv);
    else if (tab === "cache") body = renderCacheTab(dash, rv);
    else body = renderIssuesTab(dash, rv);

    root.innerHTML = `
      <header class="page-bar has-tabs">
        <nav class="crumbs"><a href="/">Repositories</a><span>/</span><span>${esc(owner)}</span></nav>
        <div class="page-title">
          <h1>${esc(name)}</h1>
          ${rv.is_sample ? `<span class="chip">Sample</span>` : ""}
        </div>
        <div class="meta-line">${repoSummaryLine(dash, rv)}</div>
        ${rv.is_sample ? `<p class="sample-note">Pull request steps on this sample repository are simulated.</p>` : ""}
        <nav class="tabs" aria-label="Repository">
          <a class="tab" href="${esc(issuesHref)}" ${tab === "issues" ? `aria-current="page"` : ""}>Issues <span class="count-chip${open === 0 ? " is-zero" : ""}">${open}</span></a>
          <a class="tab" href="${esc(savingsHref)}" ${tab === "savings" ? `aria-current="page"` : ""}>Savings</a>
          <a class="tab" href="${esc(cacheHref)}" ${tab === "cache" ? `aria-current="page"` : ""}>Cache</a>
        </nav>
      </header>
      <div class="page-body">${body}</div>`;
  }

  function renderIssuesTab(dash, rv) {
    const findings = repoFindings(dash, rv.repository.id);
    const dismissed = findings.filter((f) => f.status === "ignored");
    const groups = ISSUE_GROUPS.map((g) => {
      const rows = findings
        .filter((f) => f.status === g.status)
        .sort((a, b) => Number(b.est_monthly_savings_usd || 0) - Number(a.est_monthly_savings_usd || 0));
      return { ...g, rows };
    }).filter((g) => g.rows.length);

    if (!groups.length && !(state.showDismissed && dismissed.length)) {
      return `
        <div class="card empty-state">
          <h2>No issues found</h2>
          <p>The workflows in this repository look fine.</p>
        </div>`;
    }

    let html = `<div class="card issue-list">`;
    html += groups.map((g) => `
      <div class="group-head">
        <span class="status-dot status-${esc(g.status)}" aria-hidden="true"></span>
        <h2>${esc(g.title)}</h2>
        <span class="group-count">${g.rows.length}</span>
      </div>
      ${g.rows.map((f) => issueRow(rv, f)).join("")}`).join("");
    html += `</div>`;

    if (dismissed.length) {
      html += `<p class="dismissed-toggle"><button type="button" class="btn btn-sm" id="btn-toggle-dismissed">${state.showDismissed ? "Hide dismissed" : "Show dismissed"}</button></p>`;
      if (state.showDismissed) {
        html += `
          <div class="card issue-list dismissed-card">
            <div class="group-head">
              <span class="status-dot status-ignored" aria-hidden="true"></span>
              <h2>Dismissed</h2>
              <span class="group-count">${dismissed.length}</span>
            </div>
            ${dismissed.map((f) => issueRow(rv, f)).join("")}
          </div>`;
      }
    }
    return html;
  }

  function issueRow(rv, f) {
    const href = repoHref(rv.repository.full_name, "/issue/" + encodeURIComponent(f.id));
    const savings = Number(f.est_monthly_savings_usd || 0);
    const zero = savings === 0 ? " is-zero" : "";
    return `
      <a class="issue-row" href="${esc(href)}">
        <span class="status-dot status-${esc(f.status)}" aria-hidden="true"></span>
        <div class="issue-title-block">
          <div class="issue-title">${esc(displayTitle(f))}</div>
          <div class="issue-file">${esc(workflowFile(f.workflow_path))}</div>
        </div>
        <div class="issue-file">${esc(workflowFile(f.workflow_path))}</div>
        <div class="issue-save money${zero}">${money(savings)} <span class="per">/ month</span></div>
      </a>`;
  }

  function renderIssue(dash, route) {
    const root = document.getElementById("app-root");
    if (!root) return;
    const rv = findRepoView(dash, route.owner, route.name);
    if (!rv) {
      renderNotFound("repo");
      return;
    }
    const f = repoFindings(dash, rv.repository.id).find((x) => x.id === route.issueID);
    if (!f) {
      renderNotFound("issue");
      return;
    }
    const pr = findPR(dash.prs, f.id);
    const back = repoHref(rv.repository.full_name);
    const summary = issueSummary(f);
    const savings = Number(f.est_monthly_savings_usd || 0);
    const saveText = savings > 0
      ? `${money(savings)} per month`
      : (Number(f.est_pr_latency_saved_sec || 0) > 0
        ? `About ${Number(f.est_pr_latency_saved_sec)} seconds less wait on each pull request`
        : "No monthly dollar savings estimated");
    const { name } = splitRepo(rv.repository.full_name);

    let prLine = "";
    if (pr) {
      const isDraft = pr.state === "draft";
      const isReady = pr.state === "open_ready";
      const isMerged = pr.state === "merged";
      let step = "Checking CI";
      if (isDraft && pr.benchmark_status === "pass1_priming") step = "Preparing the cache";
      if (isReady) step = "Ready to merge";
      if (isMerged) step = "Merged";
      prLine = `<div><dt>Pull request</dt><dd>#${esc(pr.github_pr_number)} · ${esc(step)}</dd></div>`;
    }

    root.innerHTML = `
      <header class="page-bar">
        <nav class="crumbs">
          <a href="/">Repositories</a><span>/</span>
          <a href="${esc(back)}">${esc(name)}</a><span>/</span>
          <a href="${esc(back)}">Issues</a>
        </nav>
        <h1>${esc(displayTitle(f))}</h1>
      </header>
      <div class="page-body issue-layout">
        <div class="issue-main">
          <p class="issue-copy">${esc(summary)}</p>
          ${renderDiff(f.unified_diff_preview, f.workflow_path, !rv.is_sample)}
        </div>
        <aside class="card issue-side">
          <dl>
            <div><dt>Savings</dt><dd class="save-dd">${esc(saveText)}</dd></div>
            <div><dt>Workflow</dt><dd class="wf">${esc(workflowFile(f.workflow_path))}</dd></div>
            <div>
              <dt>Status</dt>
              <dd class="status-row"><span class="status-dot status-${esc(f.status)}" aria-hidden="true"></span>${esc(statusTitle(f.status))}</dd>
            </div>
            ${prLine}
          </dl>
          <div class="side-divider"></div>
          ${renderIssueActions(rv, f, pr)}
          <div class="side-divider"></div>
          ${renderIssueChat(f)}
        </aside>
      </div>`;
    document.getElementById("btn-explain")?.addEventListener("click", () => askFinding(f.id, false));
    document.getElementById("chat-form")?.addEventListener("submit", (e) => {
      e.preventDefault();
      askFinding(f.id, true);
    });
  }

  function renderIssueChat(f) {
    return `
      <div class="issue-chat">
        <button type="button" class="btn" id="btn-explain"${state.chatBusy ? " disabled" : ""}>Explain this change</button>
        ${state.explainText ? `<p class="chat-answer">${esc(state.explainText)}</p>` : ""}
        <form id="chat-form" class="chat-form">
          <label class="sr-only" for="chat-input">Ask about this change</label>
          <input id="chat-input" class="input" type="text" placeholder="Ask about this change" autocomplete="off" value="${esc(state.chatQuestion)}" />
          <button type="submit" class="btn"${state.chatBusy ? " disabled" : ""}>Ask</button>
        </form>
        ${state.chatAnswer ? `<p class="chat-answer">${esc(state.chatAnswer)}</p>` : ""}
      </div>`;
  }

  function renderIssueActions(rv, f, pr) {
    const sample = !!rv.is_sample;
    let html = `<div class="actions">`;
    if (sample) {
      if (f.status === "open") {
        html += `<button type="button" class="btn btn-primary js-finding-action" data-id="${esc(f.id)}" data-action="open_draft_pr">Open pull request</button>`;
        html += `<button type="button" class="btn js-finding-action" data-id="${esc(f.id)}" data-action="snooze_30d">Later</button>`;
        html += `<button type="button" class="btn js-finding-action" data-id="${esc(f.id)}" data-action="ignore">Dismiss</button>`;
      } else if (f.status === "snoozed" || f.status === "ignored") {
        html += `<button type="button" class="btn btn-primary js-finding-action" data-id="${esc(f.id)}" data-action="reopen">Reopen</button>`;
      }
    } else if (f.status === "open") {
      html += `<button type="button" class="btn js-finding-action" data-id="${esc(f.id)}" data-action="snooze_30d">Later</button>`;
      html += `<button type="button" class="btn js-finding-action" data-id="${esc(f.id)}" data-action="ignore">Dismiss</button>`;
    } else if (f.status === "snoozed" || f.status === "ignored") {
      html += `<button type="button" class="btn btn-primary js-finding-action" data-id="${esc(f.id)}" data-action="reopen">Reopen</button>`;
    }
    html += `</div>`;

    if (sample && pr) {
      const isDraft = pr.state === "draft";
      const isReady = pr.state === "open_ready";
      const isMerged = pr.state === "merged";
      let step = "Checking CI";
      if (isDraft && pr.benchmark_status === "pass1_priming") step = "Preparing the cache";
      if (isReady) step = "Ready to merge";
      if (isMerged) step = "Merged";
      let prAction = "";
      if (isDraft) {
        prAction = `<button type="button" class="btn btn-primary js-finding-action" data-id="${esc(f.id)}" data-action="simulate_ci_pass">${pr.benchmark_status === "pass1_priming" ? "Continue check" : "Confirm savings"}</button>`;
      } else if (isReady) {
        prAction = `<button type="button" class="btn btn-primary js-finding-action" data-id="${esc(f.id)}" data-action="merge_pr">Merge</button>`;
      }
      if (prAction) html += `<div class="actions">${prAction}</div>`;
    }
    return html;
  }

  function renderSavingsTab(dash, rv) {
    const rows = repoSavings(dash, rv.repository.id);
    if (!rows.length) {
      return `<div class="card empty-state"><h2>No confirmed savings</h2><p>Savings appear here after a change has been merged and measured.</p></div>`;
    }
    const total = rows.reduce((sum, rs) => sum + Number(rs.realized_monthly_usd || 0), 0);
    return `
      <div class="card">
        <table class="data-table">
          <thead>
            <tr>
              <th>Before</th>
              <th>After</th>
              <th>Runs</th>
              <th class="col-num">Saved</th>
            </tr>
          </thead>
          <tbody>
            ${rows.map((rs) => `
              <tr>
                <td class="money">${money3(rs.baseline_cost_per_run)} / run</td>
                <td class="money">${money3(rs.post_merge_cost_per_run)} / run</td>
                <td class="num">${esc(rs.post_merge_runs_count)}</td>
                <td class="col-num money saved">${money(rs.realized_monthly_usd)} / month</td>
              </tr>`).join("")}
          </tbody>
          <tfoot>
            <tr>
              <td colspan="3">Total</td>
              <td class="col-num money saved">${money(total)} / month</td>
            </tr>
          </tfoot>
        </table>
      </div>`;
  }

  function renderCacheTab(dash, rv) {
    const used = Number(rv.cache_active_gb || 0);
    const sentence = rv.near_ten_gb_cliff
      ? `This repository is using ${used.toFixed(1)} GB of the 10 GB cache limit, which is close to full.`
      : `This repository is using ${used.toFixed(1)} GB of the 10 GB cache limit.`;
    const snippet = dash.probe_snippet_yaml || "";
    const warn = rv.near_ten_gb_cliff ? " is-warn" : "";
    return `
      <div class="card cache-card">
        <div><span class="cache-figure">${esc(used.toFixed(1))} GB</span><span class="cache-of">of 10 GB</span></div>
        <div class="meter meter-lg" aria-hidden="true">${meterFill(rv)}</div>
        <p class="cache-copy${warn}">${esc(sentence)}</p>
      </div>
      <details class="card snippet-card">
        <summary>Runner stats snippet</summary>
        <div class="snippet-inner">
          <p>Add these steps to a workflow if you want CPU and memory readings from the runner.</p>
          <textarea class="snippet-box" id="runner-snippet" readonly>${esc(snippet)}</textarea>
          <p><button type="button" class="btn" id="btn-copy-snippet">Copy snippet</button></p>
        </div>
      </details>`;
  }

  function renderDiff(diffText, workflowPath, copyPrimary) {
    if (!diffText) return `<div class="empty-state"><p>No file change is available for this issue.</p></div>`;
    const rawLines = diffText.replace(/\r\n/g, "\n").split("\n");
    if (rawLines[rawLines.length - 1] === "") rawLines.pop();

    let oldNum = 0;
    let newNum = 0;
    const rows = [];
    const wordMarks = new Map();

    for (let i = 0; i < rawLines.length; ) {
      if (!rawLines[i].startsWith("-") || rawLines[i].startsWith("--- ")) { i++; continue; }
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
          wordMarks.set(i + k, [p, s]);
          wordMarks.set(d + k, [p, s]);
        }
      }
      i = a > d ? a : d;
    }

    const markLine = (text, idx) => {
      const m = wordMarks.get(idx);
      if (!m) return esc(text);
      const [p, s] = m;
      const mid = text.slice(p, text.length - s);
      if (!mid) return esc(text);
      return esc(text.slice(0, p)) + `<mark>${esc(mid)}</mark>` + esc(text.slice(text.length - s));
    };

    for (let li = 0; li < rawLines.length; li++) {
      const line = rawLines[li];
      if (line.startsWith("--- ") || line.startsWith("+++ ")) continue;
      if (line.startsWith("@@")) {
        const m = /^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@/.exec(line);
        if (m) {
          oldNum = parseInt(m[1], 10);
          newNum = parseInt(m[2], 10);
        }
        rows.push(`<tr class="d-hunk"><td class="diff-num"></td><td class="diff-num"></td><td class="diff-sign"></td><td class="diff-code">${esc(line)}</td></tr>`);
        continue;
      }
      if (line.startsWith("+")) {
        rows.push(`<tr class="d-add"><td class="diff-num"></td><td class="diff-num">${newNum++}</td><td class="diff-sign">+</td><td class="diff-code">${markLine(line.slice(1), li)}</td></tr>`);
      } else if (line.startsWith("-")) {
        rows.push(`<tr class="d-del"><td class="diff-num">${oldNum++}</td><td class="diff-num"></td><td class="diff-sign">-</td><td class="diff-code">${markLine(line.slice(1), li)}</td></tr>`);
      } else {
        const content = line.startsWith(" ") ? line.slice(1) : line;
        rows.push(`<tr><td class="diff-num">${oldNum++}</td><td class="diff-num">${newNum++}</td><td class="diff-sign"></td><td class="diff-code">${esc(content)}</td></tr>`);
      }
    }

    const encoded = encodeURIComponent(diffText);
    const copyClass = copyPrimary ? "btn btn-primary" : "btn";
    return `
      <div class="card diff-block">
        <div class="diff-toolbar panel-head">
          <span>${esc(workflowFile(workflowPath) || "workflow.yml")}</span>
          <div class="diff-actions">
            <button type="button" class="${copyClass} js-copy-diff" data-diff="${encoded}">Copy patch</button>
            <button type="button" class="btn js-dl-patch" data-diff="${encoded}" data-filename="change.patch">Download patch</button>
          </div>
        </div>
        <div class="diff-frame">
          <table class="diff-table"><tbody>${rows.join("")}</tbody></table>
        </div>
      </div>`;
  }

  function rewriteRegression(text) {
    const raw = String(text || "");
    if (raw.includes("concurrency") && raw.toLowerCase().includes("cancel")) {
      return "This pull request removes automatic cancellation of outdated runs, so older commits can keep using CI minutes.";
    }
    if (raw.includes("paths") && raw.includes("pull_request")) {
      return "This pull request removes the path filter, so documentation-only changes will run the full workflow.";
    }
    const rate = /increased from `?\$([0-9.]+)`? to `?\$([0-9.]+)`?/.exec(raw);
    if (rate) {
      return "The estimated cost per run increased from $" + rate[1] + " to $" + rate[2] + ".";
    }
    return plain(raw);
  }

  function renderSignIn() {
    const root = document.getElementById("app-root");
    if (!root) return;
    root.hidden = false;
    root.innerHTML = `
      <header class="page-bar"><h1>Sign in</h1></header>
      <div class="page-body">
        <div class="card empty-state">
          <h2>Sign in with GitHub</h2>
          <p>Sign in to see the repositories for your account and organizations.</p>
          <a class="btn btn-primary" href="/auth/github">Sign in with GitHub</a>
        </div>
      </div>`;
  }

  function workspaceOrgs() {
    const fromSession = (state.session.orgs || []).filter(Boolean);
    if (fromSession.length) return fromSession;
    const owners = [];
    for (const rv of (state.dashboard && state.dashboard.repositories) || []) {
      const owner = splitRepo(rv.repository && rv.repository.full_name).owner;
      if (owner && !owners.includes(owner)) owners.push(owner);
    }
    if (!owners.length && state.session.login) owners.push(state.session.login);
    return owners;
  }

  function renderSettings() {
    const root = document.getElementById("app-root");
    if (!root) return;
    const oauth = !!state.session.oauth_required;
    const signedIn = !!state.session.signed_in;
    const login = state.session.login || "";
    const orgs = workspaceOrgs();
    const orgOptions = orgs.map((org) => `<option value="${esc(org)}">${esc(org)}</option>`).join("");
    root.innerHTML = `
      <header class="page-bar">
        <h1>Settings</h1>
        <p class="summary">Account, billing, and Slack reports for this workspace.</p>
      </header>
      <div class="page-body settings-stack">
        <div class="card settings-card">
          <h2>Account</h2>
          ${oauth
            ? (signedIn
              ? `<p>Signed in as ${esc(login)}.</p><p><a class="btn" href="/auth/logout">Sign out</a></p>`
              : `<p>Sign in to manage this workspace.</p><p><a class="btn btn-primary" href="/auth/github">Sign in with GitHub</a></p>`)
            : `<p>This local workspace does not require sign-in.</p>`}
        </div>
        <div class="card settings-card">
          <h2>Plan</h2>
          <p>Upgrade to add more private repositories.</p>
          ${state.session.billing_configured
            ? `<form id="billing-form" class="settings-form">
                <label for="billing-org">Organization</label>
                <select id="billing-org" class="input">${orgOptions || `<option value="${esc(login)}">${esc(login || "Workspace")}</option>`}</select>
                <div class="actions-row">
                  <button type="submit" class="btn btn-primary" data-plan="pro">Upgrade to Pro</button>
                  <button type="button" class="btn" id="btn-upgrade-team">Upgrade to Team</button>
                </div>
              </form>`
            : `<p class="muted">Billing is not configured on this server.</p>`}
        </div>
        <div class="card settings-card">
          <h2>Slack reports</h2>
          <p>Send a monthly savings report to a Slack channel.</p>
          <form id="slack-form" class="settings-form">
            <label for="slack-org">Organization</label>
            <select id="slack-org" class="input">${orgOptions || `<option value="${esc(login)}">${esc(login || "Workspace")}</option>`}</select>
            <label for="slack-url">Slack webhook URL</label>
            <input id="slack-url" class="input" type="url" placeholder="https://hooks.slack.com/services/..." autocomplete="off" />
            <button type="submit" class="btn btn-primary">Save Slack webhook</button>
          </form>
        </div>
        ${oauth ? "" : `
        <div class="card settings-card">
          <h2>Sample data</h2>
          <p>Reset the local sample repositories used for exploring this workspace.</p>
          <p><button type="button" class="btn" id="btn-reset-sample-settings">Reset sample data</button></p>
        </div>`}
        ${state.settingsError ? `<p class="add-error" role="alert">${esc(state.settingsError)}</p>` : ""}
        ${state.settingsNote ? `<p class="muted">${esc(state.settingsNote)}</p>` : ""}
      </div>`;
    document.getElementById("billing-form")?.addEventListener("submit", (e) => startCheckout(e, "pro"));
    document.getElementById("btn-upgrade-team")?.addEventListener("click", (e) => startCheckout(e, "team"));
    document.getElementById("slack-form")?.addEventListener("submit", saveSlackWebhook);
    document.getElementById("btn-reset-sample-settings")?.addEventListener("click", resetSampleData);
  }

  function render() {
    const route = parseRoute();
    applyRewrite(route);
    setCurrentNav(route);
    showTool(route);
    renderAccount();

    if (route.view === "audit" || route.view === "compare") {
      if (state.dashboard) renderSidebar(state.dashboard);
      if (route.view === "audit" && !state.studioRan && document.body.dataset.initialTab !== "audit") {
        runStudioAudit();
      }
      if (route.view === "compare" && !state.compareRan) runCompare();
      return;
    }

    if (state.loading) {
      renderLoading();
      return;
    }
    if (state.session.oauth_required && !state.session.signed_in) {
      renderSidebar({ repositories: [] });
      renderSignIn();
      return;
    }
    if (route.view === "settings") {
      if (state.dashboard) renderSidebar(state.dashboard);
      renderSettings();
      return;
    }
    if (state.loadError) {
      renderError();
      return;
    }
    const dash = state.dashboard;
    if (!dash) {
      renderLoading();
      return;
    }
    renderSidebar(dash);
    setCurrentNav(route);

    if (route.view === "home") renderHome(dash);
    else if (route.view === "repo") renderRepo(dash, route);
    else if (route.view === "issue") renderIssue(dash, route);
    else renderNotFound("repo");

    document.getElementById("btn-toggle-dismissed")?.addEventListener("click", () => {
      state.showDismissed = !state.showDismissed;
      render();
    });
    document.getElementById("btn-copy-snippet")?.addEventListener("click", async () => {
      const box = document.getElementById("runner-snippet");
      try {
        await copyText(box ? box.value : "");
        toast("Copied");
      } catch (_) {
        toast("Could not copy", true);
      }
    });
  }

  async function copyText(text) {
    if (!navigator.clipboard || typeof navigator.clipboard.writeText !== "function") {
      throw new Error("clipboard unavailable");
    }
    await navigator.clipboard.writeText(text);
  }

  async function fetchSession() {
    try {
      const res = await fetch("/api/v1/session");
      if (res.ok) state.session = await res.json();
    } catch (_) {}
  }

  async function fetchDashboard() {
    try {
      await fetchSession();
      if (state.session.oauth_required && !state.session.signed_in) {
        state.dashboard = { repositories: [], findings: [], prs: [], realized_savings: [] };
        state.loadError = "";
        return;
      }
      const res = await fetch("/api/v1/dashboard");
      if (res.status === 401) {
        state.session.signed_in = false;
        state.dashboard = { repositories: [], findings: [], prs: [], realized_savings: [] };
        state.loadError = "";
        return;
      }
      if (!res.ok) throw new Error("Could not load repositories");
      state.dashboard = await res.json();
      state.loadError = "";
    } catch (err) {
      state.loadError = err.message || "Could not load repositories";
    } finally {
      state.loading = false;
      render();
    }
  }

  async function askFinding(findingID, chat) {
    const question = chat ? (document.getElementById("chat-input")?.value || state.chatQuestion || "") : "";
    if (chat) state.chatQuestion = question;
    state.chatBusy = true;
    render();
    try {
      const res = await fetch(chat ? "/api/v1/chat" : "/api/v1/findings/explain", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ finding_id: findingID, question })
      });
      const data = await res.json();
      if (!res.ok) throw new Error(data.message || "Could not answer that question");
      if (chat) state.chatAnswer = data.answer || "";
      else state.explainText = data.answer || "";
    } catch (err) {
      toast(err.message, true);
    } finally {
      state.chatBusy = false;
      render();
    }
  }

  async function startCheckout(e, plan) {
    e.preventDefault();
    state.settingsError = "";
    state.settingsNote = "";
    const login = document.getElementById("billing-org")?.value || state.session.login || "";
    try {
      const res = await fetch("/api/v1/billing/checkout", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ plan, login })
      });
      const data = await res.json();
      if (!res.ok) throw new Error(data.message || "Could not start checkout");
      if (data.url) location.href = data.url;
    } catch (err) {
      state.settingsError = err.message || "Could not start checkout";
      render();
    }
  }

  async function saveSlackWebhook(e) {
    e.preventDefault();
    state.settingsError = "";
    state.settingsNote = "";
    const login = document.getElementById("slack-org")?.value || state.session.login || "";
    const webhookURL = document.getElementById("slack-url")?.value || "";
    try {
      const res = await fetch("/api/v1/settings/slack", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ login, webhook_url: webhookURL })
      });
      const data = await res.json();
      if (!res.ok) throw new Error(data.message || "Could not save the Slack webhook");
      state.settingsNote = "Slack webhook saved.";
    } catch (err) {
      state.settingsError = err.message || "Could not save the Slack webhook";
    }
    render();
  }

  async function resetSampleData() {
    const btn = document.getElementById("btn-reset-sample");
    if (btn) btn.disabled = true;
    try {
      const res = await fetch("/api/v1/demo/seed", { method: "POST" });
      const data = await res.json();
      if (!res.ok) throw new Error(data.message || "Could not reset sample data");
      state.dashboard = data;
      state.showDismissed = false;
      toast("Sample data reset");
      if (location.pathname !== "/" || location.hash) {
        location.href = "/";
        return;
      }
      render();
    } catch (err) {
      toast(err.message, true);
    } finally {
      if (btn) btn.disabled = false;
    }
  }

  async function addRepository(e) {
    e.preventDefault();
    const input = document.getElementById("add-repo-input");
    const slug = (input?.value || "").trim();
    state.addError = "";
    if (!slug) {
      state.addError = "Enter a repository as owner/repo.";
      render();
      return;
    }
    state.addLoading = true;
    render();
    try {
      const res = await fetch("/api/v1/audit-github", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ repo: slug })
      });
      const data = await res.json();
      if (!res.ok) throw new Error(data.message || "Could not add that repository");
      state.dashboard = data;
      state.addLoading = false;
      const added = (data.repositories || []).find((rv) => rv.repository.full_name.toLowerCase() === slug.toLowerCase());
      if (added) {
        location.href = repoHref(added.repository.full_name);
        return;
      }
      render();
    } catch (err) {
      state.addLoading = false;
      state.addError = err.message || "Could not add that repository";
      render();
    }
  }

  async function runStudioAudit() {
    const editor = document.getElementById("studio-yaml-input");
    const out = document.getElementById("studio-results");
    const btn = document.getElementById("btn-run-studio");
    if (!editor || !out) return;
    state.studioRan = true;
    if (btn) btn.disabled = true;
    try {
      const res = await fetch("/api/v1/analyze-yaml", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ path: ".github/workflows/ci.yml", yaml: editor.value })
      });
      const data = await res.json();
      if (!res.ok) {
        out.innerHTML = `<p class="danger-text">${esc(data.message)}</p>`;
        return;
      }
      let html = "";
      if (Array.isArray(data.secret_warnings) && data.secret_warnings.length) {
        html += `<p class="warn-text">A secret was removed from the output.</p>`;
      }
      const findings = data.findings || [];
      if (!findings.length) {
        html += `<p class="muted">No issues found.</p>`;
      } else {
        html += findings.map((f) => `
          <article class="result">
            <div class="result-head">
              <strong>${esc(displayTitle(f))}</strong>
              <span class="money">${money(f.est_monthly_savings_usd)} / month</span>
            </div>
            <p>${esc(issueSummary(f))}</p>
            ${renderDiff(f.unified_diff_preview, f.workflow_path, false)}
          </article>`).join("");
      }
      out.innerHTML = html;
    } catch (err) {
      out.innerHTML = `<p class="danger-text">${esc(err.message)}</p>`;
    } finally {
      if (btn) btn.disabled = false;
    }
  }

  async function runCompare() {
    const b = document.getElementById("compare-before-yaml");
    const a = document.getElementById("compare-after-yaml");
    const out = document.getElementById("compare-result");
    if (!b || !a || !out) return;
    state.compareRan = true;
    try {
      const res = await fetch("/api/v1/firewall/evaluate", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ before_yaml: b.value, after_yaml: a.value, monthly_runs: 200 })
      });
      const data = await res.json();
      if (!res.ok) throw new Error(data.message || "Could not compare these workflows");
      if (!data.has_cost_increase) {
        out.innerHTML = `<div class="notice is-ok">This pull request does not raise monthly cost.</div>`;
      } else {
        const list = (data.regressions || []).map((r) => `<li>${esc(rewriteRegression(r))}</li>`).join("");
        out.innerHTML = `<div class="notice is-bad"><p>This pull request would cost ${money(data.monthly_delta_usd)} more per month.</p><ul class="compare-list">${list}</ul></div>`;
      }
    } catch (err) {
      out.innerHTML = `<p class="danger-text">${esc(err.message)}</p>`;
    }
  }

  document.addEventListener("click", async (e) => {
    const preset = e.target.closest(".js-preset-btn");
    if (preset && preset.dataset.preset) {
      const editor = document.getElementById("studio-yaml-input");
      if (editor && YAML_PRESETS[preset.dataset.preset]) {
        editor.value = YAML_PRESETS[preset.dataset.preset];
        runStudioAudit();
      }
      return;
    }

    const cp = e.target.closest(".js-copy-diff");
    if (cp && cp.dataset.diff) {
      try {
        await copyText(decodeURIComponent(cp.dataset.diff));
        toast("Copied");
      } catch (_) {
        toast("Could not copy", true);
      }
      return;
    }

    const dl = e.target.closest(".js-dl-patch");
    if (dl && dl.dataset.diff) {
      const blob = new Blob([decodeURIComponent(dl.dataset.diff)], { type: "text/x-diff" });
      const url = URL.createObjectURL(blob);
      const link = document.createElement("a");
      link.href = url;
      link.download = dl.dataset.filename || "change.patch";
      link.click();
      URL.revokeObjectURL(url);
      return;
    }

    const act = e.target.closest(".js-finding-action");
    if (act && act.dataset.id && act.dataset.action) {
      act.disabled = true;
      try {
        const res = await fetch("/api/v1/findings/action", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ finding_id: act.dataset.id, action: act.dataset.action })
        });
        const data = await res.json();
        if (!res.ok) throw new Error(data.message || "Could not update this issue");
        state.dashboard = data;
        render();
      } catch (err) {
        toast(err.message, true);
        act.disabled = false;
      }
    }
  });

  document.addEventListener("DOMContentLoaded", () => {
    const initial = document.body.dataset.initialTab || "home";
    if (initial === "audit") {
      document.getElementById("app-root").hidden = true;
    }

    document.getElementById("btn-reset-sample")?.addEventListener("click", resetSampleData);
    document.getElementById("btn-reset-sample-mobile")?.addEventListener("click", resetSampleData);
    document.getElementById("studio-audit-form")?.addEventListener("submit", (e) => {
      e.preventDefault();
      runStudioAudit();
    });
    document.getElementById("studio-yaml-input")?.addEventListener("keydown", (e) => {
      if ((e.metaKey || e.ctrlKey) && e.key === "Enter") {
        e.preventDefault();
        runStudioAudit();
      }
    });
    document.getElementById("btn-run-compare")?.addEventListener("click", runCompare);

    window.addEventListener("hashchange", render);
    window.addEventListener("popstate", render);

    render();
    fetchDashboard();
  });
})();
