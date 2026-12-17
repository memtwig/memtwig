import * as React from "react";
import { CornersOut, Minus, PaperPlaneTilt, Plus, X } from "@phosphor-icons/react";
import { AgentAvatar } from "@/components/AgentAvatar";
import { ServiceIcon } from "@/components/ServiceIcons";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { AGENTS, type AgentId, type PortalNote } from "@/lib/portal-types";
import { wordCount } from "@/lib/note-utils";
import { cn } from "@/lib/utils";

/* ------------------------------------------------------------------ model */

type GNode = {
  id: string;
  label: string;
  kind: "you" | "ai" | "agent";
  off?: boolean;
  agent?: AgentId;
  x: number;
  y: number;
};
type GEdge = { a: string; b: string; kind: "link" | "read" | "tree" };
type Box = { x0: number; y0: number; x1: number; y1: number };

const SPACE_ORDER = ["Work", "Personal", "AI memory"];

function stripHtml(html: string): string {
  return html.replace(/<[^>]+>/g, " ").replace(/\s+/g, " ").trim();
}

function computeFreeGraph(notes: PortalNote[]): { nodes: GNode[]; edges: GEdge[] } {
  const usedAgents = new Set<AgentId>();
  notes.forEach((n) => n.inAiContext && n.reads.forEach((r) => usedAgents.add(r.agent)));

  const nodes: GNode[] = [
    ...notes.map((n, i) => ({
      id: n.path,
      label: n.title || "Untitled",
      kind: (n.source === "you" ? "you" : "ai") as GNode["kind"],
      off: !n.inAiContext,
      agent: n.source === "you" ? undefined : n.source,
      x: Math.cos((i / Math.max(notes.length, 1)) * Math.PI * 2) * 240,
      y: Math.sin((i / Math.max(notes.length, 1)) * Math.PI * 2) * 180,
    })),
    ...[...usedAgents].map((a, i) => ({
      id: `agent:${a}`,
      label: AGENTS[a].name,
      kind: "agent" as const,
      agent: a,
      x: Math.cos((i / Math.max(usedAgents.size, 1)) * Math.PI * 2 + 0.5) * 360,
      y: Math.sin((i / Math.max(usedAgents.size, 1)) * Math.PI * 2 + 0.5) * 240,
    })),
  ];

  const seen = new Set<string>();
  const edges: GEdge[] = [];
  for (const n of notes) {
    if (n.parentPath && notes.some((m) => m.path === n.parentPath)) {
      seen.add([n.path, n.parentPath].sort().join("|"));
      edges.push({ a: n.parentPath, b: n.path, kind: "tree" });
    }
    for (const l of n.links) {
      const key = [n.path, l].sort().join("|");
      if (!seen.has(key) && notes.some((m) => m.path === l)) {
        seen.add(key);
        edges.push({ a: n.path, b: l, kind: "link" });
      }
    }
    if (n.inAiContext) {
      new Set(n.reads.map((r) => r.agent)).forEach((a) => edges.push({ a: n.path, b: `agent:${a}`, kind: "read" }));
    }
  }

  const byId = new Map(nodes.map((n) => [n.id, n]));
  for (let step = 0; step < 340; step++) {
    const t = 1 - step / 340;
    const disp = new Map(nodes.map((n) => [n.id, { x: 0, y: 0 }]));
    for (let i = 0; i < nodes.length; i++) {
      for (let j = i + 1; j < nodes.length; j++) {
        const a = nodes[i];
        const b = nodes[j];
        const dx = a.x - b.x;
        const dy = a.y - b.y;
        const d = Math.max(Math.hypot(dx, dy), 1);
        const f = 46000 / (d * d);
        disp.get(a.id)!.x += (dx / d) * f;
        disp.get(a.id)!.y += (dy / d) * f;
        disp.get(b.id)!.x -= (dx / d) * f;
        disp.get(b.id)!.y -= (dy / d) * f;
      }
    }
    for (const e of edges) {
      const a = byId.get(e.a)!;
      const b = byId.get(e.b)!;
      const dx = a.x - b.x;
      const dy = a.y - b.y;
      const d = Math.max(Math.hypot(dx, dy), 1);
      const rest = e.kind === "tree" ? 155 : e.kind === "read" ? 260 : 205;
      const f = (d - rest) * 0.045;
      disp.get(a.id)!.x -= (dx / d) * f;
      disp.get(a.id)!.y -= (dy / d) * f;
      disp.get(b.id)!.x += (dx / d) * f;
      disp.get(b.id)!.y += (dy / d) * f;
    }
    for (const n of nodes) {
      const v = disp.get(n.id)!;
      v.x += -n.x * 0.01;
      v.y += -n.y * 0.014;
      const len = Math.max(Math.hypot(v.x, v.y), 1);
      const cap = 22 * t + 0.5;
      n.x += (v.x / len) * Math.min(len, cap);
      n.y += (v.y / len) * Math.min(len, cap);
    }
  }
  return { nodes, edges };
}

/** What a leaf says about AI involvement: one line, one identity. */
function leafMeta(n: PortalNote): { agent: AgentId | null; text: string; tone: "proposal" | "ai" | "read" | "off" | "plain" } {
  if (n.proposal) {
    const c = n.proposal.add.length + n.proposal.replace.length;
    return { agent: n.proposal.agent, text: `${AGENTS[n.proposal.agent].name} proposes ${c} edits`, tone: "proposal" };
  }
  if (n.source !== "you") return { agent: n.source, text: `Written by ${AGENTS[n.source].name}`, tone: "ai" };
  if (!n.inAiContext) return { agent: null, text: "Not shared with AI", tone: "off" };
  if (n.reads.length > 0) {
    return {
      agent: n.reads[0].agent,
      text: `${n.reads.length} ${n.reads.length === 1 ? "read" : "reads"} · ${n.updatedLabel}`,
      tone: "read",
    };
  }
  return { agent: null, text: n.updatedLabel, tone: "plain" };
}

/* ------------------------------------------------------------- geometry */

const ORB_R = 92; // outer disc
const SPHERE_R = 24;
const TICK_R = 38;

type Layout = {
  root: { x: number; y: number };
  cards: Array<{ space: string; count: number; shared: number; x: number; y: number; w: number; h: number }>;
  leaves: Array<{ note: PortalNote; x: number; y: number }>;
  junction: { x: number; y: number } | null;
  rootFibers: Array<{ space: string; d: string }>;
  trunk: string | null;
  leafFiber: (x: number, y: number) => string;
  leafWidth: number;
  bounds: Box;
  vertical: boolean;
};

