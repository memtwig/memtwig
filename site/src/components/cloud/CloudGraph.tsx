import * as React from "react";
import { cn } from "@/lib/utils";

type Kind = "person" | "project" | "client" | "idea" | "life";

type Node = {
  id: string;
  label: string;
  kind: Kind;
  // desktop (16:9) and mobile (4:5) centres, in percent of the graph area
  x: number;
  y: number;
  mx: number;
  my: number;
  // one realistic line Memtwig would recall for this note
  recall: string;
};

const color: Record<Kind, string> = {
  person: "#8E84B8",
  project: "#E8A962",
  client: "#5E8B6F",
  idea: "#D49144",
  life: "#C8644B",
};

const kindLabel: Record<Kind, string> = {
  person: "Person",
  project: "Project",
  client: "Client",
  idea: "Idea",
  life: "Personal",
};

// Desktop: a loose constellation around Q2 launch. Mobile: two pills per row, Q2 launch alone in the middle row.
const nodes: Node[] = [
  { id: "q2", label: "Q2 launch", kind: "project", x: 50, y: 48, mx: 50, my: 50, recall: "Moved to May 14 · owned by Sara · recalled across Claude & ChatGPT" },
  { id: "sara", label: "Sara", kind: "person", x: 30, y: 26, mx: 27, my: 21, recall: "Owns Q2 launch & onboarding copy · joined Acme call" },
  { id: "acme", label: "Acme proposal", kind: "client", x: 70, y: 24, mx: 72, my: 21, recall: "Revised pricing tier after Marco's feedback · 2 notes merged" },
  { id: "pricing", label: "Pricing decision", kind: "project", x: 70, y: 72, mx: 73, my: 64, recall: "Annual plan gets two months free · agreed with Marco on Dec 3" },
  { id: "onboarding", label: "Onboarding copy", kind: "project", x: 30, y: 72, mx: 26, my: 64, recall: "Shorter welcome email · Sara's draft v3 approved" },
  { id: "marco", label: "Marco", kind: "person", x: 88, y: 48, mx: 79, my: 36, recall: "Acme's buyer · prefers Tuesday calls · asked for the pricing deck" },
  { id: "call", label: "Call with Acme", kind: "client", x: 86, y: 8, mx: 73, my: 6, recall: "Thursday 15:00 with Sara & Marco · follow up on pricing" },
  { id: "deepwork", label: "Deep Work notes", kind: "idea", x: 12, y: 48, mx: 25, my: 36, recall: "Block mornings for writing · 3 highlights linked to Book ideas" },
  { id: "weekly", label: "Weekly review", kind: "idea", x: 50, y: 92, mx: 50, my: 79, recall: "Fridays 17:00 · pulls in Q2 launch, Book ideas & trip plans" },
  { id: "lisbon", label: "Lisbon trip", kind: "life", x: 86, y: 92, mx: 75, my: 94, recall: "Flights Apr 3–7 · Alfama flat booked · packing list saved" },
  { id: "running", label: "Running plan", kind: "life", x: 13, y: 8, mx: 27, my: 6, recall: "Easy 5k Tue & Thu · long run Sunday · 10k goal in June" },
  { id: "book", label: "Book ideas", kind: "idea", x: 14, y: 92, mx: 25, my: 94, recall: "Chapter on second brains · 4 notes pulled from Deep Work" },
];

// [from, to, bow]: bow bends each link so it never runs under another note.
const edges: Array<[string, string, number?]> = [
  ["q2", "sara"],
  ["q2", "acme"],
  ["q2", "pricing"],
  ["q2", "onboarding"],
  ["q2", "weekly"],
  ["sara", "onboarding"],
  ["sara", "call", -0.16],
  ["acme", "call"],
  ["acme", "marco"],
  ["acme", "pricing"],
  ["pricing", "marco"],
  ["deepwork", "book"],
  ["deepwork", "running"],
  ["weekly", "lisbon", -0.16],
  ["weekly", "book"],
];

const byId = Object.fromEntries(nodes.map((n) => [n.id, n])) as Record<string, Node>;

