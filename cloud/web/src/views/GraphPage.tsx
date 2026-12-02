import * as React from "react";
import { ArrowsCounterClockwise, MagnifyingGlassMinus, MagnifyingGlassPlus, X } from "@phosphor-icons/react";
import { forceCollide, forceLink, forceManyBody, forceSimulation, forceX, forceY, type SimulationNodeDatum } from "d3-force";
import { api, type Graph, type GraphEdge, type GraphNode } from "@/lib/api";
import { navigate } from "@/lib/router";
import { cn } from "@/lib/utils";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";

// Single-tenant take on Studio's GraphView (web/src/components/GraphView.tsx): same obsidian palette,
// focus dimming, green links and inspector. Folders pull their notes together with soft gravity
// instead of fixed vault boxes, so the map reads well from 390 px to 1440 px.

type P = GraphNode & { x: number; y: number; color: string; r: number };

const FOLDER_COLORS = ["#58cc7d", "#6bb5ff", "#ebb85e", "#d5a8f8", "#f4a493", "#5fd4d0", "#c8c8ce", "#9fb4ff"];
const MIN_ZOOM = 0.5;
const MAX_ZOOM = 3;
const LABEL_MAX = 24;

const truncate = (s: string, max = LABEL_MAX) => (s.length > max ? s.slice(0, max - 1) + "..." : s);
const labelOf = (n: GraphNode) => n.label || n.path.replace(/\.md$/, "").split("/").pop() || n.path;

function useElementSize<T extends HTMLElement>(): [React.RefObject<T | null>, { w: number; h: number }] {
  const ref = React.useRef<T>(null);
  const [size, setSize] = React.useState({ w: 900, h: 640 });
  React.useLayoutEffect(() => {
    const el = ref.current;
    if (!el) return;
    const update = () => {
      const r = el.getBoundingClientRect();
      if (r.width > 0 && r.height > 0) setSize({ w: Math.round(r.width), h: Math.round(r.height) });
    };
    update();
    const ro = new ResizeObserver(update);
    ro.observe(el);
    return () => ro.disconnect();
  }, []);
  return [ref, size];
}

type SimNode = SimulationNodeDatum & GraphNode & { folderKey: string };

