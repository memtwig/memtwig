import * as React from "react";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

type Kind = "person" | "project" | "client" | "idea" | "life";

type Node = {
  id: string;
  label: string;
  kind: Kind;
  // desktop (16:9) and mobile (4:5) positions, in percent
  x: number;
  y: number;
  mx: number;
  my: number;
};

const color: Record<Kind, string> = {
  person: "#d5a8f8",
  project: "#58cc7d",
  client: "#6bb5ff",
  idea: "#ebb85e",
  life: "#f09a7a",
};

const nodes: Node[] = [
  { id: "q2", label: "Q2 launch", kind: "project", x: 50, y: 46, mx: 50, my: 44 },
  { id: "sara", label: "Sara", kind: "person", x: 31, y: 28, mx: 26, my: 26 },
  { id: "acme", label: "Acme proposal", kind: "client", x: 70, y: 27, mx: 74, my: 26 },
  { id: "pricing", label: "Pricing decision", kind: "project", x: 70, y: 66, mx: 72, my: 61 },
  { id: "onboarding", label: "Onboarding copy", kind: "project", x: 31, y: 66, mx: 28, my: 61 },
  { id: "marco", label: "Marco", kind: "person", x: 88, y: 46, mx: 86, my: 43 },
  { id: "call", label: "Call with Acme", kind: "client", x: 88, y: 12, mx: 76, my: 9 },
  { id: "deepwork", label: "Deep Work notes", kind: "idea", x: 12, y: 46, mx: 14, my: 43 },
  { id: "weekly", label: "Weekly review", kind: "idea", x: 50, y: 86, mx: 50, my: 78 },
  { id: "lisbon", label: "Lisbon trip", kind: "life", x: 14, y: 86, mx: 20, my: 92 },
  { id: "running", label: "Running plan", kind: "life", x: 12, y: 12, mx: 22, my: 9 },
  { id: "book", label: "Book ideas", kind: "idea", x: 86, y: 86, mx: 80, my: 92 },
];

const edges: Array<[string, string]> = [
  ["q2", "sara"],
  ["q2", "acme"],
  ["q2", "pricing"],
  ["q2", "onboarding"],
  ["q2", "weekly"],
  ["sara", "onboarding"],
  ["sara", "call"],
  ["acme", "call"],
  ["acme", "marco"],
  ["acme", "pricing"],
  ["pricing", "marco"],
  ["deepwork", "weekly"],
  ["deepwork", "book"],
  ["deepwork", "running"],
  ["weekly", "lisbon"],
  ["weekly", "book"],
  ["running", "lisbon"],
];

const byId = Object.fromEntries(nodes.map((n) => [n.id, n]));

// Smaller unlabeled notes around each node, so the graph reads like a real vault.
const offsets: Array<[number, number]> = [
  [-6, -7],
  [7, -5],
  [-5, 8],
  [6, 7],
];
const satellites = nodes.flatMap((n, i) =>
  offsets.slice(0, i % 2 === 0 ? 3 : 2).map(([dx, dy], j) => {
    const k = (i + j) % offsets.length;
    const [ox, oy] = offsets[k];
    const clamp = (v: number) => Math.min(96, Math.max(4, v));
    return {
      id: `${n.id}-s${j}`,
      parent: n.id,
      x: clamp(n.x + ox * 0.8 + dx * 0.1),
      y: clamp(n.y + oy * 1.1 + dy * 0.1),
      mx: clamp(n.mx + ox * 1.1),
      my: clamp(n.my + oy * 0.75),
    };
  }),
);
const tour = ["q2", "sara", "acme", "weekly", "deepwork"];

function neighbours(id: string) {
  const set = new Set<string>();
  for (const [a, b] of edges) {
    if (a === id) set.add(b);
    if (b === id) set.add(a);
  }
  return set;
}

