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
import { ProductStage } from "./ProductStage";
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
    copy: "Inspect a small YAML diff. Check the cost of a proposed change against your current workflow before you merge.",
    icon: GitCompareArrows,
    link: "Compare workflows",
    href: "/compare",
  },
  {
    title: "Measure the result",
    copy: "For tracked pull requests, compare median cost per run before and after the merge. See the run count behind the result.",
    icon: GitPullRequest,
    link: "Explore the workspace",
    href: "/app",
  },
];

const plans = [
  {
    name: "Free",
    price: 0,
    limits: "1 private repository",
    detail: "Review YAML, compare changes and try the workspace with sample data.",
    href: "/audit",
    cta: "Try a review",
  },
  {
    name: "Pro",
    price: 99,
    limits: "Up to 15 private repositories",
    detail: "Track opportunities, draft pull requests and post-merge results across your team’s repos.",
    href: "/settings#billing",
    cta: "View Pro in settings",
  },
  {
    name: "Team",
    price: 299,
    limits: "Unlimited private repositories",
    detail: "Bring all your private repositories into the same workflow for reviews and cost tracking.",
    href: "/settings#billing",
    cta: "View Team in settings",
  },
];

const questions = [
  [
    "Do I need to connect GitHub?",
    "You can paste a workflow or open an example without an account. To track private repositories and follow changes after merge, install the GitHub App on the repositories you choose.",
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
  const signIn = session.oauth_required && !session.signed_in;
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
            <Link href="/compare">Compare workflows</Link>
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
              <>
                <Link className="site-btn cloud small" href="/login" style={{ marginRight: 8 }}>
                  Sign in
                </Link>
                <Link className="site-btn ink small" href="/register">
                  Get started
                  <ArrowUpRight size={16} />
                </Link>
              </>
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
            TrimCI finds wasted GitHub Actions minutes and shows you the exact workflow changes to cut costs.
          </p>
          <div className="hero-links">
            <Link className="site-btn sun" href="/audit">
              Review a workflow <ArrowRight size={18} />
            </Link>
            <Link className="site-btn cloud" href={session.signed_in ? "/app?select_repos=1" : "/register"}>
              <GitHubMark size={18} /> Connect GitHub
            </Link>
          </div>
        </div>
      </section>
      <main>
        <ProductStage />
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
              Start free. Pick a plan by the number of private repositories you track.
            </p>
            <div className="plan-list">
              {plans.map((plan) => (
                <div key={plan.name}>
                  <h3>{plan.name}</h3>
                  <div className="plan-price">
                    ${plan.price}
                    <small> / month</small>
                  </div>
                  <strong>{plan.limits}</strong>
                  <p>{plan.detail}</p>
                  <Link
                    href={signIn && plan.price ? "/login" : plan.href}
                    prefetch={false}
                    className={plan.price === 99 ? "site-btn ink" : "site-btn cloud"}
                  >
                    {signIn && plan.price ? "Sign in with GitHub" : plan.cta} <ArrowRight size={16} />
                  </Link>
                </div>
              ))}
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