function simulate(nodes: GraphNode[], links: GraphEdge[], degree: Map<string, number>, aspect: number) {
  const folders = [...new Set(nodes.map((n) => n.folder || "root"))].sort((a, b) =>
    a === "root" ? -1 : b === "root" ? 1 : a.localeCompare(b),
  );
  const colorOf = new Map(folders.map((f, i) => [f, FOLDER_COLORS[i % FOLDER_COLORS.length]]));
  const R = folders.length <= 1 ? 0 : 50 + 26 * Math.sqrt(nodes.length);
  const sx = Math.sqrt(aspect);
  const anchors = new Map(
    folders.map((f, i) => {
      const a = (2 * Math.PI * i) / Math.max(1, folders.length) - Math.PI / 2;
      return [f, { x: Math.cos(a) * R * sx, y: Math.sin(a) * R / sx }];
    }),
  );

  const simNodes: SimNode[] = nodes.map((n, i) => {
    const key = n.folder || "root";
    const a = anchors.get(key)!;
    const j = (i * 137.508 * Math.PI) / 180; // golden-angle jitter, deterministic
    return { ...n, folderKey: key, x: a.x + Math.cos(j) * 20, y: a.y + Math.sin(j) * 20 };
  });
  const byId = new Map(simNodes.map((n) => [n.id, n]));
  const simLinks = links.map((l) => ({ source: l.source, target: l.target }));

  const sim = forceSimulation(simNodes)
    .force(
      "link",
      forceLink<SimNode, { source: string | SimNode; target: string | SimNode }>(simLinks)
        .id((d) => d.id)
        .distance((l) => {
          const s = typeof l.source === "string" ? byId.get(l.source) : l.source;
          const t = typeof l.target === "string" ? byId.get(l.target) : l.target;
          return s && t && s.folderKey === t.folderKey ? 90 : 150;
        })
        .strength(0.35),
    )
    .force("charge", forceManyBody<SimNode>().strength(-340).distanceMax(320))
    .force("collide", forceCollide<SimNode>((d) => Math.max(30, Math.min(LABEL_MAX, labelOf(d).length) * 3.6)).iterations(3))
    .force("x", forceX<SimNode>((d) => anchors.get(d.folderKey)!.x).strength(0.12))
    .force("y", forceY<SimNode>((d) => anchors.get(d.folderKey)!.y).strength(0.12 * aspect))
    .stop();
  for (let i = 0; i < 360; i++) sim.tick();

  const positioned: P[] = simNodes.map((n) => {
    const deg = degree.get(n.id) ?? 0;
    return {
      id: n.id,
      kind: n.kind,
      label: n.label,
      path: n.path,
      folder: n.folder,
      status: n.status,
      size_bytes: n.size_bytes,
      x: n.x ?? 0,
      y: n.y ?? 0,
      color: colorOf.get(n.folderKey)!,
      r: 4.5 + Math.min(6, Math.sqrt(deg) * 1.8),
    };
  });

  let minX = Infinity;
  let maxX = -Infinity;
  let minY = Infinity;
  let maxY = -Infinity;
  for (const p of positioned) {
    const half = Math.min(LABEL_MAX, labelOf(p).length) * 3.3;
    minX = Math.min(minX, p.x - Math.max(half, p.r));
    maxX = Math.max(maxX, p.x + Math.max(half, p.r));
    minY = Math.min(minY, p.y - p.r);
    maxY = Math.max(maxY, p.y + p.r + 18);
  }
  return { positioned, bounds: { minX, maxX, minY, maxY } };
}

export function GraphPage() {
  const [state, setState] = React.useState<{ status: "loading" } | { status: "error" } | { status: "ready"; graph: Graph }>({
    status: "loading",
  });

  const load = React.useCallback(() => {
    setState({ status: "loading" });
    api
      .graph()
      .then((graph) => setState({ status: "ready", graph: { nodes: graph.nodes ?? [], edges: graph.edges ?? [] } }))
      .catch(() => setState({ status: "error" }));
  }, []);
  React.useEffect(load, [load]);

  return (
    <div className="flex h-full min-h-0 md:py-2 md:pr-2">
      <div className="relative flex min-h-0 min-w-0 flex-1 overflow-hidden bg-background md:rounded-xl md:bg-surface">
        {state.status === "loading" && (
          <div className="flex flex-1 flex-col p-5 pb-28 md:pb-5">
            <Skeleton className="h-7 w-32 bg-raised" />
            <Skeleton className="mt-5 flex-1 rounded-lg bg-raised/50" />
          </div>
        )}
        {state.status === "error" && (
          <div className="flex flex-1 flex-col items-center justify-center gap-4 px-6 text-center">
            <h1 className="text-2xl font-semibold tracking-tight">Couldn't load the graph</h1>
            <Button variant="outline" onClick={load}>
              Try again
            </Button>
          </div>
        )}
        {state.status === "ready" &&
          (state.graph.nodes.length === 0 ? (
            <div className="flex flex-1 flex-col items-center justify-center gap-6 px-6 pb-24 text-center md:pb-0">
              <h1 className="text-3xl font-semibold tracking-tight">No notes to map yet</h1>
              <Button size="lg" onClick={() => navigate("/notes?new=1")}>
                Create note
              </Button>
            </div>
          ) : (
            <GraphCanvas nodes={state.graph.nodes} edges={state.graph.edges} />
          ))}
      </div>
    </div>
  );
}