// SVG spaces match each aspect ratio, so curves and travelling pulses never get squashed.
const space = {
  desktop: { w: 160, h: 90, x: (n: { x: number }) => n.x * 1.6, y: (n: { y: number }) => n.y * 0.9 },
  mobile: { w: 80, h: 100, x: (n: { mx: number }) => n.mx * 0.8, y: (n: { my: number }) => n.my },
} as const;

// Smaller unlabeled notes around each node (desktop only), so the graph reads like a real vault.
const satellites = nodes.flatMap((n, i) => {
  const dir = n.y < 20 ? 1 : n.y > 80 ? -1 : i % 2 === 0 ? -1 : 1;
  return [
    { id: `${n.id}-s0`, parent: n.id, x: n.x - 5, y: n.y + dir * 11 },
    { id: `${n.id}-s1`, parent: n.id, x: n.x + 6, y: n.y + dir * 9 },
  ];
});

const tour = ["q2", "sara", "acme", "pricing", "weekly", "deepwork", "lisbon"];

function neighbours(id: string) {
  const set = new Set<string>();
  for (const [a, b] of edges) {
    if (a === id) set.add(b);
    if (b === id) set.add(a);
  }
  return set;
}

type Pt = { x: number; y: number };

// Quadratic bezier with a gentle bow. The control point comes from the canonical edge order,
// so the reversed path (used for pulses leaving the active node) traces the same curve.
function curve(p: Pt, q: Pt, reverse = false, bow: number = 0.16) {
  const mx = (p.x + q.x) / 2;
  const my = (p.y + q.y) / 2;
  const dx = q.x - p.x;
  const dy = q.y - p.y;
  const cx = mx - dy * bow;
  const cy = my + dx * bow;
  const [s, e] = reverse ? [q, p] : [p, q];
  return `M${s.x.toFixed(2)} ${s.y.toFixed(2)} Q${cx.toFixed(2)} ${cy.toFixed(2)} ${e.x.toFixed(2)} ${e.y.toFixed(2)}`;
}

function Edges({ active, mobile, motion }: { active: string; mobile: boolean; motion: boolean }) {
  const sp = mobile ? space.mobile : space.desktop;
  const pt = (n: Node): Pt => (mobile ? { x: space.mobile.x(n), y: space.mobile.y(n) } : { x: space.desktop.x(n), y: space.desktop.y(n) });
  const accent = color[byId[active].kind];

  return (
    <svg
      className={cn("absolute inset-0 size-full overflow-visible", mobile ? "md:hidden" : "hidden md:block")}
      viewBox={`0 0 ${sp.w} ${sp.h}`}
      preserveAspectRatio="none"
      aria-hidden="true"
    >
      {!mobile &&
        satellites.map((sat) => {
          const p = byId[sat.parent];
          const lit = sat.parent === active;
          return (
            <path
              key={sat.id}
              d={curve(pt(p), { x: space.desktop.x(sat), y: space.desktop.y(sat) }, false, 0.22)}
              fill="none"
              stroke={lit ? accent : "rgba(27,38,54,0.1)"}
              strokeOpacity={lit ? 0.55 : 1}
              strokeWidth={1}
              vectorEffect="non-scaling-stroke"
              style={{ transition: "stroke 400ms ease, stroke-opacity 400ms ease" }}
            />
          );
        })}

      {edges.map(([a, b, bow]) => {
        const on = a === active || b === active;
        const d = curve(pt(byId[a]), pt(byId[b]), false, bow);
        return (
          <g key={`${a}-${b}`}>
            <path
              d={d}
              fill="none"
              stroke={accent}
              strokeWidth={7}
              strokeLinecap="round"
              vectorEffect="non-scaling-stroke"
              style={{ opacity: on ? 0.16 : 0, transition: "opacity 450ms ease, stroke 450ms ease" }}
            />
            <path
              d={d}
              fill="none"
              stroke={on ? accent : "rgba(27,38,54,0.15)"}
              strokeWidth={on ? 1.75 : 1}
              strokeLinecap="round"
              vectorEffect="non-scaling-stroke"
              style={{ transition: "stroke 450ms ease, stroke-width 450ms ease" }}
            />
          </g>
        );
      })}

      {motion &&
        edges
          .filter(([a, b]) => a === active || b === active)
          .map(([a, b, bow], i) => {
            const reverse = b === active;
            const d = curve(pt(byId[a]), pt(byId[b]), reverse, bow);
            const r = mobile ? 0.85 : 0.6;
            return [0, 1].map((k) => (
              <circle key={`${active}-${a}-${b}-${k}`} r={r} fill={accent} opacity="0">
                <animateMotion dur="2.6s" begin={`${i * 0.22 + k * 1.3}s`} repeatCount="indefinite" path={d} />
                <animate attributeName="opacity" values="0;1;1;0" keyTimes="0;0.12;0.78;1" dur="2.6s" begin={`${i * 0.22 + k * 1.3}s`} repeatCount="indefinite" />
              </circle>
            ));
          })}
    </svg>
  );
}

