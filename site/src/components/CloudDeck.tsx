import * as React from "react";
import { MotionConfig, motion, useInView, useReducedMotion } from "motion/react";
import { ArrowCounterClockwise, GitBranch, GitPullRequest, ListChecks, LockSimple } from "@phosphor-icons/react";
import { Button, buttonVariants } from "@/components/ui/button";
import { cn } from "@/lib/utils";

type CloudCardItem = {
  id: string;
  num: string;
  badge: string;
  title: string;
  body: string;
  bg: string;
  accent: string;
};

const cards: CloudCardItem[] = [
  {
    id: "curator",
    num: "01",
    badge: "NIGHTLY HYGIENE",
    title: "Cloud Curator",
    body: "Nightly and on-push LLM hygiene catches stale notes, contradictions, and oversized files as reviewable PRs.",
    bg: "#e8a962",
    accent: "#d49144",
  },
  {
    id: "mcp",
    num: "02",
    badge: "HTTP MCP + RBAC",
    title: "Hosted HTTPS MCP",
    body: "Instant https://<org>.memtwig.com/mcp endpoint with per-bot Bearer tokens and append-only audit logs.",
    bg: "#cddfd1",
    accent: "#5e8b6f",
  },
  {
    id: "embeddings",
    num: "03",
    badge: "2-WAY GIT SYNC",
    title: "Managed Embeddings",
    body: "Two-way GitHub and GitLab sync keeps 1024-dim semantic search warm on every commit, zero keys needed.",
    bg: "#dcd7ef",
    accent: "#8e84b8",
  },
  {
    id: "git",
    num: "04",
    badge: "ZERO LOCK-IN",
    title: "Your Git, Zero Lock-In",
    body: "Every approved diff commits straight to plain Markdown in your repo. Drop back to the local binary anytime.",
    bg: "#f2d2c4",
    accent: "#c8644b",
  },
];

// Frosted mini UI vignettes: one true glimpse of each Cloud feature, sitting on the card's warm tint.
const vignette =
  "w-full max-w-[17.5rem] rounded-[18px] border border-white/80 bg-white/55 p-3.5 shadow-[inset_0_1px_0_rgba(255,255,255,0.9),0_14px_30px_-16px_rgba(27,38,54,0.35)] backdrop-blur-md sm:max-w-[19rem] sm:p-4";
const chip = "inline-flex items-center gap-1.5 rounded-full px-2.5 py-1 text-[11px] font-semibold";

