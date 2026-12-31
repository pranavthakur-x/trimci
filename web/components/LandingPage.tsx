"use client";

import Link from "next/link";
import { useState } from "react";
import {
  ArrowRight,
  ArrowUpRight,
  ChevronDown,
  FileCode2,
  GitCompareArrows,
  GitPullRequest,
  Menu,
  X,
} from "lucide-react";
import { Brand, GitHubMark } from "./Brand";
import { useWorkspace } from "./WorkspaceProvider";

const steps = [
  {
    title: "Find wasted minutes",
    copy: "Paste a workflow or scan a repository. See which jobs use expensive runners, repeat work or miss a cache.",
    icon: FileCode2,
    link: "Review a workflow",
    href: "/audit",
  },
  {
    title: "Review the change",
    copy: "Inspect proposed diffs against repository evidence, test fixes in the editor, and ask the finding assistant for safer revisions.",
    icon: GitCompareArrows,
    link: "Try workflow review",
    href: "/audit",
  },
  {
    title: "Measure the result",
    copy: "For tracked pull requests, compare median cost per run before and after the merge. See the run count behind the result.",
    icon: GitPullRequest,
    link: "Explore the workspace",
    href: "/app",
  },
];

const questions = [
  [
    "Do I need to connect GitHub?",
    "Sign in with GitHub and create or join an organization. Organization admins can choose which repositories to connect.",
  ],
  [
    "How are savings calculated?",
    "A pasted workflow uses your monthly runs, billed minutes per job and runner rates. Repository reviews use available job history. Estimates exclude included usage and discounts. Several changes can affect the same minutes, so their savings can overlap.",
  ],
  [
    "Can TrimCI change my repository?",
    "Pasting YAML and scanning from the workspace are read-only. For an installed repository, you can opt into draft pull requests through its configuration. Your team reviews and merges changes in GitHub.",
  ],
  [
    "What gets sent to an AI model?",
    "Workflow reviews use local checks by default. Optional AI review sends a summary of job dependencies, runner types, action names and recognized commands to the configured provider. It omits raw scripts, logs and environment values. Finding chat is separate and can send a redacted diff.",
  ],
  [
    "What about public repositories?",
    "Standard GitHub-hosted runners are free for public repositories. You can still spot avoidable work and shorten feedback time. Larger or custom runners can have a separate cost.",
  ],
];

export function LandingPage() {
  const { session } = useWorkspace();
  const [menu, setMenu] = useState(false);
  return (
    <div className="landing">
      <section className="alpine">
        <div className="scenery" aria-hidden="true" />
        <header className="mast">
          <Brand />
          <nav
            id="homepage-nav"
            className={menu ? "mastnav expanded" : "mastnav"}
            onClick={() => setMenu(false)}
            aria-label="Primary"
          >
            <a href="#how">How it works</a>
            <Link href="/audit">Workflow review</Link>
            <a href="#pricing">Pricing</a>
            <a href="#faq">FAQ</a>
          </nav>
          <div className="mast-actions">
            {session.signed_in ? (
              <Link className="site-btn ink small" href="/app" prefetch={false}>
                Open workspace
                <ArrowUpRight size={16} />
              </Link>
            ) : (
              <Link className="site-btn ink small" href="/login">
                Sign in
                <ArrowUpRight size={16} />
              </Link>
            )}
            <button
              className="nav-toggle"
              aria-expanded={menu}
              aria-controls="homepage-nav"
              aria-label={menu ? "Close menu" : "Open menu"}
              onClick={() => setMenu(!menu)}
            >
              {menu ? <X /> : <Menu />}
            </button>
          </div>
        </header>
        <div className="hero-copy">
          <h1>
            Faster CI. <span>Lower bills.</span>
          </h1>
          <p>
            TrimCI finds wasted GitHub Actions minutes and shows you the exact
            workflow changes to cut costs.
          </p>
          <div className="hero-links">
            <Link className="site-btn sun" href="/audit">
              Review a workflow <ArrowRight size={18} />
            </Link>
            <Link
              className="site-btn cloud"
              href={session.signed_in ? "/app?select_repos=1" : "/login"}
            >
              <GitHubMark size={18} /> Connect GitHub
            </Link>
          </div>
        </div>
      </section>
      <main>
        <section className="story site-section" id="how">
          <h2>How it works</h2>
          <div className="step-list">
            {steps.map(({ title, copy, icon: Icon, href, link }, i) => (
              <div key={title}>
                <div className="step-number">
                  <Icon size={22} />
                  <span>0{i + 1}</span>
                </div>
                <h3>{title}</h3>
                <p>{copy}</p>
                <Link className="story-link" href={href}>
                  {link}
                  <ArrowRight size={15} />
                </Link>
              </div>
            ))}
          </div>
        </section>
        <section className="price-band" id="pricing">
          <div className="site-section">
            <h2>Pricing</h2>
            <p className="site-deck">
              Pay for the work you run with shared organization credits.
            </p>
            <div className="plan-list">
              <div className="plan-credit-card">
                <div className="plan-credit-copy">
                  <h3>Organization credits</h3>
                  <p>
                    Workflow reviews and finding assistant replies use one
                    credit each. An initial repository scan uses one credit per
                    repository. Eligible pull request guardrail checks for
                    changed workflow files use one credit each. Organization
                    settings and observations are free.
                  </p>
                </div>
                <Link href="/settings#billing" className="site-btn ink">
                  View credits <ArrowRight size={16} />
                </Link>
              </div>
            </div>
          </div>
        </section>
        <section id="faq" className="site-section faq">
          <h2>Questions</h2>
          <div>
            {questions.map(([q, a]) => (
              <details key={q}>
                <summary>
                  {q}
                  <ChevronDown size={19} />
                </summary>
                <p>{a}</p>
              </details>
            ))}
          </div>
        </section>
      </main>
      <footer className="site-footer">
        <Brand />
        <a href="#how">How it works</a>
        <Link href="/audit">Review a workflow</Link>
        <Link href="/app">
          Workspace <ArrowUpRight size={14} />
        </Link>
      </footer>
    </div>
  );
}
