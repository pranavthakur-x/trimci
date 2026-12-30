"use client";

import Link from "next/link";
import { useState } from "react";
import { ArrowRight, ArrowUp, Check, ChevronDown, RotateCcw } from "lucide-react";
import { AnimatePresence, motion } from "motion/react";
import { NumberTicker, SPRING_SNAPPY } from "./MotionPrimitives";
import { ProductStage } from "./ProductStage";
import { useWorkspace } from "./WorkspaceProvider";
import { MagicCard } from "./ui/magic-card";

const BAR_DATA = [
  { label: "Wk 1", val: 30, saved: "$42/mo", note: "18% lower spend" },
  { label: "Wk 2", val: 46, saved: "$78/mo", note: "31% lower spend" },
  { label: "Wk 3", val: 62, saved: "$112/mo", note: "44% lower spend" },
  { label: "Wk 4", val: 80, saved: "$148/mo", note: "56% lower spend" },
  { label: "Now", val: 100, saved: "$174/mo", note: "64% lower across 3 repos" },
];

const QA_ITEMS = [
  { q: "Is this safe to merge?", a: "Yes. Required status checks keep the exact same names." },
  { q: "Will it touch my comments?", a: "Never. Every inline comment and blank line stays intact." },
];

const PLANS = [
  {
    name: "Free",
    price: "$0",
    detail: "1 private repo + unlimited public repos",
    copy: "Audit your workflows, preview diffs, and open your first draft pull request.",
  },
  {
    name: "Pro",
    price: "$99",
    detail: "Up to 15 private repositories",
    copy: "Automatic draft PRs, live CI checks, pull request cost alerts, and cache cleanup.",
    featured: true,
  },
  {
    name: "Team",
    price: "$299",
    detail: "Unlimited private repositories",
    copy: "Custom runner pricing, runner CPU & memory telemetry, and monthly Slack reports.",
  },
];

const FAQS = [
  {
    q: "Does TrimCI edit my workflows or ping reviewers automatically?",
    a: "No. Every suggestion opens as a quiet draft pull request so nobody gets pinged until CI passes and you decide to review it.",
  },
  {
    q: "How do I know the savings numbers are real?",
    a: "TrimCI estimates savings from your recent GitHub Actions runs before you merge, then compares real job runs for 14 days after merge.",
  },
  {
    q: "Can I try it without connecting GitHub OAuth?",
    a: "Yes. Open the workspace to explore sample repositories, paste any workflow YAML, or audit a public GitHub repo in one click.",
  },
];