function DeckVignette({ id }: { id: string }) {
  if (id === "curator") {
    return (
      <div className={vignette} aria-hidden="true">
        <div className="flex items-center justify-between gap-2">
          <span className="code-surface truncate text-[11px] text-ink/65">notes/q2-launch.md</span>
          <span className="shrink-0 text-[11px] font-semibold text-ink/60">03:40</span>
        </div>
        <div className="code-surface mt-2.5 grid gap-1 text-[12.5px]">
          <span className="rounded-lg bg-[rgba(200,100,75,0.13)] px-2.5 py-1 text-[#8a3b26]">
            <span className="mr-2 opacity-60">-</span>Launch May 12
          </span>
          <span className="rounded-lg bg-[rgba(94,139,111,0.16)] px-2.5 py-1 text-sage-ink">
            <span className="mr-2 opacity-60">+</span>Launch May 14
          </span>
        </div>
        <div className="mt-3 flex items-center gap-2">
          <span className={cn(chip, "bg-ink text-canvas")}>
            <GitPullRequest weight="bold" className="size-3" />
            Review PR
          </span>
          <span className={cn(chip, "border border-ink/10 bg-white/70 text-ink")}>
            <ArrowCounterClockwise weight="bold" className="size-3" />
            Undo
          </span>
        </div>
      </div>
    );
  }
  if (id === "mcp") {
    return (
      <div className={vignette} aria-hidden="true">
        <div className="flex items-center justify-between gap-2">
          <span className="text-[11px] font-semibold text-ink/60">Endpoint</span>
          <span className="inline-flex items-center gap-1.5 text-[11px] font-semibold text-sage-ink">
            <span className="size-1.5 rounded-full bg-sage shadow-[0_0_0_3px_rgba(94,139,111,0.2)]" />
            Online
          </span>
        </div>
        <div className="code-surface mt-2.5 flex items-center gap-2 rounded-xl border border-white/80 bg-white/75 px-2.5 py-2 text-[12px] text-ink">
          <span className="shrink-0 rounded-md bg-sage/15 px-1.5 py-0.5 text-[10px] font-semibold text-sage-ink">POST</span>
          <span className="truncate">https://org.memtwig.com/mcp</span>
        </div>
        <div className="mt-3 flex flex-wrap items-center gap-2">
          <span className={cn(chip, "bg-ink text-canvas")}>
            <LockSimple weight="bold" className="size-3" />
            Bearer
          </span>
          <span className={cn(chip, "border border-ink/10 bg-white/70 text-ink")}>
            <ListChecks weight="bold" className="size-3" />
            Audited
          </span>
        </div>
      </div>
    );
  }
  if (id === "embeddings") {
    const pts: Array<[number, number, number]> = [
      [60, 34, 5.5],
      [28, 18, 3.2],
      [96, 16, 3.4],
      [22, 50, 3],
      [100, 52, 3.6],
      [62, 6, 2.6],
      [46, 58, 2.8],
      [80, 60, 2.6],
    ];
    return (
      <div className={vignette} aria-hidden="true">
        <svg viewBox="0 0 122 66" className="h-[5.25rem] w-full overflow-visible">
          <defs>
            <radialGradient id="deck-emb-glow">
              <stop offset="0" stopColor="#8e84b8" stopOpacity="0.45" />
              <stop offset="1" stopColor="#8e84b8" stopOpacity="0" />
            </radialGradient>
          </defs>
          <circle cx="60" cy="34" r="30" fill="url(#deck-emb-glow)" />
          {pts.slice(1).map(([x, y], i) => (
            <path
              key={i}
              d={`M60 34 Q${(60 + x) / 2 + (y - 34) * 0.25} ${(34 + y) / 2 - (x - 60) * 0.25} ${x} ${y}`}
              fill="none"
              stroke="#6f64a0"
              strokeOpacity="0.45"
              strokeWidth="0.9"
            />
          ))}
          <path d="M28 18 Q24 34 22 50 M96 16 Q100 34 100 52" fill="none" stroke="#6f64a0" strokeOpacity="0.22" strokeWidth="0.8" />
          {pts.map(([x, y, r], i) => (
            <circle
              key={i}
              cx={x}
              cy={y}
              r={r}
              fill={i === 0 ? "#8e84b8" : "#ffffff"}
              stroke={i === 0 ? "#ffffff" : "#8e84b8"}
              strokeWidth={i === 0 ? 1.6 : 1.1}
            />
          ))}
        </svg>
        <div className="mt-2 flex items-center justify-between gap-2">
          <span className={cn(chip, "bg-ink text-canvas")}>1024-dim</span>
          <span className={cn(chip, "border border-ink/10 bg-white/70 text-ink")}>
            <span className="size-1.5 rounded-full bg-lavender shadow-[0_0_0_3px_rgba(142,132,184,0.25)]" />
            Live on push
          </span>
        </div>
      </div>
    );
  }
  return (
    <div className={vignette} aria-hidden="true">
      <div className="flex items-center justify-between gap-2">
        <span className={cn(chip, "bg-ink text-canvas")}>
          <GitBranch weight="bold" className="size-3" />
          main
        </span>
        <span className="text-[11px] font-semibold text-ink/65 tabular-nums">109 .md files</span>
      </div>
      <div className="mt-2.5 flex items-center gap-2.5 rounded-xl border border-white/80 bg-white/75 px-2.5 py-2">
        <span className="size-2 shrink-0 rounded-full border-2 border-terracotta bg-white" />
        <span className="min-w-0">
          <span className="block truncate text-[12px] font-medium text-ink">Approve: Q2 launch → May 14</span>
          <span className="code-surface block text-[10.5px] text-ink/55">a3f9c2e · your repo</span>
        </span>
      </div>
    </div>
  );
}

const CYCLE_MS = 5500;