function buildLayout(
  spaces: Array<[string, PortalNote[]]>,
  activeSpace: string,
  fan: PortalNote[],
  vertical: boolean,
): Layout {
  // Anchor framing bounds to the largest space so switching spaces never shifts or rescales the graph.
  const maxCount = Math.max(...spaces.map(([, list]) => list.length), 1);

  if (!vertical) {
    // Horizontal (ref 10): orb -> space column -> fiber fan -> leaves on a gentle ")" arc
    const root = { x: -336, y: 0 };
    const cw = 138;
    const ch = 58;
    const gap = 72;
    const cards = spaces.map(([space, list], i) => ({
      space,
      count: list.length,
      shared: list.filter((n) => n.inAiContext).length,
      x: -128,
      y: (i - (spaces.length - 1) / 2) * gap,
      w: cw,
      h: ch,
    }));
    const act = cards.find((c) => c.space === activeSpace) ?? cards[0];
    const junction = act ? { x: act.x + cw / 2, y: act.y } : null;
    const count = Math.max(fan.length, 1);
    const spread = Math.min(420, Math.max(150, (count - 1) * 66));
    const maxSpread = Math.min(420, Math.max(150, (maxCount - 1) * 66));
    const leaves = fan.map((note, i) => {
      const t = count === 1 ? 0 : i / (count - 1) - 0.5;
      return { note, x: 76 + (1 - (2 * t) ** 2) * 46, y: t * spread };
    });
    const rootFibers = cards.map((c) => {
      const x1 = root.x + ORB_R;
      const x2 = c.x - cw / 2;
      const mx = (x1 + x2) / 2;
      return { space: c.space, d: `M ${x1} ${root.y} C ${mx} ${root.y}, ${mx} ${c.y}, ${x2} ${c.y}` };
    });
    const leafFiber = (x: number, y: number) => {
      if (!junction) return "";
      const k = (x - junction.x) * 0.55;
      return `M ${junction.x} ${junction.y} C ${junction.x + k} ${junction.y}, ${x - k} ${y}, ${x} ${y}`;
    };
    const leafWidth = 214;
    const cardYs = cards.map((c) => c.y);
    const minY = Math.min(-ORB_R - 8, ...cardYs.map((y) => y - 36), -maxSpread / 2 - 36);
    const maxY = Math.max(ORB_R + 8, ...cardYs.map((y) => y + 36), maxSpread / 2 + 36);
    return {
      root,
      cards,
      leaves,
      junction,
      rootFibers,
      trunk: null,
      leafFiber,
      leafWidth,
      vertical,
      bounds: {
        x0: root.x - ORB_R - 8,
        x1: 76 + 46 + leafWidth + 8,
        y0: minY,
        y1: maxY,
      },
    };
  }

  // Vertical (narrow canvases): orb on top, spaces in a row, leaves peel off a single trunk
  const root = { x: 0, y: 0 };
  const cw = 98;
  const ch = 56;
  const cy = ORB_R + 30 + ch / 2;
  const cards = spaces.map(([space, list], i) => ({
    space,
    count: list.length,
    shared: list.filter((n) => n.inAiContext).length,
    x: (i - (spaces.length - 1) / 2) * (cw + 8),
    y: cy,
    w: cw,
    h: ch,
  }));
  const act = cards.find((c) => c.space === activeSpace) ?? cards[0];
  const left = Math.min(...cards.map((c) => c.x - c.w / 2), -150);
  const junction = act ? { x: left + 10, y: cy + ch / 2 + 34 } : null;
  const leafX = left + 34;
  const startY = (junction?.y ?? 0) + 38;
  const leaves = fan.map((note, i) => ({ note, x: leafX, y: startY + i * 54 }));
  const rootFibers = cards.map((c) => {
    const y1 = root.y + ORB_R;
    const y2 = c.y - ch / 2;
    const my = (y1 + y2) / 2;
    return { space: c.space, d: `M ${root.x} ${y1} C ${root.x} ${my}, ${c.x} ${my}, ${c.x} ${y2}` };
  });
  const trunk =
    act && junction
      ? `M ${act.x} ${act.y + ch / 2} C ${act.x} ${junction.y}, ${junction.x} ${act.y + ch / 2 + 8}, ${junction.x} ${junction.y}`
      : null;
  const leafFiber = (x: number, y: number) => {
    if (!junction) return "";
    const dy = y - junction.y;
    return `M ${junction.x} ${junction.y} C ${junction.x} ${junction.y + dy * 0.62}, ${junction.x + 2} ${y}, ${x} ${y}`;
  };
  const right = Math.max(...cards.map((c) => c.x + c.w / 2), 160);
  const stableMaxY = startY + (maxCount - 1) * 54 + 28;
  return {
    root,
    cards,
    leaves,
    junction,
    rootFibers,
    trunk,
    leafFiber,
    leafWidth: right - leafX,
    vertical,
    bounds: {
      x0: left - 16,
      x1: right + 6,
      y0: -ORB_R - 6,
      y1: stableMaxY,
    },
  };
}

function fit(box: Box, w: number, h: number, insetTop: number, insetBottom: number, maxScale: number) {
  const pad = w < 640 ? 16 : 36;
  const bw = box.x1 - box.x0;
  const bh = box.y1 - box.y0;
  const scale = Math.max(0.42, Math.min(maxScale, (w - pad * 2) / bw, (h - insetTop - insetBottom - pad) / bh));
  const cx = (box.x0 + box.x1) / 2;
  const cy = (box.y0 + box.y1) / 2;
  return { scale, x: -cx * scale, y: -cy * scale + (insetTop - insetBottom) / 2 };
}

/* ------------------------------------------------------------------ view */