function Edges({ active, mobile }: { active: string; mobile: boolean }) {
  const activeColor = color[byId[active].kind];
  return (
    <svg
      className={cn("absolute inset-0 size-full", mobile ? "md:hidden" : "hidden md:block")}
      viewBox="0 0 100 100"
      preserveAspectRatio="none"
      aria-hidden="true"
    >
      {satellites.map((sat) => {
        const p = byId[sat.parent];
        return (
          <line
            key={sat.id}
            x1={mobile ? p.mx : p.x}
            y1={mobile ? p.my : p.y}
            x2={mobile ? sat.mx : sat.x}
            y2={mobile ? sat.my : sat.y}
            stroke="rgba(255,255,255,0.08)"
            strokeWidth={1}
            vectorEffect="non-scaling-stroke"
          />
        );
      })}
      {edges.map(([a, b]) => {
        const na = byId[a];
        const nb = byId[b];
        const on = a === active || b === active;
        return (
          <line
            key={`${a}-${b}`}
            x1={mobile ? na.mx : na.x}
            y1={mobile ? na.my : na.y}
            x2={mobile ? nb.mx : nb.x}
            y2={mobile ? nb.my : nb.y}
            stroke={on ? activeColor : "rgba(255,255,255,0.14)"}
            strokeOpacity={on ? 0.85 : 1}
            strokeWidth={on ? 1.6 : 1}
            vectorEffect="non-scaling-stroke"
            style={{ transition: "stroke 300ms ease, stroke-width 300ms ease" }}
          />
        );
      })}
    </svg>
  );
}

export function CloudGraph() {
  const [active, setActive] = React.useState("q2");
  const [touched, setTouched] = React.useState(false);
  const near = React.useMemo(() => neighbours(active), [active]);

  React.useEffect(() => {
    if (touched) return;
    if (window.matchMedia("(prefers-reduced-motion: reduce)").matches) return;
    let i = 0;
    const t = window.setInterval(() => {
      i = (i + 1) % tour.length;
      setActive(tour[i]);
    }, 2600);
    return () => window.clearInterval(t);
  }, [touched]);

  const pick = (id: string) => {
    setTouched(true);
    setActive(id);
  };

  const current = byId[active];

  return (
    <div className="relative">
      <div className="relative aspect-[4/5] md:aspect-[16/9]">
        <Edges active={active} mobile={false} />
        <Edges active={active} mobile />

        {satellites.map((sat) => (
          <span
            key={sat.id}
            aria-hidden="true"
            style={
              {
                "--x": `${sat.x}%`,
                "--y": `${sat.y}%`,
                "--mx": `${sat.mx}%`,
                "--my": `${sat.my}%`,
              } as React.CSSProperties
            }
            className={cn(
              "absolute top-[var(--my)] left-[var(--mx)] size-1.5 -translate-1/2 rounded-full transition-colors duration-300 md:top-[var(--y)] md:left-[var(--x)]",
              sat.parent === active ? "bg-white/70" : "bg-white/25",
            )}
          />
        ))}

        {nodes.map((n) => {
          const isActive = n.id === active;
          const lit = isActive || near.has(n.id);
          return (
            <Button
              key={n.id}
              type="button"
              variant="ghost"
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
                  "--c": color[n.kind],
                } as React.CSSProperties
              }
              className={cn(
                "group absolute h-auto hover:bg-transparent top-[var(--my)] left-[var(--mx)] flex -translate-x-1/2 -translate-y-1.5 cursor-pointer flex-col items-center gap-2 rounded-xl px-2 pt-0 pb-1 outline-none focus-visible:ring-offset-0 transition-opacity duration-300 md:top-[var(--y)] md:left-[var(--x)]",
                "focus-visible:ring-2 focus-visible:ring-ring",
                lit ? "opacity-100" : "opacity-55",
              )}
            >
              <span
                className={cn(
                  "block rounded-full bg-[var(--c)] transition-all duration-300",
                  isActive ? "size-3.5 shadow-[0_0_0_6px_color-mix(in_srgb,var(--c)_22%,transparent),0_0_24px_var(--c)]" : "size-2.5",
                )}
              />
              <span
                className={cn(
                  "whitespace-nowrap rounded-md bg-[#141415]/85 px-1.5 text-xs transition-colors duration-300 sm:text-sm",
                  isActive ? "font-medium text-white" : "text-zinc-300",
                )}
              >
                {n.label}
              </span>
            </Button>
          );
        })}
      </div>

      <p className="mt-4 text-center text-sm text-zinc-400 tabular-nums" aria-live="polite">
        <span className="text-white">{current.label}</span> · {near.size} connected notes
      </p>
    </div>
  );
}