export function CloudGraph() {
  const [active, setActive] = React.useState("q2");
  const [touched, setTouched] = React.useState(false);
  const [motion, setMotion] = React.useState(false);
  const near = React.useMemo(() => neighbours(active), [active]);

  React.useEffect(() => {
    const mq = window.matchMedia("(prefers-reduced-motion: reduce)");
    const sync = () => setMotion(!mq.matches);
    sync();
    mq.addEventListener("change", sync);
    return () => mq.removeEventListener("change", sync);
  }, []);

  React.useEffect(() => {
    if (touched || !motion) return;
    let i = tour.indexOf(active);
    const t = window.setInterval(() => {
      i = (i + 1) % tour.length;
      setActive(tour[i]);
    }, 3200);
    return () => window.clearInterval(t);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [touched, motion]);

  const pick = (id: string) => {
    setTouched(true);
    setActive(id);
  };

  const current = byId[active];
  const accent = color[current.kind];

  return (
    <div
      className="cg-stage relative overflow-hidden rounded-[28px] p-3 sm:p-5"
      style={
        {
          "--c": accent,
          "--x": `${current.x}%`,
          "--y": `${current.y}%`,
          "--mx": `${current.mx}%`,
          "--my": `${current.my}%`,
        } as React.CSSProperties
      }
    >
      <div className="cg-grid pointer-events-none absolute inset-0" aria-hidden="true" />

      <div className="relative flex items-center justify-between gap-3 px-1 pb-2 sm:pb-3">
        <span className="cg-chip inline-flex items-center gap-2 rounded-full px-3 py-1.5 text-xs font-semibold text-ink">
          <span className="relative flex size-2">
            <span className="absolute inset-0 rounded-full bg-sage motion-safe:animate-ping motion-safe:opacity-60" />
            <span className="relative size-2 rounded-full bg-sage" />
          </span>
          Live memory graph
        </span>
        <span className="text-xs font-medium text-ink-3">
          <span className="hidden sm:inline">Hover or tap a note</span>
          <span className="tabular-nums sm:ml-2 sm:border-l sm:border-ink/10 sm:pl-2">12 notes · {edges.length} links</span>
        </span>
      </div>

      <div className="relative aspect-[4/5] md:aspect-[16/9]">
        {/* Warm ambient light that follows the active note. */}
        <div
          className="cg-glow pointer-events-none absolute top-[var(--my)] left-[var(--mx)] size-[300px] -translate-1/2 rounded-full md:top-[var(--y)] md:left-[var(--x)] md:size-[440px]"
          aria-hidden="true"
        />

        <Edges active={active} mobile={false} motion={motion} />
        <Edges active={active} mobile motion={motion} />

        {satellites.map((sat) => (
          <span
            key={sat.id}
            aria-hidden="true"
            style={{ left: `${sat.x}%`, top: `${sat.y}%` }}
            className={cn(
              "absolute hidden size-2 -translate-1/2 rounded-full border border-white transition-all duration-500 md:block",
              sat.parent === active
                ? "bg-[var(--c)] shadow-[0_0_0_3px_color-mix(in_srgb,var(--c)_18%,transparent)]"
                : "bg-[#d9d3c6] shadow-[0_1px_2px_rgba(27,38,54,0.12)]",
            )}
          />
        ))}

        {nodes.map((n) => {
          const isActive = n.id === active;
          const isNear = near.has(n.id);
          const lit = isActive || isNear;
          return (
            <button
              key={n.id}
              type="button"
              onMouseEnter={() => pick(n.id)}
              onFocus={() => pick(n.id)}
              onClick={() => pick(n.id)}
              aria-pressed={isActive}
              style={
                {
                  "--x": `${n.x}%`,
                  "--y": `${n.y}%`,
                  "--mx": `${n.mx}%`,
                  "--my": `${n.my}%`,
                  "--nc": color[n.kind],
                } as React.CSSProperties
              }
              className={cn(
                "cg-node group absolute top-[var(--my)] left-[var(--mx)] z-10 inline-flex -translate-1/2 cursor-pointer items-center gap-1.5 rounded-full py-1.5 pr-2.5 pl-2 text-[11.5px] whitespace-nowrap outline-none sm:gap-2 sm:pr-3.5 sm:pl-2.5 sm:text-sm md:top-[var(--y)] md:left-[var(--x)]",
                "transition-[opacity,transform,box-shadow,background-color,border-color,filter] duration-500 ease-out focus-visible:ring-2 focus-visible:ring-ring",
                isActive && "cg-node-active z-20 md:scale-[1.06]",
                isNear && "cg-node-near",
                !lit && "opacity-70 saturate-[0.6] hover:opacity-100",
              )}
            >
              {isActive && <span className="cg-ring pointer-events-none absolute -inset-1.5 rounded-full" aria-hidden="true" />}
              <span
                className={cn(
                  "relative size-2 shrink-0 rounded-full bg-[var(--nc)] transition-shadow duration-500",
                  isActive
                    ? "shadow-[0_0_0_3px_color-mix(in_srgb,var(--nc)_25%,transparent),0_0_12px_var(--nc)]"
                    : isNear && "shadow-[0_0_0_2.5px_color-mix(in_srgb,var(--nc)_18%,transparent)]",
                )}
                aria-hidden="true"
              />
              <span className={cn("relative transition-colors duration-500", isActive ? "font-semibold text-ink" : lit ? "font-medium text-ink" : "text-ink-2")}>
                {n.label}
              </span>
            </button>
          );
        })}
      </div>

      {/* Recalled memory preview */}
      <div className="cg-preview relative mt-3 flex items-center gap-3 rounded-[20px] px-3.5 py-3 sm:mt-4 sm:gap-4 sm:px-5 sm:py-3.5" aria-live="polite">
        <span className="cg-core relative hidden size-9 shrink-0 items-center justify-center rounded-full sm:flex" aria-hidden="true">
          <span className="size-2.5 rounded-full bg-[var(--c)] shadow-[0_0_10px_var(--c)] transition-colors duration-500" />
        </span>
        <div className="min-w-0 flex-1">
          <div className="flex items-center gap-2">
            <span className="truncate text-[15px] font-semibold text-ink sm:text-base">{current.label}</span>
            <span className="shrink-0 rounded-full bg-[color-mix(in_srgb,var(--c)_16%,white)] px-2 py-0.5 text-[11px] font-semibold text-ink/80 transition-colors duration-500">
              {kindLabel[current.kind]}
            </span>
            <span className="ml-auto shrink-0 rounded-full border border-ink/[0.07] bg-white/80 px-2.5 py-0.5 text-xs font-semibold text-ink tabular-nums sm:hidden">
              {near.size} linked
            </span>
          </div>
          <p key={active} className="cg-recall mt-1 min-h-[2.5em] text-[13px] leading-snug text-ink-2 sm:min-h-0 sm:truncate sm:text-sm">
            <span className="mr-1.5 font-medium text-amber-ink">Recalled</span>
            {current.recall}
          </p>
        </div>
        <span className="hidden shrink-0 items-center gap-1.5 rounded-full border border-ink/[0.07] bg-white/80 px-3 py-1 text-xs font-semibold text-ink tabular-nums sm:inline-flex">
          <span className="size-1.5 rounded-full bg-[var(--c)]" aria-hidden="true" />
          {near.size} connected notes
        </span>
      </div>

      <style>{`
        .cg-stage {
          background:
            radial-gradient(120% 90% at 50% 40%, #fbf9f4 0%, #f6f3ec 55%, #efeadf 100%);
          box-shadow: inset 0 1px 0 rgba(255,255,255,0.9), inset 0 0 0 1px rgba(27,38,54,0.05);
          isolation: isolate;
        }
        .cg-grid {
          background-image: radial-gradient(rgba(27,38,54,0.16) 1px, transparent 1.3px);
          background-size: 18px 18px;
          -webkit-mask-image: radial-gradient(ellipse 70% 62% at 50% 46%, #000 25%, transparent 100%);
          mask-image: radial-gradient(ellipse 70% 62% at 50% 46%, #000 25%, transparent 100%);
          opacity: 0.55;
        }
        .cg-glow {
          background: radial-gradient(circle at center, color-mix(in srgb, var(--c) 30%, transparent) 0%, color-mix(in srgb, var(--c) 10%, transparent) 38%, transparent 68%);
          transition: top 900ms cubic-bezier(0.22,1,0.36,1), left 900ms cubic-bezier(0.22,1,0.36,1), background 600ms ease;
          filter: blur(6px);
        }
        .cg-chip, .cg-preview {
          background: rgba(255,255,255,0.68);
          -webkit-backdrop-filter: blur(16px) saturate(1.4);
          backdrop-filter: blur(16px) saturate(1.4);
          border: 1px solid rgba(255,255,255,0.95);
          box-shadow: inset 0 1px 0 rgba(255,255,255,0.9), 0 1px 2px rgba(27,38,54,0.04), 0 14px 32px -14px rgba(143,82,18,0.28);
        }
        .cg-core {
          background: radial-gradient(circle at 50% 40%, #fff, color-mix(in srgb, var(--c) 22%, white));
          box-shadow: inset 0 1px 0 #fff, 0 0 0 1px rgba(27,38,54,0.05), 0 6px 14px -6px color-mix(in srgb, var(--c) 70%, transparent);
        }
        .cg-node {
          background: rgba(255,255,255,0.62);
          -webkit-backdrop-filter: blur(10px) saturate(1.3);
          backdrop-filter: blur(10px) saturate(1.3);
          border: 1px solid rgba(255,255,255,0.92);
          box-shadow: inset 0 1px 0 rgba(255,255,255,0.95), 0 1px 2px rgba(27,38,54,0.05), 0 8px 18px -10px rgba(143,82,18,0.35);
        }
        .cg-node:hover { background: rgba(255,255,255,0.85); }
        .cg-node-near {
          background: rgba(255,255,255,0.82);
          border-color: color-mix(in srgb, var(--nc) 30%, white);
        }
        .cg-node-active {
          background: rgba(255,255,255,0.95);
          border-color: color-mix(in srgb, var(--nc) 45%, white);
          box-shadow: inset 0 1px 0 #fff, 0 2px 4px rgba(27,38,54,0.06), 0 14px 30px -10px color-mix(in srgb, var(--nc) 70%, transparent);
        }
        .cg-ring {
          border: 1px solid color-mix(in srgb, var(--nc) 38%, transparent);
          box-shadow: 0 0 0 6px color-mix(in srgb, var(--nc) 9%, transparent), 0 0 26px color-mix(in srgb, var(--nc) 30%, transparent);
        }
        @media (prefers-reduced-motion: no-preference) {
          .cg-ring { animation: cg-breathe 2.8s ease-in-out infinite; }
          .cg-recall { animation: cg-in 420ms cubic-bezier(0.22,1,0.36,1); }
        }
        @media (prefers-reduced-motion: reduce) {
          .cg-glow, .cg-node { transition: none; }
        }
        @keyframes cg-breathe {
          50% { box-shadow: 0 0 0 10px color-mix(in srgb, var(--nc) 5%, transparent), 0 0 34px color-mix(in srgb, var(--nc) 38%, transparent); }
        }
        @keyframes cg-in {
          from { opacity: 0; transform: translate3d(0, 4px, 0); }
        }
      `}</style>
    </div>
  );
}