export function GraphView({ notes, onOpenNote }: { notes: PortalNote[]; onOpenNote: (path: string) => void }) {
  const uid = React.useId().replace(/:/g, "");
  const id = (s: string) => `${uid}-${s}`;
  const signature = notes
    .map((n) => `${n.path}:${n.parentPath ?? ""}:${n.title}:${n.inAiContext}:${n.links.join(",")}`)
    .join("|");
  const canvasRef = React.useRef<HTMLDivElement>(null);
  const [size, setSize] = React.useState({ w: 900, h: 780 });
  const [mode, setMode] = React.useState<"radial" | "free">("radial");
  const [activeSpace, setActiveSpace] = React.useState("Work");
  const [selectedPath, setSelectedPath] = React.useState(notes.find((n) => n.proposal)?.path ?? notes[0]?.path ?? "");
  const [askInput, setAskInput] = React.useState("");
  const [askQuery, setAskQuery] = React.useState("");
  const [askAnswer, setAskAnswer] = React.useState<string | null>(null);
  const [hover, setHover] = React.useState<string | null>(null);
  // user transform layered on top of the automatic framing
  const [user, setUser] = React.useState({ x: 0, y: 0, zoom: 1 });
  const [dragging, setDragging] = React.useState<
    | null
    | { type: "pan"; startX: number; startY: number; origX: number; origY: number }
    | { type: "node"; id: string; startX: number; startY: number; origX: number; origY: number; moved: boolean }
  >(null);

  React.useEffect(() => {
    const el = canvasRef.current;
    if (!el) return;
    const update = () => setSize({ w: Math.max(el.clientWidth, 280), h: Math.max(el.clientHeight, 420) });
    update();
    const ro = new ResizeObserver(update);
    ro.observe(el);
    return () => ro.disconnect();
  }, []);

  const spaces = React.useMemo(() => {
    const m = new Map<string, PortalNote[]>();
    for (const n of notes) m.set(n.folder, [...(m.get(n.folder) ?? []), n]);
    return [...m.entries()].sort(([a], [b]) => {
      const ia = SPACE_ORDER.indexOf(a);
      const ib = SPACE_ORDER.indexOf(b);
      if (ia !== -1 && ib !== -1) return ia - ib;
      if (ia !== -1) return -1;
      if (ib !== -1) return 1;
      return a.localeCompare(b);
    });
  }, [notes]);

  const selectedNote = notes.find((n) => n.path === selectedPath) ?? notes[0];
  const fan = React.useMemo(() => notes.filter((n) => n.folder === activeSpace), [notes, activeSpace]);

  // eslint-disable-next-line react-hooks/exhaustive-deps
  const free = React.useMemo(() => computeFreeGraph(notes), [signature]);
  const vertical = size.w < 560;
  // On portrait screens the free graph is transposed so it fills the height instead of shrinking to fit the width.
  const seedPositions = React.useCallback(
    () => Object.fromEntries(free.nodes.map((n) => [n.id, vertical ? { x: n.y * 0.68, y: n.x * 1.15 } : { x: n.x, y: n.y }])),
    [free, vertical],
  );
  const [positions, setPositions] = React.useState<Record<string, { x: number; y: number }>>(seedPositions);
  React.useEffect(() => {
    setPositions(seedPositions());
  }, [seedPositions]);

  const layout = buildLayout(spaces, activeSpace, fan, vertical);

  const insetTop = 60;
  const insetBottom = window.matchMedia("(min-width: 1024px)").matches ? 12 : 84;
  const freeBounds = React.useMemo<Box>(() => {
    const pts = Object.values(positions);
    if (pts.length === 0) return { x0: -100, y0: -100, x1: 100, y1: 100 };
    return {
      x0: Math.min(...pts.map((p) => p.x)) - (vertical ? 52 : 70),
      x1: Math.max(...pts.map((p) => p.x)) + (vertical ? 52 : 70),
      y0: Math.min(...pts.map((p) => p.y)) - 30,
      y1: Math.max(...pts.map((p) => p.y)) + 44,
    };
    // framing is computed once per layout, not on every drag
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [seedPositions]);
  const base = fit(mode === "radial" ? layout.bounds : freeBounds, size.w, size.h, insetTop, insetBottom, mode === "radial" ? (vertical ? 1 : 1.1) : 1);
  const scale = base.scale * user.zoom;
  const tx = size.w / 2 + base.x * user.zoom + user.x;
  const ty = size.h / 2 + base.y * user.zoom + user.y;

  const matchedPaths = React.useMemo(() => {
    const q = askQuery.trim().toLowerCase();
    if (!q) return null;
    return new Set(
      notes
        .filter(
          (n) =>
            n.title.toLowerCase().includes(q) ||
            stripHtml(n.content).toLowerCase().includes(q) ||
            n.folder.toLowerCase().includes(q),
        )
        .map((n) => n.path),
    );
  }, [askQuery, notes]);

  const handleAskSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    const q = askInput.trim();
    setAskQuery(q);
    if (!q) {
      setAskAnswer(null);
      return;
    }
    const lower = q.toLowerCase();
    const hits = notes.filter(
      (n) =>
        n.title.toLowerCase().includes(lower) ||
        stripHtml(n.content).toLowerCase().includes(lower) ||
        n.folder.toLowerCase().includes(lower),
    );
    if (hits.length > 0) {
      setActiveSpace(hits[0].folder);
      setSelectedPath(hits[0].path);
      setUser({ x: 0, y: 0, zoom: 1 });
      setAskAnswer(`${hits.length} matching ${hits.length === 1 ? "note" : "notes"}, focused “${hits[0].title}”.`);
    } else {
      setAskAnswer(`No note matches “${q}”.`);
    }
  };

  const edges = free.edges;
  const near = React.useMemo(() => {
    const target = hover ?? selectedPath;
    if (!target || mode !== "free") return null;
    const s = new Set([target]);
    edges.forEach((e) => {
      if (e.a === target) s.add(e.b);
      if (e.b === target) s.add(e.a);
    });
    return s;
  }, [hover, selectedPath, edges, mode]);

  // Multi-touch pointer tracking for real mobile pinch-to-zoom + pan
  const pointersRef = React.useRef<Map<number, { x: number; y: number }>>(new Map());
  const pinchRef = React.useRef<{
    dist: number;
    midX: number;
    midY: number;
    origZoom: number;
    origX: number;
    origY: number;
  } | null>(null);

  const zoomBy = (f: number) => setUser((u) => ({ ...u, zoom: Math.min(2.8, Math.max(0.5, u.zoom * f)), x: u.x * f, y: u.y * f }));

  const handleWheel = (e: React.WheelEvent) => zoomBy(e.deltaY < 0 ? 1.08 : 0.93);

  const handleCanvasPointerDown = (e: React.PointerEvent) => {
    if (e.pointerType === "mouse" && e.button !== 0) return;
    try {
      (e.currentTarget as HTMLElement).setPointerCapture(e.pointerId);
    } catch {
      /* ignore on touch browsers that disallow multi-pointer capture */
    }
    pointersRef.current.set(e.pointerId, { x: e.clientX, y: e.clientY });

    if (pointersRef.current.size === 2) {
      const [p1, p2] = [...pointersRef.current.values()];
      pinchRef.current = {
        dist: Math.max(Math.hypot(p2.x - p1.x, p2.y - p1.y), 1),
        midX: (p1.x + p2.x) / 2,
        midY: (p1.y + p2.y) / 2,
        origZoom: user.zoom,
        origX: user.x,
        origY: user.y,
      };
      setDragging(null);
      return;
    }

    if (pointersRef.current.size === 1) {
      pinchRef.current = null;
      setDragging({ type: "pan", startX: e.clientX, startY: e.clientY, origX: user.x, origY: user.y });
    }
  };

  const handleNodePointerDown = (e: React.PointerEvent, nodeId: string) => {
    e.stopPropagation();
    if (mode === "radial") {
      setSelectedPath(nodeId);
      return;
    }
    const pos = positions[nodeId] ?? { x: 0, y: 0 };
    (e.currentTarget as Element).setPointerCapture(e.pointerId);
    setDragging({ type: "node", id: nodeId, startX: e.clientX, startY: e.clientY, origX: pos.x, origY: pos.y, moved: false });
  };

  const handlePointerMove = (e: React.PointerEvent) => {
    if (pointersRef.current.has(e.pointerId)) {
      pointersRef.current.set(e.pointerId, { x: e.clientX, y: e.clientY });
    }

    if (pointersRef.current.size === 2 && pinchRef.current) {
      const [p1, p2] = [...pointersRef.current.values()];
      const dist = Math.max(Math.hypot(p2.x - p1.x, p2.y - p1.y), 1);
      const midX = (p1.x + p2.x) / 2;
      const midY = (p1.y + p2.y) / 2;
      const pinch = pinchRef.current;
      const ratio = dist / pinch.dist;
      const nextZoom = Math.min(2.8, Math.max(0.5, pinch.origZoom * ratio));
      const actualRatio = nextZoom / pinch.origZoom;
      const rect = canvasRef.current?.getBoundingClientRect();
      const cx = (rect?.left ?? 0) + size.w / 2;
      const cy = (rect?.top ?? 0) + size.h / 2;
      const relMidX = pinch.midX - cx;
      const relMidY = pinch.midY - cy;
      setUser({
        zoom: nextZoom,
        x: pinch.origX * actualRatio + relMidX * (1 - actualRatio) + (midX - pinch.midX),
        y: pinch.origY * actualRatio + relMidY * (1 - actualRatio) + (midY - pinch.midY),
      });
      return;
    }

    if (!dragging) return;
    const dx = e.clientX - dragging.startX;
    const dy = e.clientY - dragging.startY;
    if (dragging.type === "pan") {
      setUser((u) => ({ ...u, x: dragging.origX + dx, y: dragging.origY + dy }));
      return;
    }
    if (!dragging.moved && Math.hypot(dx, dy) > 4) setDragging({ ...dragging, moved: true });
    setPositions((prev) => ({
      ...prev,
      [dragging.id]: { x: dragging.origX + dx / scale, y: dragging.origY + dy / scale },
    }));
  };

  const handlePointerUp = (e: React.PointerEvent) => {
    pointersRef.current.delete(e.pointerId);
    if (pointersRef.current.size < 2) {
      pinchRef.current = null;
    }
    if (pointersRef.current.size === 1) {
      const [rem] = [...pointersRef.current.values()];
      setDragging({ type: "pan", startX: rem.x, startY: rem.y, origX: user.x, origY: user.y });
      return;
    }
    if (!dragging) return;
    if (dragging.type === "node" && !dragging.moved && !dragging.id.startsWith("agent:")) setSelectedPath(dragging.id);
    try {
      (e.currentTarget as Element).releasePointerCapture(e.pointerId);
    } catch {
      /* ignore */
    }
    setDragging(null);
  };

  const recallCols = React.useMemo(() => {
    const seed = selectedNote ? selectedNote.path.split("").reduce((a, ch) => a + ch.charCodeAt(0), 0) : 42;
    const boost = (selectedNote?.inAiContext ? 2 : 0) + Math.min(3, selectedNote?.reads.length ?? 0) * 0.45;
    return Array.from({ length: 16 }, (_, col) => {
      const wave = Math.sin((col + (seed % 7)) * 0.52) * 0.5 + 0.5;
      const spike = col === 13 || col === 14 ? 1.4 : 0;
      return Math.max(1, Math.min(6, Math.round(wave * 3 + boost + spike)));
    });
  }, [selectedNote]);

  const totalShared = notes.filter((n) => n.inAiContext).length;
  const coveragePct = notes.length > 0 ? Math.round((totalShared / notes.length) * 100) : 0;
  const gridSize = 26 * scale;
  const selectedMeta = selectedNote ? leafMeta(selectedNote) : null;

  const segBtn = (on: boolean) =>
    cn(
      "h-7 rounded-full px-3 text-xs font-medium",
      on ? "bg-primary text-primary-foreground shadow-sm hover:bg-primary/90 hover:text-primary-foreground dark:bg-brand-soft dark:text-brand dark:shadow-none dark:hover:bg-brand-soft" : "text-muted-foreground hover:bg-hover hover:text-foreground",
    );
  const iconBtn = "size-7 rounded-md text-muted-foreground hover:bg-hover hover:text-foreground";

  return (
    <div className="graph-atmosphere relative flex h-full w-full overflow-hidden">
      <div
        ref={canvasRef}
        onWheel={handleWheel}
        onPointerDown={handleCanvasPointerDown}
        onPointerMove={handlePointerMove}
        onPointerUp={handlePointerUp}
        onPointerCancel={handlePointerUp}
        className={cn(
          "relative min-w-0 flex-1 touch-none overflow-hidden select-none",
          dragging?.type === "pan" ? "cursor-grabbing" : "cursor-grab",
        )}
        style={{
          backgroundImage: mode === "free" ? "radial-gradient(circle, var(--grid-dot) 1.1px, transparent 1.2px)" : undefined,
          backgroundSize: `${gridSize}px ${gridSize}px`,
          backgroundPosition: `${tx}px ${ty}px`,
        }}
      >
        {/* Floating toolbar: right-aligned on phones so it never meets the menu button */}
        <div
          onPointerDown={(e) => e.stopPropagation()}
          className="glass absolute top-3 right-3 z-20 flex items-center gap-0.5 rounded-full p-1 md:right-auto md:left-1/2 md:-translate-x-1/2"
        >
          <Button
            type="button"
            variant="ghost"
            size="sm"
            aria-pressed={mode === "radial"}
            onClick={() => {
              setMode("radial");
              setUser({ x: 0, y: 0, zoom: 1 });
            }}
            className={segBtn(mode === "radial")}
          >
            Branches
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="sm"
            aria-pressed={mode === "free"}
            onClick={() => {
              setMode("free");
              setUser({ x: 0, y: 0, zoom: 1 });
            }}
            className={segBtn(mode === "free")}
          >
            Canvas
          </Button>
          <span aria-hidden="true" className="mx-0.5 h-4 w-px bg-border sm:mx-1" />
          <Button type="button" variant="ghost" size="icon-sm" aria-label="Zoom out" onClick={() => zoomBy(1 / 1.18)} className={iconBtn}>
            <Minus className="size-4" />
          </Button>
          <Button type="button" variant="ghost" size="icon-sm" aria-label="Zoom in" onClick={() => zoomBy(1.18)} className={iconBtn}>
            <Plus className="size-4" />
          </Button>
          <Button type="button" variant="ghost" size="icon-sm" aria-label="Fit to screen" onClick={() => setUser({ x: 0, y: 0, zoom: 1 })} className={iconBtn}>
            <CornersOut className="size-4" />
          </Button>
        </div>

        <svg
          width={size.w}
          height={size.h}
          role="img"
          aria-label="Memory graph"
          className="block h-full w-full"
          onPointerLeave={() => setHover(null)}
        >
          <defs>
            <radialGradient id={id("aura")} cx="50%" cy="50%" r="50%">
              <stop offset="0%" style={{ stopColor: "var(--g-aura)" }} />
              <stop offset="100%" style={{ stopColor: "var(--g-aura)", stopOpacity: 0 }} />
            </radialGradient>
            <radialGradient id={id("disc")} cx="50%" cy="38%" r="62%">
              <stop offset="0%" style={{ stopColor: "var(--g-disc-in)" }} />
              <stop offset="100%" style={{ stopColor: "var(--g-disc-out)" }} />
            </radialGradient>
            <radialGradient id={id("sphere")} cx="36%" cy="30%" r="72%">
              <stop offset="0%" style={{ stopColor: "var(--g-sphere-a)" }} />
              <stop offset="30%" style={{ stopColor: "var(--g-sphere-b)" }} />
              <stop offset="66%" style={{ stopColor: "var(--g-sphere-c)" }} />
              <stop offset="100%" style={{ stopColor: "var(--g-sphere-d)" }} />
            </radialGradient>
            <radialGradient id={id("sphere-glow")} cx="50%" cy="50%" r="50%">
              <stop offset="0%" stopColor="#e8a962" stopOpacity="0.55" />
              <stop offset="55%" stopColor="#e8a962" stopOpacity="0.14" />
              <stop offset="100%" stopColor="#e8a962" stopOpacity="0" />
            </radialGradient>
            <radialGradient id={id("bloom")} cx="50%" cy="50%" r="50%">
              <stop offset="0%" style={{ stopColor: "var(--g-bloom)" }} />
              <stop offset="40%" style={{ stopColor: "var(--g-bloom)", stopOpacity: 0.28 }} />
              <stop offset="100%" style={{ stopColor: "var(--g-bloom)", stopOpacity: 0 }} />
            </radialGradient>
            <linearGradient id={id("card")} x1="0" y1="0" x2="0" y2="1">
              <stop offset="0%" style={{ stopColor: "var(--g-card-top)" }} />
              <stop offset="100%" style={{ stopColor: "var(--g-card-bot)" }} />
            </linearGradient>
            <linearGradient id={id("card-on")} x1="0" y1="0" x2="0" y2="1">
              <stop offset="0%" style={{ stopColor: "var(--g-card-on-top)" }} />
              <stop offset="100%" style={{ stopColor: "var(--g-card-on-bot)" }} />
            </linearGradient>
            <linearGradient
              id={id("hot")}
              gradientUnits="userSpaceOnUse"
              x1={layout.junction?.x ?? 0}
              y1={layout.junction?.y ?? 0}
              x2={layout.vertical ? (layout.junction?.x ?? 0) + 40 : (layout.junction?.x ?? 0) + 260}
              y2={layout.vertical ? (layout.leaves.at(-1)?.y ?? 0) : layout.junction?.y ?? 0}
            >
              <stop offset="0%" style={{ stopColor: "var(--g-hot-a)" }} />
              <stop offset="100%" style={{ stopColor: "var(--g-hot-b)" }} />
            </linearGradient>
            <filter id={id("lift")} x="-30%" y="-40%" width="160%" height="190%">
              <feDropShadow dx="0" dy="6" stdDeviation="9" style={{ floodColor: "var(--g-shadow)" }} />
            </filter>
            <filter id={id("soft")} x="-50%" y="-50%" width="200%" height="200%">
              <feGaussianBlur stdDeviation="2.4" />
            </filter>
          </defs>

          <g transform={`translate(${tx} ${ty}) scale(${scale})`}>
            {mode === "radial" ? (
              <>
                {/* Aura anchored to the vault, so the light follows the graph */}
                <circle cx={layout.root.x} cy={layout.root.y} r={340} fill={`url(#${id("aura")})`} className="pointer-events-none" />

                {/* Vault -> spaces */}
                {layout.rootFibers.map((f) => {
                  const on = f.space === activeSpace;
                  return (
                    <path
                      key={f.space}
                      d={f.d}
                      fill="none"
                      style={{ stroke: on ? "var(--g-hot-b)" : "var(--g-fiber)" }}
                      strokeOpacity={on ? 0.9 : 0.7}
                      strokeWidth={on ? 1.6 : 1}
                      strokeLinecap="round"
                    />
                  );
                })}

                {/* Trunk (vertical layout only) */}
                {layout.trunk && (
                  <path d={layout.trunk} fill="none" style={{ stroke: "var(--g-hot-b)" }} strokeWidth={1.6} strokeLinecap="round" />
                )}

                {/* Fiber fan */}
                {layout.leaves.map((l) => {
                  const sel = l.note.path === selectedPath;
                  const hov = l.note.path === hover;
                  const hit = matchedPaths ? matchedPaths.has(l.note.path) : true;
                  const d = layout.leafFiber(l.x, l.y);
                  return (
                    <g key={`f-${l.note.path}`} className="pointer-events-none">
                      {sel && <path d={d} fill="none" style={{ stroke: "var(--g-hot-b)" }} strokeOpacity={0.45} strokeWidth={4} filter={`url(#${id("soft")})`} />}
                      <path
                        d={d}
                        fill="none"
                        style={{ stroke: sel || hov ? `url(#${id("hot")})` : "var(--g-fiber)" }}
                        strokeOpacity={!hit ? 0.25 : 1}
                        strokeWidth={sel ? 1.7 : hov ? 1.4 : 1}
                        strokeLinecap="round"
                        className="transition-[stroke-width] duration-200"
                      />
                      {sel && (
                        <path d={d} fill="none" style={{ stroke: "var(--g-spark)" }} strokeOpacity={0.9} strokeWidth={1.4} strokeDasharray="14 106" strokeLinecap="round" className="fiber-pulse" />
                      )}
                    </g>
                  );
                })}

                {/* Junction flare */}
                {layout.junction && (
                  <g transform={`translate(${layout.junction.x} ${layout.junction.y})`} className="pointer-events-none">
                    <circle r={30} fill={`url(#${id("bloom")})`} />
                    <circle r={2.6} style={{ fill: "var(--g-spark)" }} />
                  </g>
                )}

                {/* Vault orb: title above, sphere centered, count below, all inside the disc */}
                <g transform={`translate(${layout.root.x} ${layout.root.y})`}>
                  <circle r={ORB_R + 12} fill="none" style={{ stroke: "var(--g-ring)" }} strokeWidth={1} />
                  <circle r={ORB_R} fill={`url(#${id("disc")})`} style={{ stroke: "var(--g-disc-stroke)" }} strokeWidth={1} filter={`url(#${id("lift")})`} />
                  <circle r={SPHERE_R * 2.6} fill={`url(#${id("sphere-glow")})`} />
                  <circle
                    r={TICK_R}
                    fill="none"
                    style={{ stroke: "var(--g-hot-b)" }}
                    strokeOpacity={0.55}
                    strokeWidth={1.6}
                    strokeDasharray="0.01 6"
                    strokeLinecap="round"
                    className="orbit-slow"
                  />
                  <circle r={SPHERE_R} fill={`url(#${id("sphere")})`} />
                  <ellipse cx={-7} cy={-9} rx={8} ry={5} fill="#ffffff" fillOpacity={0.45} transform="rotate(-28 -7 -9)" />
                  <text y={-TICK_R - 15} textAnchor="middle" className="fill-foreground" style={{ fontSize: 13, fontWeight: 500, letterSpacing: "-0.01em" }}>
                    Memtwig Vault
                  </text>
                  <text y={TICK_R + 23} textAnchor="middle" className="tabular fill-muted-foreground" style={{ fontSize: 11 }}>
                    {totalShared} of {notes.length} shared
                  </text>
                </g>

                {/* Space cards: number + name, nothing decorative */}
                {layout.cards.map((c) => {
                  const on = c.space === activeSpace;
                  return (
                    <g
                      key={c.space}
                      transform={`translate(${c.x} ${c.y})`}
                      role="button"
                      aria-label={`${c.space}, ${c.count} notes`}
                      aria-pressed={on}
                      onPointerDown={(e) => {
                        e.stopPropagation();
                        setActiveSpace(c.space);
                        setUser({ x: 0, y: 0, zoom: 1 });
                        const first = notes.find((n) => n.folder === c.space);
                        if (first) setSelectedPath(first.path);
                      }}
                      className="group cursor-pointer"
                    >
                      <rect
                        x={-c.w / 2}
                        y={-c.h / 2}
                        width={c.w}
                        height={c.h}
                        rx={11}
                        fill={`url(#${id(on ? "card-on" : "card")})`}
                        style={{ stroke: on ? "var(--g-card-on-stroke)" : "var(--g-card-stroke)" }}
                        strokeWidth={1}
                        filter={on ? `url(#${id("lift")})` : undefined}
                      />
                      {/* lit top rim */}
                      <path
                        d={`M ${-c.w / 2 + 11} ${-c.h / 2 + 0.75} H ${c.w / 2 - 11}`}
                        style={{ stroke: "var(--g-card-rim)" }}
                        strokeWidth={1}
                        strokeLinecap="round"
                      />
                      <text x={-c.w / 2 + 14} y={-3} className="tabular fill-foreground" style={{ fontSize: 20, fontWeight: 500, letterSpacing: "-0.02em" }}>
                        {c.count}
                      </text>
                      <text
                        x={-c.w / 2 + 14}
                        y={17}
                        className={on ? "fill-brand" : "fill-muted-foreground group-hover:fill-foreground"}
                        style={{ fontSize: 12, fontWeight: on ? 500 : 400 }}
                      >
                        {c.space}
                      </text>
                      {!layout.vertical && (
                        <text x={c.w / 2 - 14} y={-3} textAnchor="end" className="tabular fill-muted-foreground" style={{ fontSize: 11 }}>
                          {c.shared === c.count ? "all shared" : c.shared === 0 ? "private" : `${c.shared} shared`}
                        </text>
                      )}
                    </g>
                  );
                })}

                {/* Leaves */}
                {layout.leaves.map((l) => {
                  const sel = l.note.path === selectedPath;
                  const hov = l.note.path === hover;
                  const hit = matchedPaths ? matchedPaths.has(l.note.path) : true;
                  const meta = leafMeta(l.note);
                  const w = layout.leafWidth;
                  return (
                    <g
                      key={l.note.path}
                      transform={`translate(${l.x} ${l.y})`}
                      role="button"
                      aria-label={l.note.title || "Untitled"}
                      aria-pressed={sel}
                      onPointerDown={(e) => handleNodePointerDown(e, l.note.path)}
                      onDoubleClick={() => onOpenNote(l.note.path)}
                      onPointerEnter={() => setHover(l.note.path)}
                      className={cn("cursor-pointer transition-opacity duration-200", !hit && "opacity-30")}
                    >
                      <rect
                        x={-12}
                        y={-22}
                        width={w + 12}
                        height={44}
                        rx={10}
                        fill={sel ? `url(#${id("card-on")})` : hov ? "var(--g-leaf-hover)" : "transparent"}
                        style={{ stroke: sel ? "var(--g-card-on-stroke)" : "transparent" }}
                        strokeWidth={1}
                        filter={sel ? `url(#${id("lift")})` : undefined}
                      />
                      {/* node marker: solid = yours, violet ring = AI-written, dashed = not shared */}
                      {meta.tone === "off" ? (
                        <circle r={3.6} fill="none" className="stroke-faint" strokeWidth={1.2} strokeDasharray="1.6 1.6" />
                      ) : l.note.source !== "you" ? (
                        <circle r={3.6} className="fill-background stroke-ai" strokeWidth={1.6} />
                      ) : (
                        <circle r={sel ? 4 : 3.4} style={{ fill: sel ? "var(--g-hot-b)" : "var(--g-node)" }} />
                      )}
                      <foreignObject x={12} y={-19} width={w - 16} height={38}>
                        <div className="flex h-full min-w-0 flex-col justify-center">
                          <p
                            className={cn(
                              "truncate text-[0.8125rem] leading-[1.2] tracking-[-0.005em]",
                              sel ? "font-medium text-foreground" : hit ? "text-foreground/90" : "text-muted-foreground",
                            )}
                          >
                            {l.note.title || "Untitled"}
                          </p>
                          <p
                            className={cn(
                              "tabular mt-[3px] flex min-w-0 items-center gap-1.5 text-[0.6875rem] leading-none",
                              meta.tone === "proposal" ? "text-foreground/80" : meta.tone === "ai" ? "text-ai" : "text-muted-foreground",
                            )}
                          >
                            {meta.agent && <ServiceIcon id={meta.agent} className="size-3 shrink-0" />}
                            <span className="truncate">{meta.text}</span>
                          </p>
                        </div>
                      </foreignObject>
                    </g>
                  );
                })}
              </>
            ) : (
              <>
                {edges.map((e, i) => {
                  const a = positions[e.a];
                  const b = positions[e.b];
                  if (!a || !b) return null;
                  const lit = near ? near.has(e.a) && near.has(e.b) : true;
                  const mx = (a.x + b.x) / 2;
                  const my = (a.y + b.y) / 2;
                  const bend = 0.14;
                  const cx = mx - (b.y - a.y) * bend;
                  const cy = my + (b.x - a.x) * bend;
                  return (
                    <path
                      key={i}
                      d={`M ${a.x} ${a.y} Q ${cx} ${cy}, ${b.x} ${b.y}`}
                      fill="none"
                      style={{ stroke: e.kind === "read" ? "var(--g-hot-b)" : "var(--g-edge)" }}
                      strokeOpacity={lit ? (e.kind === "read" ? 0.6 : e.kind === "tree" ? 0.9 : 0.55) : 0.12}
                      strokeWidth={e.kind === "tree" ? 1.4 : 1}
                      strokeDasharray={e.kind === "read" ? "3 4" : undefined}
                      strokeLinecap="round"
                      className="transition-[stroke-opacity] duration-200"
                    />
                  );
                })}
                {free.nodes.map((n) => {
                  const pos = positions[n.id] ?? { x: n.x, y: n.y };
                  const dim = near ? !near.has(n.id) : false;
                  const isAgent = n.kind === "agent";
                  const sel = n.id === selectedPath;
                  const r = isAgent ? 15 : sel ? 6 : 4.5;
                  return (
                    <g
                      key={n.id}
                      transform={`translate(${pos.x} ${pos.y})`}
                      className={cn(
                        "transition-opacity duration-200",
                        dim && "opacity-35",
                        dragging?.type === "node" && dragging.id === n.id ? "cursor-grabbing" : "cursor-pointer",
                      )}
                      onPointerEnter={() => setHover(n.id)}
                      onPointerDown={(e) => handleNodePointerDown(e, n.id)}
                      onDoubleClick={() => {
                        if (!isAgent) onOpenNote(n.id);
                      }}
                    >
                      <circle r={r + 12} fill="transparent" />
                      {isAgent ? (
                        <>
                          <circle r={r} fill={`url(#${id("card")})`} style={{ stroke: "var(--g-card-stroke)" }} strokeWidth={1} filter={`url(#${id("lift")})`} />
                          <foreignObject x={-7} y={-7} width={14} height={14}>
                            <div className="flex size-4 items-center justify-center text-foreground">
                              <ServiceIcon id={n.agent!} className="size-4" />
                            </div>
                          </foreignObject>
                        </>
                      ) : (
                        <>
                          {sel && <circle r={r + 6} fill="none" style={{ stroke: "var(--g-hot-b)" }} strokeOpacity={0.4} strokeWidth={1} />}
                          {n.off ? (
                            <circle r={r} fill="none" className="stroke-faint" strokeWidth={1.2} strokeDasharray="1.6 1.6" />
                          ) : n.kind === "ai" ? (
                            <circle r={r} className="fill-background stroke-ai" strokeWidth={1.6} />
                          ) : (
                            <circle r={r} style={{ fill: sel ? "var(--g-hot-b)" : "var(--g-node)" }} />
                          )}
                        </>
                      )}
                      <text
                        y={r + 16}
                        textAnchor="middle"
                        className={cn("graph-label", sel || hover === n.id ? "fill-foreground" : n.off ? "fill-faint" : "fill-muted-foreground")}
                        style={{ fontSize: 12, fontWeight: sel ? 500 : 400 }}
                      >
                        {n.label}
                      </text>
                    </g>
                  );
                })}
              </>
            )}
          </g>
        </svg>

        {/* Legend for the free canvas: marks only, no status dots */}
        {mode === "free" && (
          <div
            onPointerDown={(e) => e.stopPropagation()}
            className="glass absolute bottom-3 left-3 z-10 hidden items-center gap-4 rounded-xl px-3 py-2 text-xs text-muted-foreground lg:flex"
          >
            <span className="inline-flex items-center gap-1.5">
              <svg aria-hidden="true" width="10" height="10"><circle cx="5" cy="5" r="3.5" style={{ fill: "var(--g-node)" }} /></svg>
              Yours
            </span>
            <span className="inline-flex items-center gap-1.5">
              <svg aria-hidden="true" width="10" height="10"><circle cx="5" cy="5" r="3.4" className="fill-background stroke-ai" strokeWidth="1.5" /></svg>
              Written by AI
            </span>
            <span className="inline-flex items-center gap-1.5">
              <svg aria-hidden="true" width="10" height="10"><circle cx="5" cy="5" r="3.4" fill="none" className="stroke-faint" strokeWidth="1.2" strokeDasharray="1.6 1.6" /></svg>
              Not shared
            </span>
            <span className="inline-flex items-center gap-1.5">
              <svg aria-hidden="true" width="18" height="10"><path d="M1 5 H17" style={{ stroke: "var(--g-hot-b)" }} strokeDasharray="3 3" /></svg>
              AI read
            </span>
          </div>
        )}

        {/* Compact selected-note bar below lg */}
        {selectedNote && (
          <div
            onPointerDown={(e) => e.stopPropagation()}
            className="glass absolute right-3 bottom-3 left-3 z-20 flex items-center justify-between gap-3 rounded-2xl py-2.5 pr-2.5 pl-3.5 lg:hidden"
          >
            <div className="min-w-0">
              <p className="truncate text-[0.8125rem] font-medium text-foreground">{selectedNote.title || "Untitled"}</p>
              <p className="tabular mt-0.5 flex min-w-0 items-center gap-1.5 text-xs text-muted-foreground">
                {selectedMeta?.agent && <ServiceIcon id={selectedMeta.agent} className="size-3 shrink-0" />}
                <span className="truncate">
                  {selectedNote.folder} · {selectedMeta?.text}
                </span>
              </p>
            </div>
            <Button type="button" size="sm" onClick={() => onOpenNote(selectedNote.path)} className="h-8 shrink-0 rounded-md px-3.5 text-xs">
              Open
            </Button>
          </div>
        )}
      </div>

      {/* Inspector */}
      {selectedNote && (
        <aside aria-label="Selected note" className="hidden h-full w-[340px] shrink-0 flex-col p-3 pl-0 lg:flex">
          <div className="glass-strong flex min-h-0 flex-1 flex-col overflow-hidden rounded-[20px]">
            <div className="scroll-thin flex-1 space-y-3 overflow-y-auto p-5">
              <p className="tabular flex items-center justify-between gap-2 text-xs text-muted-foreground">
                <span>{selectedNote.folder}</span>
                <span>{selectedNote.updatedLabel}</span>
              </p>
              <h2 className="text-xl leading-[1.25] font-medium tracking-[-0.02em] text-balance text-foreground">
                {selectedNote.title || "Untitled"}
              </h2>

              <div className="flex items-center justify-between gap-3 rounded-[14px] border border-border bg-[var(--g-inset)] py-2 pr-2 pl-3.5">
                <p className={cn("min-w-0 truncate text-xs", selectedNote.inAiContext ? "text-brand" : "text-muted-foreground")}>
                  {selectedNote.inAiContext ? "Shared with your AI" : "Private, AI can't read it"}
                </p>
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  onClick={() => onOpenNote(selectedNote.path)}
                  className="h-7 shrink-0 rounded-md px-2.5 text-xs font-normal"
                >
                  Open note
                </Button>
              </div>

              {selectedNote.proposal && (
                <div className="rounded-[14px] border border-brand/25 bg-brand-soft/50 p-3.5">
                  <p className="flex items-center gap-2 text-[0.8125rem] font-medium text-foreground">
                    <AgentAvatar agent={selectedNote.proposal.agent} size="xs" />
                    {AGENTS[selectedNote.proposal.agent].name} proposes{" "}
                    {selectedNote.proposal.add.length + selectedNote.proposal.replace.length} edits
                  </p>
                  <p className="mt-1 text-xs text-muted-foreground">In “{selectedNote.proposal.section}”</p>
                </div>
              )}

              <div className="rounded-[14px] border border-border bg-[var(--g-inset)] p-3.5">
                <div className="flex items-end justify-between gap-3">
                  <div>
                    <p className="text-xs text-muted-foreground">Vault shared with AI</p>
                    <p className="tabular mt-1.5 text-[1.75rem] leading-none font-medium tracking-tight text-foreground">{coveragePct}%</p>
                    <p className="tabular mt-1 text-xs text-muted-foreground">
                      {totalShared} of {notes.length} notes
                    </p>
                  </div>
                  <div aria-hidden="true" className="grid grid-flow-col items-end gap-[3px]">
                    {recallCols.map((h, ci) => (
                      <div key={ci} className="flex flex-col-reverse gap-[3px]">
                        {Array.from({ length: 6 }, (_, ri) => (
                          <span
                            key={ri}
                            className={cn(
                              "block size-[4px] rounded-[1px]",
                              ri < h ? (ci >= 13 ? "bg-brand" : "bg-brand/45") : "bg-foreground/[0.08]",
                            )}
                          />
                        ))}
                      </div>
                    ))}
                  </div>
                </div>
              </div>

              <div className="grid grid-cols-2 gap-2">
                {[
                  { v: String(selectedNote.reads.length), l: "AI reads" },
                  { v: String(selectedNote.links.length), l: "Linked notes" },
                  { v: String(wordCount(selectedNote.content)), l: "Words" },
                ].map((s) => (
                  <div key={s.l} className="rounded-[14px] border border-border bg-[var(--g-inset)] px-3 py-2.5">
                    <p className="tabular text-lg font-medium text-foreground">{s.v}</p>
                    <p className="text-xs text-muted-foreground">{s.l}</p>
                  </div>
                ))}
                <div className="rounded-[14px] border border-border bg-[var(--g-inset)] px-3 py-2.5">
                  <p className="flex items-center gap-1.5 text-lg font-medium text-foreground">
                    {selectedNote.source !== "you" && <ServiceIcon id={selectedNote.source} className="size-[18px]" />}
                    <span className="truncate">{selectedNote.source === "you" ? "You" : AGENTS[selectedNote.source].name}</span>
                  </p>
                  <p className="text-xs text-muted-foreground">Author</p>
                </div>
              </div>

              {selectedNote.reads.length > 0 && (
                <div className="space-y-2 pt-1">
                  {selectedNote.reads.slice(0, 3).map((r, i) => (
                    <div key={i} className="flex items-center gap-2.5 text-xs">
                      <ServiceIcon id={r.agent} className="size-4 shrink-0" />
                      <span className="min-w-0 flex-1 truncate text-foreground/85">{r.query ?? `${AGENTS[r.agent].name} read it`}</span>
                      <span className="tabular shrink-0 text-muted-foreground">{r.when}</span>
                    </div>
                  ))}
                </div>
              )}

              {askAnswer && (
                <div className="flex items-start justify-between gap-2 rounded-[14px] border border-border bg-[var(--g-inset)] px-3 py-2.5 text-xs text-foreground">
                  <span>{askAnswer}</span>
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon-xs"
                    aria-label="Clear filter"
                    onClick={() => {
                      setAskInput("");
                      setAskQuery("");
                      setAskAnswer(null);
                    }}
                    className="size-5 shrink-0 text-muted-foreground"
                  >
                    <X className="size-3" />
                  </Button>
                </div>
              )}
            </div>

            <form onSubmit={handleAskSubmit} className="graph-ask border-t border-border p-3">
              <div className="flex items-center gap-1.5 rounded-[14px] border border-border bg-card py-1 pr-1 pl-2.5 shadow-xs">
                <Input
                  value={askInput}
                  onChange={(e) => setAskInput(e.target.value)}
                  placeholder="Ask your memory…"
                  aria-label="Ask your memory"
                  className="h-8 border-0 bg-transparent px-1 text-[0.8125rem] shadow-none focus-visible:ring-0 dark:bg-transparent"
                />
                <Button type="submit" size="icon-xs" aria-label="Ask" className="size-7 shrink-0 rounded-md">
                  <PaperPlaneTilt className="size-4" weight="fill" />
                </Button>
              </div>
            </form>
          </div>
        </aside>
      )}
    </div>
  );
}