export function CloudDeck({ showHeader = true }: { showHeader?: boolean }) {
  const [activeIndex, setActiveIndex] = React.useState(0);
  const [mounted, setMounted] = React.useState(false);
  const [paused, setPaused] = React.useState(false);
  const [manual, setManual] = React.useState(false);
  // Cards sit under the section h2 on the home page, directly under the h1 on /cloud.
  const CardTitle = showHeader ? "h3" : "h2";
  const [swipeDir, setSwipeDir] = React.useState<1 | -1>(1);
  // Card currently flying from the front to the back of the deck.
  const [leavingId, setLeavingId] = React.useState<string | null>(null);
  // While "out", the leaving card stays above the deck; then it drops behind.
  const [leavingOut, setLeavingOut] = React.useState(false);
  const dropTimer = React.useRef<number | undefined>(undefined);
  const sendToBack = React.useCallback((id: string) => {
    setLeavingId(id);
    setLeavingOut(true);
    window.clearTimeout(dropTimer.current);
    dropTimer.current = window.setTimeout(() => setLeavingOut(false), 270);
  }, []);
  React.useEffect(() => () => window.clearTimeout(dropTimer.current), []);

  const deckRef = React.useRef<HTMLDivElement>(null);
  const inView = useInView(deckRef, { amount: 0.35 });
  const prefersReduced = useReducedMotion();

  React.useEffect(() => {
    setMounted(true);
  }, []);

  const shouldAutoPlay = mounted && !prefersReduced && !paused && !manual && inView;

  React.useEffect(() => {
    if (!shouldAutoPlay) return;
    const timer = window.setInterval(() => {
      setActiveIndex((i) => {
        sendToBack(cards[i].id);
        return (i + 1) % cards.length;
      });
    }, CYCLE_MS);
    return () => window.clearInterval(timer);
  }, [shouldAutoPlay]);

  const goTo = (idx: number) => {
    if (idx === activeIndex) return;
    sendToBack(cards[activeIndex].id);
    setActiveIndex(idx);
  };

  const selectCard = (idx: number) => {
    setManual(true);
    goTo(idx);
  };

  return (
    <MotionConfig reducedMotion="user">
      <div
        ref={deckRef}
        onMouseEnter={() => setPaused(true)}
        onMouseLeave={() => setPaused(false)}
        onFocus={() => setPaused(true)}
        onBlur={() => setPaused(false)}
        className="grid gap-10 lg:grid-cols-12 lg:items-center"
      >
        {/* Left Navigation Column */}
        <div className="min-w-0 lg:col-span-5">
          {showHeader && (
            <div className="mb-8">
              <p className="eyebrow">Memtwig Cloud</p>
              <h2 className="mt-3 text-4xl font-semibold tracking-[-0.035em] text-ink sm:text-5xl">
                Your memory, hosted
              </h2>
              <p className="mt-3 text-base leading-relaxed text-ink-2">
                Cloud Curator, hosted HTTPS MCP, and managed Git sync for teams, always-on bots and the Memtwig iOS app.
              </p>
              <div className="mt-6 flex flex-wrap items-center gap-3">
                <a href="/cloud#early-access" className={cn(buttonVariants({ variant: "default", size: "default" }))}>
                  Join early access
                </a>
                <a href="/cloud" className={cn(buttonVariants({ variant: "outline", size: "default" }))}>
                  See pricing →
                </a>
              </div>
            </div>
          )}

          <div className="space-y-1">
            {cards.map((card, idx) => {
              const selected = idx === activeIndex;
              return (
                <Button
                  key={card.id}
                  type="button"
                  variant="ghost"
                  onClick={() => selectCard(idx)}
                  className={cn(
                    "relative h-auto w-full justify-start rounded-none rounded-r-xl px-4 py-3 text-left transition-colors hover:bg-white/70",
                    selected ? "text-ink" : "text-ink-3 hover:text-ink",
                  )}
                >
                  <span
                    className="absolute top-0 bottom-0 left-0 w-px bg-ink/10"
                    aria-hidden="true"
                  />
                  {selected && (
                    <motion.span
                      layoutId="cloud-rail-indicator"
                      transition={{ type: "spring", stiffness: 380, damping: 30 }}
                      className="absolute top-0 bottom-0 left-0 w-0.5"
                      style={{ backgroundColor: card.accent }}
                      aria-hidden="true"
                    />
                  )}
                  <span className="w-7 text-xs font-medium tabular-nums opacity-70">{card.num}</span>
                  <span className="text-base font-medium">{card.title}</span>
                </Button>
              );
            })}
          </div>
        </div>

        {/* Right: stacked deck. Every card stays mounted; depth drives position. */}
        <div className="min-w-0 lg:col-span-7">
          <div className="grid pt-14 sm:pt-16" style={{ perspective: 1400 }}>
            {cards.map((card, idx) => {
              const n = cards.length;
              const depth = (idx - activeIndex + n) % n;
              const sentToBack = leavingId === card.id && depth !== 0;
              const isFront = depth === 0;
              const y = -depth * 18;
              const scale = 1 - depth * 0.05;
              const opacity = 1;
              const filter = `brightness(${1 - depth * 0.035})`;

              const animate = sentToBack
                ? {
                    y: [0, 90, y],
                    scale: [1, 0.96, scale],
                    rotate: [0, swipeDir * 5, 0],
                    x: [0, swipeDir * 60, 0],
                    opacity: [1, 1, opacity],
                    filter: ["brightness(1)", "brightness(1)", filter],
                  }
                : { y, scale, rotate: 0, x: 0, opacity, filter };
              const zIndex = sentToBack && leavingOut ? n + 1 : n - depth;

              return (
                <motion.div
                  key={card.id}
                  initial={false}
                  animate={animate}
                  onAnimationComplete={() => {
                    if (sentToBack) setLeavingId(null);
                  }}
                  transition={
                    sentToBack
                      ? { duration: 0.62, times: [0, 0.42, 1], ease: [0.22, 1, 0.36, 1] }
                      : { type: "spring", stiffness: 260, damping: 28, mass: 0.9 }
                  }
                  drag={isFront ? "x" : false}
                  dragConstraints={{ left: 0, right: 0 }}
                  dragElastic={0.55}
                  onDragEnd={(_, info) => {
                    if (Math.abs(info.offset.x) > 80 || Math.abs(info.velocity.x) > 500) {
                      setSwipeDir(info.offset.x < 0 ? -1 : 1);
                      selectCard((activeIndex + 1) % n);
                    }
                  }}
                  onClick={() => {
                    if (!isFront) selectCard(idx);
                  }}
                  aria-hidden={!isFront}
                  className={cn(
                    "relative flex min-h-[260px] flex-col justify-between overflow-hidden rounded-[28px] border border-white/60 p-7 text-ink bg-architectural-grid will-change-transform [grid-area:1/1] sm:min-h-[370px] sm:p-10",
                    isFront
                      ? "cursor-grab shadow-[0_30px_60px_-24px_rgba(27,38,54,0.35),0_2px_6px_rgba(27,38,54,0.06)] active:cursor-grabbing"
                      : "shadow-[0_10px_24px_-10px_rgba(27,38,54,0.2)]",
                    !isFront && "cursor-pointer",
                  )}
                  style={{ backgroundColor: card.bg, transformOrigin: "50% 0%", touchAction: "pan-y", zIndex }}
                >
                  <div className="flex items-center justify-between gap-3">
                    <span className="rounded-full bg-white/55 px-3 py-1 text-xs font-semibold tracking-wide text-ink/80 backdrop-blur">
                      {card.badge}
                    </span>
                    <span className="text-xs font-medium tabular-nums text-ink/70">
                      {card.num} / 0{n}
                    </span>
                  </div>

                  <motion.div
                    animate={{ opacity: isFront ? 1 : 0 }}
                    transition={{ duration: isFront ? 0.35 : 0.15, delay: isFront ? 0.12 : 0 }}
                    className="mt-6 flex flex-1 flex-col-reverse justify-between gap-6 sm:mt-4"
                  >
                    <div className="max-w-md">
                      <CardTitle className="text-3xl font-semibold leading-[1.04] tracking-[-0.04em] text-ink sm:text-5xl">
                        {card.title}
                      </CardTitle>
                      <p className="mt-3 text-sm leading-relaxed text-ink/80 sm:text-base">{card.body}</p>
                    </div>
                    <motion.div
                      animate={isFront ? { y: 0, scale: 1, rotate: 0 } : { y: 8, scale: 0.94, rotate: -3 }}
                      transition={{ type: "spring", stiffness: 300, damping: 24, delay: isFront ? 0.15 : 0 }}
                      className="flex justify-end"
                    >
                      <DeckVignette id={card.id} />
                    </motion.div>
                  </motion.div>

                  {isFront && shouldAutoPlay && (
                    <motion.div
                      key={`progress-${card.id}-${activeIndex}`}
                      initial={{ scaleX: 0 }}
                      animate={{ scaleX: 1 }}
                      transition={{ duration: CYCLE_MS / 1000, ease: "linear" }}
                      style={{ transformOrigin: "0% 50%" }}
                      className="absolute right-7 bottom-0 left-7 h-0.5 bg-ink/25"
                      aria-hidden="true"
                    />
                  )}
                </motion.div>
              );
            })}
          </div>
        </div>
      </div>
    </MotionConfig>
  );
}