function GraphCanvas({ nodes, edges }: { nodes: GraphNode[]; edges: GraphEdge[] }) {
  const [hoveredId, setHoveredId] = React.useState<string | null>(null);
  const [selectedId, setSelectedId] = React.useState<string | null>(null);
  const [zoom, setZoom] = React.useState(1);
  const [pan, setPan] = React.useState({ x: 0, y: 0 });
  const drag = React.useRef<{ x: number; y: number; px: number; py: number; id: number } | null>(null);
  const didDrag = React.useRef(false);
  const [stageRef, stage] = useElementSize<HTMLDivElement>();

  const ids = React.useMemo(() => new Set(nodes.map((n) => n.id)), [nodes]);
  const links = React.useMemo(() => {
    const seen = new Set<string>();
    return edges.filter((e) => {
      if (!ids.has(e.source) || !ids.has(e.target) || e.source === e.target) return false;
      const k = `${e.source}>${e.target}>${e.kind}`;
      if (seen.has(k)) return false;
      seen.add(k);
      return true;
    });
  }, [edges, ids]);
  const degree = React.useMemo(() => {
    const d = new Map<string, number>();
    for (const e of links) {
      d.set(e.source, (d.get(e.source) ?? 0) + 1);
      d.set(e.target, (d.get(e.target) ?? 0) + 1);
    }
    return d;
  }, [links]);

  // Re-run the simulation only when the stage shape changes noticeably.
  const aspect = Math.min(2.2, Math.max(0.45, Math.round((stage.w / stage.h) * 4) / 4));
  const { positioned, bounds } = React.useMemo(() => simulate(nodes, links, degree, aspect), [nodes, links, degree, aspect]);
  const byId = React.useMemo(() => new Map(positioned.map((n) => [n.id, n])), [positioned]);
  const dense = positioned.length > 36;

  const pad = 28;
  const bw = bounds.maxX - bounds.minX + pad * 2;
  const bh = bounds.maxY - bounds.minY + pad * 2;
  const fit = Math.min(stage.w / bw, stage.h / bh, 1.2);
  const vw = stage.w / fit;
  const vh = stage.h / fit;
  const view = { x: (bounds.minX + bounds.maxX) / 2 - vw / 2, y: (bounds.minY + bounds.maxY) / 2 - vh / 2, w: vw, h: vh };
  const k = view.w / stage.w;

  const focus = hoveredId ?? selectedId;
  const connected = React.useMemo(() => {
    const s = new Set<string>();
    if (!focus) return s;
    s.add(focus);
    for (const e of links) {
      if (e.source === focus) s.add(e.target);
      if (e.target === focus) s.add(e.source);
    }
    return s;
  }, [focus, links]);

  const hubs = React.useMemo(() => {
    const sorted = [...positioned].sort((a, b) => (degree.get(b.id) ?? 0) - (degree.get(a.id) ?? 0));
    return new Set(sorted.slice(0, 16).map((n) => n.id));
  }, [positioned, degree]);

  const selected = selectedId ? byId.get(selectedId) ?? null : null;
  const selectedLinks = React.useMemo(() => {
    if (!selected) return [];
    const merged = new Map<string, { kind: GraphEdge["kind"]; dir: string; other: P }>();
    for (const e of links) {
      if (e.source !== selected.id && e.target !== selected.id) continue;
      const otherId = e.source === selected.id ? e.target : e.source;
      const other = byId.get(otherId);
      if (!other) continue;
      const dir = e.source === selected.id ? "out" : "in";
      const prev = merged.get(otherId);
      if (prev) {
        if (prev.dir !== dir) prev.dir = "both";
        if (e.kind === "decision") prev.kind = "decision";
      } else merged.set(otherId, { kind: e.kind, dir, other });
    }
    return [...merged.values()].sort((a, b) => labelOf(a.other).localeCompare(labelOf(b.other)));
  }, [selected, links, byId]);

  const setZoomClamped = (fn: (z: number) => number) => setZoom((z) => Math.min(MAX_ZOOM, Math.max(MIN_ZOOM, +fn(z).toFixed(2))));

  return (
    <>
      <div className="relative flex min-h-0 min-w-0 flex-1 flex-col">
        <div className="flex h-16 shrink-0 items-center justify-between gap-3 px-4 md:h-14 md:px-5">
          <div className="flex min-w-0 items-baseline gap-3">
            <h1 className="text-2xl font-semibold tracking-tight md:text-lg">Graph</h1>
            <span className="truncate text-[13px] text-muted-foreground tabular-nums">
              {positioned.length} {positioned.length === 1 ? "note" : "notes"}, {links.length} {links.length === 1 ? "link" : "links"}
            </span>
          </div>
          <div className="flex items-center gap-0.5">
            <Button variant="ghost" size="icon" aria-label="Zoom out" onClick={() => setZoomClamped((z) => z - 0.25)}>
              <MagnifyingGlassMinus className="size-[18px]" />
            </Button>
            <Button variant="ghost" size="icon" aria-label="Zoom in" onClick={() => setZoomClamped((z) => z + 0.25)}>
              <MagnifyingGlassPlus className="size-[18px]" />
            </Button>
            <Button
              variant="ghost"
              size="icon"
              aria-label="Reset view"
              onClick={() => {
                setZoom(1);
                setPan({ x: 0, y: 0 });
              }}
            >
              <ArrowsCounterClockwise className="size-[18px]" />
            </Button>
          </div>
        </div>

        <div
          ref={stageRef}
          className="relative mb-[calc(5rem+env(safe-area-inset-bottom))] min-h-0 flex-1 touch-none cursor-grab overflow-hidden select-none active:cursor-grabbing md:mb-0"
          onPointerDown={(e) => {
            didDrag.current = false;
            drag.current = { x: e.clientX, y: e.clientY, px: pan.x, py: pan.y, id: e.pointerId };
          }}
          onPointerMove={(e) => {
            const d = drag.current;
            if (!d || d.id !== e.pointerId) return;
            const dx = e.clientX - d.x;
            const dy = e.clientY - d.y;
            if (!didDrag.current && Math.hypot(dx, dy) > 5) {
              didDrag.current = true;
              (e.currentTarget as HTMLElement).setPointerCapture(e.pointerId);
            }
            if (didDrag.current) setPan({ x: d.px + dx, y: d.py + dy });
          }}
          onPointerUp={() => (drag.current = null)}
          onPointerCancel={() => (drag.current = null)}
          onWheel={(e) => setZoomClamped((z) => z * (e.deltaY > 0 ? 0.9 : 1.1))}
        >
          <svg
            className="h-full w-full"
            viewBox={`${view.x} ${view.y} ${view.w} ${view.h}`}
            role="img"
            aria-label="Note graph"
            onClick={() => {
              if (!didDrag.current) setSelectedId(null);
            }}
          >
            <defs>
              <pattern id="mt-grid" width="24" height="24" patternUnits="userSpaceOnUse">
                <circle cx="1" cy="1" r="0.7" fill="#1c1c21" />
              </pattern>
              <marker id="arrow-focus" viewBox="0 0 10 10" refX="10" refY="5" markerWidth="5" markerHeight="5" orient="auto-start-reverse">
                <path d="M 0 1.5 L 8 5 L 0 8.5 z" fill="#58cc7d" />
              </marker>
            </defs>
            <rect x={view.x - view.w} y={view.y - view.h} width={view.w * 3} height={view.h * 3} fill="url(#mt-grid)" />
            <g
              transform={`translate(${pan.x * k + (view.x + view.w / 2) * (1 - zoom)}, ${pan.y * k + (view.y + view.h / 2) * (1 - zoom)}) scale(${zoom})`}
            >
              {links.map((e, i) => {
                const s = byId.get(e.source);
                const t = byId.get(e.target);
                if (!s || !t) return null;
                const isFocused = Boolean(focus && (e.source === focus || e.target === focus));
                // Shorten the segment so arrowheads sit on the node rim.
                const dx = t.x - s.x;
                const dy = t.y - s.y;
                const len = Math.hypot(dx, dy) || 1;
                const x2 = t.x - (dx / len) * (t.r + 3);
                const y2 = t.y - (dy / len) * (t.r + 3);
                return (
                  <line
                    key={i}
                    x1={s.x}
                    y1={s.y}
                    x2={isFocused ? x2 : t.x}
                    y2={isFocused ? y2 : t.y}
                    stroke={isFocused ? "#58cc7d" : "#3a3a42"}
                    strokeWidth={isFocused ? 1.6 : 1}
                    strokeOpacity={!focus ? (dense ? 0.5 : 0.85) : isFocused ? 0.95 : 0.15}
                    strokeDasharray={e.kind === "decision" ? "4 3" : undefined}
                    markerEnd={isFocused ? "url(#arrow-focus)" : undefined}
                  />
                );
              })}

              {positioned.map((n) => {
                const isSel = n.id === selectedId;
                const isHover = n.id === hoveredId;
                const dim = Boolean(focus && !connected.has(n.id));
                const showLabel = !dense || n.id === focus || (focus ? connected.has(n.id) : hubs.has(n.id));
                return (
                  <g
                    key={n.id}
                    transform={`translate(${n.x}, ${n.y})`}
                    opacity={dim ? 0.22 : 1}
                    className="cursor-pointer"
                    onPointerEnter={(e) => e.pointerType === "mouse" && setHoveredId(n.id)}
                    onPointerLeave={() => setHoveredId(null)}
                    onClick={(ev) => {
                      ev.stopPropagation();
                      if (!didDrag.current) setSelectedId(n.id);
                    }}
                  >
                    <circle r={Math.max(16, n.r + 8)} fill="transparent" />
                    {isSel && <circle r={n.r + 5} fill="none" stroke={n.color} strokeWidth={1.4} strokeOpacity={0.7} />}
                    <circle
                      r={n.r}
                      fill={isSel || isHover ? n.color : "#141418"}
                      stroke={n.color}
                      strokeWidth={1.6}
                      strokeOpacity={isSel || isHover ? 1 : 0.85}
                    />
                    {showLabel && (
                      <text
                        y={n.r + 14}
                        textAnchor="middle"
                        fill={isSel ? "#ffffff" : "#c9c9cf"}
                        fontSize={11.5}
                        fontWeight={isSel ? 600 : 400}
                        paintOrder="stroke"
                        stroke="#111114"
                        strokeWidth={4}
                        strokeLinejoin="round"
                      >
                        {truncate(labelOf(n))}
                      </text>
                    )}
                  </g>
                );
              })}
            </g>
          </svg>

          {selected && (
            <div className="absolute inset-x-3 bottom-3 lg:hidden">
              <InspectorBody node={selected} links={selectedLinks} onSelect={setSelectedId} onClose={() => setSelectedId(null)} compact />
            </div>
          )}
        </div>
      </div>

      <aside className="hidden w-[300px] shrink-0 flex-col p-1.5 lg:flex">
        <div className="flex min-h-0 flex-1 flex-col rounded-sm bg-background">
          {selected ? (
            <InspectorBody node={selected} links={selectedLinks} onSelect={setSelectedId} />
          ) : (
            <HubList nodes={positioned} degree={degree} onSelect={setSelectedId} onHover={setHoveredId} />
          )}
        </div>
      </aside>
    </>
  );
}