export function LandingPage() {
  const { session } = useWorkspace();
  const [barIdx, setBarIdx] = useState(4);
  const [prState, setPrState] = useState<"pending" | "approved" | "snoozed">("pending");
  const [qaIdx, setQaIdx] = useState(0);
  const [cacheCleaned, setCacheCleaned] = useState(false);
  const [openFaq, setOpenFaq] = useState<number | null>(0);

  const primaryHref = session.oauth_required && !session.signed_in ? "/auth/github" : "/app";
  const primaryLabel = session.oauth_required && !session.signed_in ? "Sign in with GitHub" : "Open workspace";
  const activeBar = BAR_DATA[barIdx];
  const activeQA = QA_ITEMS[qaIdx];

  return (
    <div className="min-h-screen bg-[#0b0b0c] text-zinc-100 antialiased">
      {/* Sticky Minimal Top Navigation */}
      <header className="sticky top-0 z-40 border-b border-white/6 bg-[#0b0b0c]/85 backdrop-blur-md">
        <div className="mx-auto flex h-15 max-w-[1120px] items-center justify-between gap-4 px-6">
          <Link href="/" className="inline-flex items-center gap-2.5 text-[15px] font-semibold tracking-tight text-zinc-50">
            <span className="grid h-6 w-6 place-items-center rounded-md bg-zinc-50 text-[#0b0b0c]" aria-hidden="true">
              <svg width="13" height="13" viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="2.3">
                <path d="M2.5 4h11M8 4v9.5M4.5 13.5h7" />
              </svg>
            </span>
            <span>TrimCI</span>
          </Link>

          <nav className="hidden items-center gap-7 text-[13.5px] text-zinc-400 md:flex" aria-label="Primary">
            <a href="#features" className="transition-colors hover:text-zinc-100">Features</a>
            <Link href="/audit" className="transition-colors hover:text-zinc-100">Check a workflow</Link>
            <Link href="/compare" className="transition-colors hover:text-zinc-100">Compare a PR</Link>
            <a href="#pricing" className="transition-colors hover:text-zinc-100">Pricing</a>
            <a href="#faq" className="transition-colors hover:text-zinc-100">FAQ</a>
          </nav>

          <div className="flex items-center gap-3">
            <Link href="/audit" className="hidden text-[13.5px] text-zinc-400 transition-colors hover:text-zinc-100 sm:inline">
              Try YAML check
            </Link>
            <Link
              href={primaryHref}
              className="inline-flex h-8.5 items-center rounded-full bg-zinc-50 px-4 text-[13px] font-medium text-[#0b0b0c] transition-colors hover:bg-zinc-200"
            >
              Try TrimCI
            </Link>
          </div>
        </div>
      </header>

      <main>
        {/* Grok-Style Asymmetric Editorial Hero */}
        <section className="mx-auto max-w-[1120px] px-6 pt-16 pb-10">
          <div className="mb-4 inline-flex items-center gap-2.5 text-xs text-zinc-400">
            <span className="border-r border-white/15 pr-2.5 font-mono font-semibold tracking-wider text-[#ff5a1f]">
              TRIMCI
            </span>
            <span>GitHub Actions cost optimizer</span>
          </div>

          <div className="mb-10 grid grid-cols-1 items-end gap-8 md:grid-cols-[1.25fr_0.75fr]">
            <div>
              <h1 className="text-4xl font-medium tracking-[-0.04em] text-zinc-50 sm:text-5xl md:text-[58px] md:leading-[1.04]">
                Spend less on GitHub Actions.
                <br />
                Keep pull requests fast.
              </h1>
              <div className="mt-7 flex flex-wrap items-center gap-3">
                <Link
                  href={primaryHref}
                  className="inline-flex h-10 items-center gap-2 rounded-full bg-zinc-50 px-5 text-sm font-medium text-[#0b0b0c] transition-transform hover:bg-zinc-200 active:scale-[0.98]"
                >
                  {primaryLabel}
                  <ArrowRight size={15} aria-hidden="true" />
                </Link>
                <Link
                  href="/audit"
                  className="inline-flex h-10 items-center rounded-full border border-white/15 bg-[#141417] px-5 text-sm font-medium text-zinc-100 transition-colors hover:border-white/25 hover:bg-[#1c1c21]"
                >
                  Check a workflow
                </Link>
              </div>
            </div>

            <p className="max-w-sm text-[15px] leading-relaxed text-zinc-400">
              <strong className="font-medium text-zinc-100">Automatic savings without guesswork.</strong>{" "}
              TrimCI watches your workflow runs, finds wasted runner minutes, and opens quiet draft pull requests ready for your approval.
            </p>
          </div>

          <ProductStage />
        </section>

        {/* Living 3-Column Bento Grid (Grok Reference Pattern + MagicCard Spotlights) */}
        <section id="features" className="mx-auto max-w-[1120px] px-6 py-12">
          <div className="mb-4 h-px bg-white/8" />
          <div className="mb-5 text-xs font-medium text-zinc-500">What TrimCI does</div>

          <div className="grid grid-cols-1 gap-4 md:grid-cols-3">
            {/* Card 1: Realized Savings Rising Bar Chart */}
            <MagicCard className="min-h-[360px]">
              <div className="flex h-full flex-col p-6">
                <div className="mb-2 flex items-baseline justify-between">
                  <h2 className="text-xl font-medium tracking-tight text-zinc-50">Savings</h2>
                  <span className="font-mono text-[10.5px] tracking-wider text-zinc-500">CONFIRMED</span>
                </div>
                <p className="mb-6 text-[13.5px] leading-relaxed text-zinc-400">
                  See what each fix actually saves after it merges—measured from real workflow runs.
                </p>

                <div className="mt-auto flex flex-col gap-3">
                  <div className="rounded-xl border border-white/8 bg-[#1b1b1f] p-3.5">
                    <div className="mb-1 flex items-center justify-between text-[11px] text-zinc-400">
                      <span>Monthly savings</span>
                      <span>3 repositories</span>
                    </div>
                    <div className="text-2xl font-semibold tracking-tight text-zinc-50 tabular-nums">
                      {activeBar.saved}
                    </div>
                    <div className="mt-0.5 text-xs text-zinc-400">
                      {activeBar.label} · {activeBar.note}
                    </div>
                  </div>

                  <div className="grid h-24 grid-cols-5 items-end gap-2">
                    {BAR_DATA.map((b, i) => {
                      const isHot = i === barIdx;
                      return (
                        <button
                          key={b.label}
                          type="button"
                          onMouseEnter={() => setBarIdx(i)}
                          onClick={() => setBarIdx(i)}
                          aria-label={`${b.label}: ${b.saved}`}
                          className="flex h-full items-end bg-transparent p-0"
                        >
                          <motion.span
                            className={`w-full rounded-t-md transition-colors ${
                              isHot ? "bg-[#ff5a1f]" : "bg-zinc-800 hover:bg-zinc-700"
                            }`}
                            initial={{ height: "18%" }}
                            animate={{ height: `${b.val}%` }}
                            transition={SPRING_SNAPPY}
                          />
                        </button>
                      );
                    })}
                  </div>
                </div>
              </div>
            </MagicCard>

            {/* Card 2: Quiet Draft PR Approval */}
            <MagicCard className="min-h-[360px]">
              <div className="flex h-full flex-col p-6">
                <div className="mb-2 flex items-baseline justify-between">
                  <h2 className="text-xl font-medium tracking-tight text-zinc-50">Draft PRs</h2>
                  <span className="font-mono text-[10.5px] tracking-wider text-zinc-500">APPROVAL</span>
                </div>
                <p className="mb-6 text-[13.5px] leading-relaxed text-zinc-400">
                  Changes wait as quiet drafts until CI passes and you are ready to approve.
                </p>

                <div className="mt-auto flex min-h-[175px] items-center">
                  <AnimatePresence mode="wait">
                    {prState === "pending" ? (
                      <motion.div
                        key="pending"
                        initial={{ opacity: 0, scale: 0.96 }}
                        animate={{ opacity: 1, scale: 1 }}
                        exit={{ opacity: 0, scale: 0.96 }}
                        transition={SPRING_SNAPPY}
                        className="w-full rounded-xl border border-white/10 bg-[#1b1b1f] p-4"
                      >
                        <div className="text-[11px] font-medium text-[#ff5a1f]">Needs your OK</div>
                        <div className="mt-1 text-sm font-medium text-zinc-100">Switch lint job to Ubuntu</div>
                        <div className="mt-0.5 text-xs text-zinc-400">Saves $164/mo · CI checks passed</div>
                        <div className="mt-3.5 flex items-center gap-2">
                          <button
                            type="button"
                            onClick={() => setPrState("approved")}
                            className="rounded-lg bg-zinc-100 px-3 py-1.5 text-xs font-medium text-[#0b0b0c] transition-colors hover:bg-zinc-200"
                          >
                            Approve &amp; merge
                          </button>
                          <button
                            type="button"
                            onClick={() => setPrState("snoozed")}
                            className="rounded-lg border border-white/12 px-2.5 py-1.5 text-xs text-zinc-300 transition-colors hover:border-white/25"
                          >
                            Later
                          </button>
                        </div>
                      </motion.div>
                    ) : (
                      <motion.div
                        key="done"
                        initial={{ opacity: 0, scale: 0.95 }}
                        animate={{ opacity: 1, scale: 1 }}
                        exit={{ opacity: 0, scale: 0.96 }}
                        transition={SPRING_SNAPPY}
                        className="w-full rounded-xl border border-emerald-400/25 bg-[#1b1b1f] p-4"
                      >
                        <div className="flex items-center gap-3">
                          <span className="grid h-7 w-7 shrink-0 place-items-center rounded-full bg-emerald-400/15 text-emerald-300">
                            <Check size={14} />
                          </span>
                          <div>
                            <div className="text-sm font-medium text-zinc-100">
                              {prState === "approved" ? "Merged into main" : "Snoozed for 30 days"}
                            </div>
                            <div className="text-xs text-zinc-400">
                              {prState === "approved" ? "Now tracking real post-merge savings." : "Will remind you again next month."}
                            </div>
                          </div>
                        </div>
                        <button
                          type="button"
                          onClick={() => setPrState("pending")}
                          className="mt-3 inline-flex items-center gap-1.5 rounded-lg border border-white/12 px-2.5 py-1 text-xs text-zinc-300 hover:border-white/25"
                        >
                          <RotateCcw size={11} /> Replay
                        </button>
                      </motion.div>
                    )}
                  </AnimatePresence>
                </div>
              </div>
            </MagicCard>

            {/* Card 3: Readable Code Diff + Inline Q&A */}
            <MagicCard className="min-h-[360px]">
              <div className="flex h-full flex-col p-6">
                <div className="mb-2 flex items-baseline justify-between">
                  <h2 className="text-xl font-medium tracking-tight text-zinc-50">Code Diff</h2>
                  <span className="font-mono text-[10.5px] tracking-wider text-zinc-500">READABLE</span>
                </div>
                <p className="mb-6 text-[13.5px] leading-relaxed text-zinc-400">
                  Small, clean YAML edits that keep your comments—plus an assistant to check safety.
                </p>

                <div className="mt-auto flex flex-col gap-3">
                  <div className="rounded-xl border border-white/8 bg-[#0d0d10] p-3 font-mono text-[11.5px]">
                    <div className="mb-1.5 flex items-center justify-between text-[11px] text-zinc-500">
                      <span>frontend-ci.yml</span>
                      <span className="text-emerald-400">+2</span>
                    </div>
                    <div className="text-zinc-400">  concurrency:</div>
                    <div className="rounded bg-emerald-500/12 px-1.5 text-emerald-300">+   cancel-in-progress: true</div>
                    <div className="mt-0.5 rounded bg-emerald-500/12 px-1.5 text-emerald-300">+   cache: &apos;pnpm&apos;</div>
                  </div>

                  <div className="rounded-xl border border-white/10 bg-[#1b1b1f] p-3">
                    <div className="text-xs font-medium text-zinc-100">{activeQA.q}</div>
                    <AnimatePresence mode="wait">
                      <motion.div
                        key={qaIdx}
                        initial={{ opacity: 0, y: 3 }}
                        animate={{ opacity: 1, y: 0 }}
                        exit={{ opacity: 0, y: -3 }}
                        transition={{ duration: 0.16 }}
                        className="mt-1 text-xs leading-relaxed text-zinc-400"
                      >
                        {activeQA.a}
                      </motion.div>
                    </AnimatePresence>
                    <div className="mt-2.5 flex items-center justify-between">
                      <span className="font-mono text-[11px] text-zinc-500">Click to ask next</span>
                      <button
                        type="button"
                        onClick={() => setQaIdx((i) => (i + 1) % QA_ITEMS.length)}
                        aria-label="Next question"
                        className="grid h-6 w-6 place-items-center rounded-full bg-[#ff5a1f] text-white transition-transform active:scale-95"
                      >
                        <ArrowUp size={13} />
                      </button>
                    </div>
                  </div>
                </div>
              </div>
            </MagicCard>
          </div>

          {/* Bottom Asymmetric Row */}
          <div className="mt-4 grid grid-cols-1 gap-4 md:grid-cols-[0.9fr_1.6fr]">
            <MagicCard className="min-h-[220px]">
              <div className="flex h-full flex-col p-6">
                <div className="mb-2 flex items-baseline justify-between">
                  <h2 className="text-lg font-medium tracking-tight text-zinc-50">PR Cost Guard</h2>
                  <span className="font-mono text-[10.5px] tracking-wider text-zinc-500">BEFORE MERGE</span>
                </div>
                <p className="mb-6 text-[13.5px] text-zinc-400">
                  Catch expensive runner or trigger changes before a teammate&apos;s pull request merges.
                </p>
                <div className="mt-auto flex flex-col gap-2.5">
                  <div className="grid grid-cols-[54px_1fr_54px] items-center gap-2.5 text-xs text-zinc-400">
                    <span>main</span>
                    <div className="h-2 overflow-hidden rounded-full bg-zinc-800">
                      <motion.div className="h-full rounded-full bg-zinc-500" initial={{ width: "0%" }} animate={{ width: "36%" }} transition={{ duration: 0.6 }} />
                    </div>
                    <span className="text-right font-mono">$18.40</span>
                  </div>
                  <div className="grid grid-cols-[54px_1fr_54px] items-center gap-2.5 text-xs text-zinc-100">
                    <span>PR #412</span>
                    <div className="h-2 overflow-hidden rounded-full bg-zinc-800">
                      <motion.div className="h-full rounded-full bg-[#ff5a1f]" initial={{ width: "0%" }} animate={{ width: "86%" }} transition={{ duration: 0.7 }} />
                    </div>
                    <span className="text-right font-mono text-[#ff5a1f]">+$27.10</span>
                  </div>
                </div>
              </div>
            </MagicCard>

            <div className="flex min-h-[220px] flex-col rounded-2xl border border-dashed border-white/15 p-6">
              <div className="mb-2 flex items-baseline justify-between">
                <h2 className="text-lg font-medium tracking-tight text-zinc-50">Cache Cleanup</h2>
                <span className="font-mono text-[10.5px] tracking-wider text-zinc-500">10 GB LIMIT</span>
              </div>
              <p className="mb-5 text-[13.5px] text-zinc-400">
                Clear stale caches from closed pull requests automatically before GitHub starts evicting active builds.
              </p>

              <div className="mt-auto rounded-xl border border-white/8 bg-[#131316] p-4">
                <div className="mb-2.5 flex items-center justify-between gap-3">
                  <span className="font-mono text-sm font-medium text-zinc-100">
                    <NumberTicker value={cacheCleaned ? 4.2 : 8.7} suffix=" GB" decimals={1} />{" "}
                    <span className="text-zinc-500">/ 10.0 GB</span>
                  </span>
                  <button
                    type="button"
                    onClick={() => setCacheCleaned((v) => !v)}
                    className="rounded-lg bg-zinc-100 px-3 py-1.5 text-xs font-medium text-[#0b0b0c] transition-colors hover:bg-zinc-200"
                  >
                    {cacheCleaned ? "Simulate buildup" : "Clean stale caches"}
                  </button>
                </div>
                <div className="relative h-2.5 overflow-hidden rounded-full bg-zinc-800">
                  <motion.div
                    className={`h-full rounded-full ${cacheCleaned ? "bg-emerald-400" : "bg-[#ff5a1f]"}`}
                    animate={{ width: cacheCleaned ? "42%" : "87%" }}
                    transition={SPRING_SNAPPY}
                  />
                  <span className="absolute top-0 bottom-0 left-[80%] w-0.5 bg-white/60" title="8 GB warning line" />
                </div>
                <div className="mt-2.5 flex flex-wrap items-center justify-between gap-2 text-xs text-zinc-400">
                  <span>{cacheCleaned ? "4.5 GB freed from closed pull requests." : "Above 8 GB — active caches at risk of eviction."}</span>
                  <Link href="/app" className="font-medium text-zinc-100 hover:underline">
                    Open workspace →
                  </Link>
                </div>
              </div>
            </div>
          </div>
        </section>

        {/* Pricing */}
        <section id="pricing" className="mx-auto max-w-[1120px] px-6 py-12">
          <div className="mb-4 h-px bg-white/8" />
          <div className="mb-5 text-xs font-medium text-zinc-500">Pricing</div>
          <div className="grid grid-cols-1 gap-4 md:grid-cols-3">
            {PLANS.map((plan) => (
              <div
                key={plan.name}
                className={`flex flex-col rounded-2xl border bg-[#131316] p-6 ${
                  plan.featured ? "border-[#ff5a1f]/45" : "border-white/8"
                }`}
              >
                <div className="flex items-baseline justify-between">
                  <h3 className="text-lg font-medium text-zinc-50">{plan.name}</h3>
                  <div className="tabular-nums">
                    <strong className="text-2xl font-semibold text-zinc-50">{plan.price}</strong>
                    <span className="text-xs text-zinc-500">/mo</span>
                  </div>
                </div>
                <div className="mt-1.5 font-mono text-xs text-[#ff5a1f]">{plan.detail}</div>
                <p className="mt-3 mb-6 flex-1 text-[13.5px] leading-relaxed text-zinc-400">{plan.copy}</p>
                <Link
                  href={primaryHref}
                  className={`inline-flex h-9 items-center justify-center rounded-full text-xs font-medium transition-colors ${
                    plan.featured
                      ? "bg-zinc-50 text-[#0b0b0c] hover:bg-zinc-200"
                      : "border border-white/14 bg-[#1a1a1f] text-zinc-100 hover:border-white/25"
                  }`}
                >
                  Get started
                </Link>
              </div>
            ))}
          </div>
        </section>

        {/* Accordion FAQ */}
        <section id="faq" className="mx-auto max-w-[1120px] px-6 py-12">
          <div className="mb-4 h-px bg-white/8" />
          <div className="mb-5 text-xs font-medium text-zinc-500">Questions</div>
          <div className="divide-y divide-white/8 border-y border-white/8">
            {FAQS.map((item, idx) => {
              const isOpen = openFaq === idx;
              return (
                <div key={item.q}>
                  <button
                    type="button"
                    aria-expanded={isOpen}
                    onClick={() => setOpenFaq(isOpen ? null : idx)}
                    className="flex w-full items-center justify-between gap-4 py-4 text-left text-[15px] font-medium text-zinc-100"
                  >
                    <span>{item.q}</span>
                    <motion.span animate={{ rotate: isOpen ? 180 : 0 }} transition={{ duration: 0.2 }}>
                      <ChevronDown size={16} className="text-zinc-400" />
                    </motion.span>
                  </button>
                  <AnimatePresence initial={false}>
                    {isOpen ? (
                      <motion.div
                        initial={{ height: 0, opacity: 0 }}
                        animate={{ height: "auto", opacity: 1 }}
                        exit={{ height: 0, opacity: 0 }}
                        transition={{ duration: 0.2, ease: [0.16, 1, 0.3, 1] }}
                        className="overflow-hidden"
                      >
                        <p className="max-w-2xl pb-4 text-sm leading-relaxed text-zinc-400">{item.a}</p>
                      </motion.div>
                    ) : null}
                  </AnimatePresence>
                </div>
              );
            })}
          </div>
        </section>
      </main>

      <footer className="mt-10 border-t border-white/8 py-7 text-xs text-zinc-500">
        <div className="mx-auto flex max-w-[1120px] flex-wrap items-center justify-between gap-4 px-6">
          <span>TrimCI · Faster, cheaper GitHub Actions</span>
          <div className="flex gap-5">
            <Link href="/app" className="hover:text-zinc-200">Workspace</Link>
            <Link href="/audit" className="hover:text-zinc-200">Check a workflow</Link>
            <Link href="/compare" className="hover:text-zinc-200">Compare a PR</Link>
          </div>
        </div>
      </footer>
    </div>
  );
}