function HubList({
  nodes,
  degree,
  onSelect,
  onHover,
}: {
  nodes: P[];
  degree: Map<string, number>;
  onSelect: (id: string) => void;
  onHover: (id: string | null) => void;
}) {
  const top = React.useMemo(
    () => [...nodes].sort((a, b) => (degree.get(b.id) ?? 0) - (degree.get(a.id) ?? 0) || labelOf(a).localeCompare(labelOf(b))).slice(0, 14),
    [nodes, degree],
  );
  return (
    <div className="min-h-0 flex-1 overflow-y-auto p-4">
      <h2 className="px-2 pt-1 text-sm font-semibold">Most connected</h2>
      <ul className="mt-3 space-y-0.5">
        {top.map((n) => (
          <li key={n.id}>
            <Button
              variant="ghost"
              onClick={() => onSelect(n.id)}
              onPointerEnter={() => onHover(n.id)}
              onPointerLeave={() => onHover(null)}
              className="h-9 w-full justify-start gap-2.5 px-2 text-[13px] font-normal hover:bg-white/[0.04] dark:hover:bg-white/[0.04]"
            >
              <span className="size-2 shrink-0 rounded-full" style={{ backgroundColor: n.color }} aria-hidden="true" />
              <span className="min-w-0 flex-1 truncate text-left text-foreground/90">{labelOf(n)}</span>
              <span className="shrink-0 text-xs text-faint tabular-nums">{degree.get(n.id) ?? 0}</span>
            </Button>
          </li>
        ))}
      </ul>
    </div>
  );
}

function InspectorBody({
  node,
  links,
  onSelect,
  onClose,
  compact,
}: {
  node: P;
  links: Array<{ kind: GraphEdge["kind"]; dir: string; other: P }>;
  onSelect: (id: string) => void;
  onClose?: () => void;
  compact?: boolean;
}) {
  return (
    <div
      className={cn(
        "flex min-h-0 flex-col",
        compact ? "max-h-[44vh] rounded-xl border border-white/[0.06] bg-popover/95 p-4 shadow-[0_12px_40px_rgb(0_0_0/0.5)] backdrop-blur-xl" : "flex-1 p-5",
      )}
    >
      <div className="flex items-start gap-3">
        <div className="min-w-0 flex-1">
          <h2 className="text-lg leading-snug font-semibold tracking-tight">{labelOf(node)}</h2>
          <p className="mt-1 flex items-center gap-2 truncate text-[13px] text-muted-foreground">
            <span className="size-2 shrink-0 rounded-full" style={{ backgroundColor: node.color }} aria-hidden="true" />
            <span className="truncate">{node.path}</span>
          </p>
        </div>
        {onClose && (
          <Button variant="ghost" size="icon" aria-label="Close" className="-mt-1 -mr-1 size-9 shrink-0" onClick={onClose}>
            <X className="size-4" />
          </Button>
        )}
      </div>
      <Button className="mt-4 h-10 w-full md:h-9" onClick={() => navigate(`/notes?note=${encodeURIComponent(node.path)}`)}>
        Open note
      </Button>
      <h3 className="mt-5 text-[13px] font-medium text-muted-foreground">
        {links.length === 0 ? "No connections" : `${links.length} ${links.length === 1 ? "connection" : "connections"}`}
      </h3>
      {links.length > 0 && (
        <ul className="mt-2 min-h-0 flex-1 space-y-0.5 overflow-y-auto">
          {links.map((l, i) => (
            <li key={i}>
              <Button
                variant="ghost"
                onClick={() => onSelect(l.other.id)}
                className="h-9 w-full justify-start gap-2 px-2 text-[13px] font-normal hover:bg-white/[0.04] dark:hover:bg-white/[0.04]"
              >
                <span className={cn("w-3 shrink-0 text-center", l.dir === "in" ? "text-subtle" : "text-brand")} aria-hidden="true">
                  {l.dir === "out" ? "→" : l.dir === "in" ? "←" : "↔"}
                </span>
                <span className="sr-only">{l.dir === "out" ? "Links to" : l.dir === "in" ? "Linked from" : "Linked both ways"}</span>
                <span className="min-w-0 flex-1 truncate text-left text-foreground/90">{labelOf(l.other)}</span>
                {l.kind === "decision" && <span className="shrink-0 text-xs text-faint">decision</span>}
              </Button>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}
