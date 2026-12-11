import * as React from "react";
import { ArrowsClockwise, CaretDown, CaretRight, ClockCountdown, Plus } from "@phosphor-icons/react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { cn } from "@/lib/utils";

/** One block of the timeline (or of a zoom result). Mirrors episodic.Span. */
export type EpisodeSpan = {
  start: number;
  end: number;
  text?: string;
  summary?: string;
  date?: string;
  pending?: boolean;
  mode?: string;
  forgotten?: boolean;
};

/** A dyadic block awaiting compression. Mirrors episodic.PendingBlock. */
export type PendingBlock = {
  start: number;
  end: number;
  mode: string;
  inputs: string[] | null;
  ready: boolean;
};

type Timeline = {
  vault: string;
  vaults: string[] | null;
  scope: string;
  scopes: string[] | null;
  total: number;
  budget: number;
  spans: EpisodeSpan[] | null;
  pending_count: number;
  next_pending: PendingBlock | null;
};

type VaultInfo = { name: string; default_write: string };

const MAX_BYTES = 280;
const BUDGETS = [12, 20, 32];
const SCOPE_RE = /^[a-z0-9][a-z0-9_-]{0,63}$/;

/** Same normalisation as the backend: every whitespace run collapses to one space. */
function normalizeText(s: string): string {
  return s.replace(/\s+/g, " ").trim();
}

function byteLength(s: string): number {
  return new TextEncoder().encode(s).length;
}

function spanKey(span: { start: number; end: number }): string {
  return `${span.start}-${span.end}`;
}

function spanSize(span: { start: number; end: number }): number {
  return span.end - span.start;
}

function rangeLabel(span: EpisodeSpan): string {
  return spanSize(span) <= 1 ? `#${span.start}` : `#${span.start}..${span.end - 1} (×${spanSize(span)})`;
}

type Row = { span: EpisodeSpan; depth: number };

/** Flattens the zoom tree: every open dyadic node is followed by its two children. */
function flattenRows(
  spans: EpisodeSpan[],
  depth: number,
  children: Record<string, EpisodeSpan[]>,
  open: Set<string>,
): Row[] {
  const out: Row[] = [];
  for (const span of spans) {
    out.push({ span, depth });
    const key = spanKey(span);
    const kids = children[key];
    if (spanSize(span) > 1 && open.has(key) && kids) {
      out.push(...flattenRows(kids, depth + 1, children, open));
    }
  }
  return out;
}

async function readError(res: Response): Promise<string> {
  const body = await res.json().catch(() => null);
  return body?.error ?? res.statusText;
}

function PendingBanner({
  block,
  writable,
  busy,
  onCompress,
}: {
  block: PendingBlock;
  writable: boolean;
  busy: boolean;
  onCompress: (summary: string) => void;
}) {
  const [summary, setSummary] = React.useState("");
  const [inputsOpen, setInputsOpen] = React.useState(false);
  const clean = normalizeText(summary);
  const bytes = byteLength(clean);
  const over = bytes > MAX_BYTES;
  const inputs = block.inputs ?? [];

  return (
    <div className="rounded-md border border-amber-500/25 bg-amber-500/[0.06] px-3.5 py-3">
      <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
        <div className="flex flex-wrap items-center gap-2">
          <Badge variant="warn">pending</Badge>
          <span className="tabular-nums text-foreground">
            [{block.start}..{block.end})
          </span>
          <span className="text-muted-foreground">
            {block.mode} · {inputs.length} {inputs.length === 1 ? "input" : "inputs"}
          </span>
        </div>
        <Button variant="ghost" size="sm" onClick={() => setInputsOpen((v) => !v)}>
          {inputsOpen ? "Hide inputs" : "Show inputs"}
        </Button>
      </div>

      {inputsOpen && (
        <ul className="mt-2 space-y-1 border-l border-border pl-3 text-xs leading-relaxed text-muted-foreground">
          {inputs.length === 0 ? (
            <li>No inputs available.</li>
          ) : (
            inputs.map((input, i) => (
              <li key={i} className="break-words">
                {input}
              </li>
            ))
          )}
        </ul>
      )}

      <form
        onSubmit={(e) => {
          e.preventDefault();
          if (clean && !over) onCompress(clean);
        }}
        className="mt-2.5 flex items-center gap-2"
      >
        <Input
          value={summary}
          onChange={(e) => setSummary(e.target.value)}
          placeholder="One-line summary for this block..."
          disabled={!writable || busy}
          aria-label="Summary"
        />
        <span className={cn("shrink-0 text-[11px] tabular-nums", over ? "text-red-400" : "text-muted-foreground")}>
          {bytes}/{MAX_BYTES}
        </span>
        <Button type="submit" size="sm" disabled={!writable || busy || !clean || over}>
          Save
        </Button>
      </form>
      {!writable && (
        <p className="mt-1.5 text-[11px] text-muted-foreground">
          This vault does not allow direct writes: episodes are read-only here.
        </p>
      )}
    </div>
  );
}

/** Everything the timeline is keyed by. A new object means a new tiling. */
type TimelineCtx = { scope: string; vault: string; budget: number };

/** A search hit on an episode log: open the Episodes view on this vault and scope. */
export type EpisodeFocus = { vault: string; scope: string; seq: number };

/**
 * The context a search hit asks for: its scope, and its vault unless the sidebar filter already
 * pins one (or the vault is unknown, e.g. it was removed since the hit was indexed).
 */
function focusedCtx(
  cur: TimelineCtx,
  focus: EpisodeFocus | null,
  vaultFilter: string,
  vaults: VaultInfo[],
): TimelineCtx {
  if (!focus) return cur;
  const vault = vaultFilter === "all" && vaults.some((v) => v.name === focus.vault) ? focus.vault : cur.vault;
  const scope = SCOPE_RE.test(focus.scope) ? focus.scope : cur.scope;
  return vault === cur.vault && scope === cur.scope ? cur : { ...cur, vault, scope };
}

export function EpisodesView({
  vaults,
  flash,
  vaultFilter = "all",
  focus = null,
}: {
  vaults: VaultInfo[];
  flash: (msg: string) => void;
  vaultFilter?: string;
  focus?: EpisodeFocus | null;
}) {
  const [ctx, setCtx] = React.useState<TimelineCtx>(() =>
    focusedCtx(
      { scope: "default", vault: vaultFilter === "all" ? "" : vaultFilter, budget: 20 },
      focus,
      vaultFilter,
      vaults,
    ),
  );
  const { scope, vault: selectedVault, budget } = ctx;
  const [newScope, setNewScope] = React.useState("");
  const [data, setData] = React.useState<Timeline | null>(null);
  const [loading, setLoading] = React.useState(false);
  const [error, setError] = React.useState<string | null>(null);
  const [pending, setPending] = React.useState<PendingBlock | null>(null);
  const [pendingCount, setPendingCount] = React.useState(0);
  const [text, setText] = React.useState("");
  const [busy, setBusy] = React.useState<"add" | "compress" | "forget" | null>(null);
  const [children, setChildren] = React.useState<Record<string, EpisodeSpan[]>>({});
  const [open, setOpen] = React.useState<Set<string>>(() => new Set());
  const [zoomBusy, setZoomBusy] = React.useState<Set<string>>(() => new Set());
  const [confirmForget, setConfirmForget] = React.useState<string | null>(null);

  // A response is applied only if the view still wants it:
  //  - ctxRef mirrors ctx synchronously, so a fetch bound to an older scope/vault/budget is dropped;
  //  - loadSeqRef makes the newest timeline request win over one that is still in flight;
  //  - zoomGenRef is bumped by resetZoom(), so halves fetched for an older tiling are dropped.
  const ctxRef = React.useRef(ctx);
  const loadSeqRef = React.useRef(0);
  const zoomGenRef = React.useRef(0);

  const activeVault = selectedVault || data?.vault || "";
  const vaultInfo = vaults.find((v) => v.name === activeVault);
  const writable = !vaultInfo || vaultInfo.default_write === "direct";
  const vaultOptions = data?.vaults?.length ? data.vaults : vaults.map((v) => v.name);
  const scopeOptions = React.useMemo(
    () => [...new Set([scope, ...(data?.scopes ?? [])])],
    [scope, data?.scopes],
  );

  const load = React.useCallback(async (): Promise<Timeline | null> => {
    const seq = ++loadSeqRef.current;
    const stale = () => ctxRef.current !== ctx || loadSeqRef.current !== seq;
    setLoading(true);
    try {
      const qs = new URLSearchParams({ scope: ctx.scope, budget: String(ctx.budget) });
      if (ctx.vault) qs.set("vault", ctx.vault);
      const res = await fetch(`/api/v1/episodes?${qs.toString()}`);
      if (stale()) return null;
      if (!res.ok) {
        const msg = await readError(res);
        if (!stale()) setError(msg);
        return null;
      }
      const body: Timeline = await res.json();
      if (stale()) return null;
      setData(body);
      setPendingCount(body.pending_count ?? 0);
      setError(null);
      return body;
    } catch {
      if (!stale()) setError("Backend unreachable");
      return null;
    } finally {
      if (loadSeqRef.current === seq) setLoading(false);
    }
  }, [ctx]);

  const refresh = React.useCallback(async () => {
    const body = await load();
    if (body) setPending(body.next_pending ?? null);
  }, [load]);

  React.useEffect(() => {
    void refresh();
  }, [refresh]);

  /** The tiling changed (scope, vault, budget, or a write): drop every expansion and every zoom in flight. */
  function resetZoom() {
    zoomGenRef.current += 1;
    setChildren({});
    setOpen(new Set());
    setZoomBusy(new Set());
    setConfirmForget(null);
  }

  /** Scope, vault and budget changes re-tile the timeline: drop every expansion, then switch. */
  function applyCtx(next: TimelineCtx) {
    resetZoom();
    ctxRef.current = next;
    setCtx(next);
  }

  // The sidebar vault filter pins the vault when it names one; "all" leaves the choice to the view
  // (the timeline always shows a single vault, "" being the server's primary one).
  React.useEffect(() => {
    if (vaultFilter === "all") return;
    const cur = ctxRef.current;
    if (cur.vault === vaultFilter) return;
    applyCtx({ ...cur, vault: vaultFilter });
  }, [vaultFilter]);

  // A search hit on `.episodes/<scope>.jsonl`: show that scope, and that vault when nothing pins another.
  React.useEffect(() => {
    const cur = ctxRef.current;
    const next = focusedCtx(cur, focus, vaultFilter, vaults);
    if (next === cur) return;
    applyCtx(next);
  }, [focus]);

  function applyNewScope(e: React.FormEvent) {
    e.preventDefault();
    const candidate = newScope.trim().toLowerCase();
    if (!SCOPE_RE.test(candidate)) {
      flash("Invalid scope: use a-z, 0-9, - and _ (max 64 chars)");
      return;
    }
    setNewScope("");
    if (candidate === scope) return;
    applyCtx({ ...ctx, scope: candidate });
  }

  async function addEpisode(e: React.FormEvent) {
    e.preventDefault();
    const clean = normalizeText(text);
    if (!clean || byteLength(clean) > MAX_BYTES) return;
    const mine = ctx;
    setBusy("add");
    try {
      const res = await fetch("/api/v1/episodes", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ vault: activeVault, scope: mine.scope, text: clean }),
      });
      if (!res.ok) {
        flash(`Add failed: ${await readError(res)}`);
        return;
      }
      const body = await res.json();
      setText("");
      // The view moved to another scope/vault/budget meanwhile: its own load owns the state now.
      if (ctxRef.current !== mine) return;
      // Cover(T+1, budget) re-tiles the tree, so every expansion is stale.
      resetZoom();
      // The block this episode just closed is the one worth summarising now.
      setPending(body.pending_compression ?? body.next_pending ?? null);
      await load();
      flash(`Episode #${body.episode?.idx ?? body.total - 1} added`);
    } finally {
      setBusy(null);
    }
  }

  async function compress(block: PendingBlock, summary: string) {
    const mine = ctx;
    setBusy("compress");
    try {
      const res = await fetch("/api/v1/episodes/compress", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ vault: activeVault, scope: mine.scope, start: block.start, end: block.end, summary }),
      });
      if (!res.ok) {
        flash(`Compress failed: ${await readError(res)}`);
        return;
      }
      const body = await res.json();
      if (ctxRef.current !== mine) return;
      resetZoom();
      setPending(body.next_pending ?? null);
      await load();
      flash(`Summary saved for [${block.start}..${block.end})`);
    } finally {
      setBusy(null);
    }
  }

  async function toggleZoom(span: EpisodeSpan) {
    const key = spanKey(span);
    if (open.has(key)) {
      setOpen((prev) => {
        const next = new Set(prev);
        next.delete(key);
        return next;
      });
      return;
    }
    if (children[key]) {
      setOpen((prev) => new Set(prev).add(key));
      return;
    }
    const gen = zoomGenRef.current;
    setZoomBusy((prev) => new Set(prev).add(key));
    try {
      // Always the vault the timeline on screen came from, never the raw selection (which may be empty).
      const qs = new URLSearchParams({ scope, start: String(span.start), end: String(span.end) });
      if (activeVault) qs.set("vault", activeVault);
      const res = await fetch(`/api/v1/episodes/zoom?${qs.toString()}`);
      if (zoomGenRef.current !== gen) return;
      if (!res.ok) {
        const msg = await readError(res);
        if (zoomGenRef.current === gen) flash(`Zoom failed: ${msg}`);
        return;
      }
      const body = await res.json();
      if (zoomGenRef.current !== gen) return;
      setChildren((prev) => ({ ...prev, [key]: body.spans ?? [] }));
      setOpen((prev) => new Set(prev).add(key));
    } finally {
      if (zoomGenRef.current === gen) {
        setZoomBusy((prev) => {
          const next = new Set(prev);
          next.delete(key);
          return next;
        });
      }
    }
  }

  async function forget(span: EpisodeSpan) {
    const mine = ctx;
    setBusy("forget");
    try {
      const res = await fetch("/api/v1/episodes/forget", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ vault: activeVault, scope: mine.scope, start: span.start, end: span.end }),
      });
      if (!res.ok) {
        flash(`Forget failed: ${await readError(res)}`);
        return;
      }
      const body = await res.json();
      if (ctxRef.current !== mine) return;
      resetZoom();
      setPending(body.next_pending ?? null);
      await load();
      flash(
        spanSize(span) === 1
          ? `Episode #${span.start} forgotten`
          : `Summary #${span.start}..${span.end - 1} forgotten`,
      );
    } finally {
      setBusy(null);
    }
  }

  const cleanText = normalizeText(text);
  const textBytes = byteLength(cleanText);
  const textOver = textBytes > MAX_BYTES;
  const normalizedNewScope = newScope.trim().toLowerCase();
  const newScopeValid = SCOPE_RE.test(normalizedNewScope);
  const rows = React.useMemo(
    () => flattenRows(data?.spans ?? [], 0, children, open),
    [data?.spans, children, open],
  );

  return (
    <main className="flex min-h-0 min-w-0 flex-1 flex-col bg-background">
      <div className="flex shrink-0 flex-wrap items-center justify-between gap-2 border-b border-border bg-[#0c0c0e] px-5 py-2.5 md:px-7">
        <div className="flex min-w-0 items-center gap-2">
          <ClockCountdown size={16} className="shrink-0 text-muted-foreground" />
          <span className="text-[13px] font-medium text-foreground">Episodes</span>
          {data && (
            <span className="truncate text-xs text-muted-foreground tabular-nums">
              {data.total} in {data.scope}
              {pendingCount > 0 ? ` · ${pendingCount} pending` : ""}
            </span>
          )}
        </div>

        <div className="flex flex-wrap items-center gap-2">
          {vaultOptions.length > 1 && (
            <Select
              value={activeVault}
              aria-label="Vault"
              onChange={(e) => applyCtx({ ...ctx, vault: e.target.value })}
              className="h-8 w-auto"
            >
              {vaultOptions.map((name) => (
                <option key={name} value={name}>
                  {name}
                </option>
              ))}
            </Select>
          )}

          <Select
            value={scope}
            aria-label="Scope"
            onChange={(e) => applyCtx({ ...ctx, scope: e.target.value })}
            className="h-8 w-auto"
          >
            {scopeOptions.map((name) => (
              <option key={name} value={name}>
                {name}
              </option>
            ))}
          </Select>

          <form onSubmit={applyNewScope} className="flex items-center gap-1.5">
            <Input
              value={newScope}
              onChange={(e) => setNewScope(e.target.value)}
              placeholder="new scope"
              aria-label="New scope"
              aria-invalid={newScope !== "" && !newScopeValid}
              title="Lowercase letters, digits, - and _ (max 64 characters)"
              className="h-8 w-[120px]"
            />
            <Button type="submit" variant="outline" size="sm" disabled={!newScopeValid}>
              Use
            </Button>
          </form>

          <div
            role="group"
            aria-label="Timeline budget"
            className="inline-flex rounded-md border border-border bg-background p-0.5"
          >
            {BUDGETS.map((b) => (
              <Button
                key={b}
                variant="ghost"
                size="sm"
                aria-pressed={budget === b}
                onClick={() => {
                  if (b !== budget) applyCtx({ ...ctx, budget: b });
                }}
                className={cn(
                  "h-6 rounded-[4px] px-2 text-xs tabular-nums",
                  budget === b && "bg-[#1d1d22] text-foreground hover:bg-[#1d1d22]",
                )}
              >
                {b}
              </Button>
            ))}
          </div>

          <Button
            variant="ghost"
            size="icon"
            aria-label="Refresh timeline"
            disabled={loading}
            onClick={() => void refresh()}
          >
            <ArrowsClockwise size={15} className={cn(loading && "animate-spin")} />
          </Button>
        </div>
      </div>

      <div className="flex-1 overflow-y-auto px-5 py-6 md:px-10">
        <div className="mx-auto max-w-[820px] space-y-5">
          {error && (
            <div className="rounded-md border border-red-500/25 bg-red-500/10 px-3 py-2 text-xs text-red-300">
              {error}
            </div>
          )}

          {newScope !== "" && !newScopeValid && (
            <p className="-mt-3 text-[11px] text-muted-foreground">
              Scope: lowercase letters, digits, - and _ (max 64 characters).
            </p>
          )}

          {/* Quick add: one line, 280 bytes */}
          <form onSubmit={addEpisode} className="flex items-center gap-2">
            <Input
              value={text}
              onChange={(e) => setText(e.target.value)}
              placeholder="Add an episode..."
              aria-label="Episode text"
              disabled={!writable}
            />
            <span
              className={cn("shrink-0 text-[11px] tabular-nums", textOver ? "text-red-400" : "text-muted-foreground")}
            >
              {textBytes}/{MAX_BYTES}
            </span>
            <Button type="submit" size="sm" disabled={!writable || busy !== null || !cleanText || textOver}>
              <Plus size={13} />
              Add
            </Button>
          </form>
          {!writable && (
            <p className="-mt-3 text-[11px] text-muted-foreground">
              This vault does not allow direct writes: episodes are read-only here.
            </p>
          )}

          {pending && (
            <PendingBanner
              key={`${scope}:${pending.start}-${pending.end}`}
              block={pending}
              writable={writable}
              busy={busy !== null}
              onCompress={(summary) => void compress(pending, summary)}
            />
          )}

          {/* Logarithmic timeline: old episodes collapse into large blocks, recent ones stay raw */}
          {rows.length === 0 ? (
            <div className="rounded-md border border-border bg-[#0d0d10] px-4 py-10 text-center">
              <ClockCountdown size={22} className="mx-auto text-muted-foreground" />
              <p className="mt-2 text-[13px] text-foreground">No episodes in this scope yet</p>
              <p className="mt-1 text-xs text-muted-foreground">
                {loading
                  ? "Loading timeline..."
                  : "Add the first one above: one line, 280 bytes at most."}
              </p>
            </div>
          ) : (
            <div className="divide-y divide-border/60 overflow-hidden rounded-md border border-border bg-[#0d0d10]">
              {rows.map(({ span, depth }) => {
                const size = spanSize(span);
                const isLeaf = size <= 1;
                const key = spanKey(span);
                const expanded = open.has(key);
                const body = span.summary || span.text || "";
                const dimmed = Boolean(span.forgotten);
                // Forgetting is a no-op on an already forgotten span and on a block with no summary yet.
                const forgettable = !span.forgotten && (isLeaf || !span.pending);
                const main = (
                  <div className="min-w-0 flex-1">
                    <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-[11px] text-muted-foreground">
                      <span className="tabular-nums text-zinc-300">{rangeLabel(span)}</span>
                      {span.date && (
                        <span className="tabular-nums">{isLeaf ? span.date : `from ${span.date}`}</span>
                      )}
                      {!isLeaf && <span>{span.mode === "merge" ? "merge" : "raw"}</span>}
                      {span.pending && <Badge variant="warn">pending</Badge>}
                      {span.forgotten && <Badge variant="neutral">forgotten</Badge>}
                    </div>
                    <p
                      className={cn(
                        "mt-1 break-words text-[13px] leading-relaxed text-zinc-300",
                        (span.pending || dimmed) && "text-muted-foreground",
                      )}
                    >
                      {body}
                    </p>
                  </div>
                );
                const caret = isLeaf ? (
                  <span aria-hidden="true" className="mt-0.5 h-3.5 w-3.5 shrink-0" />
                ) : expanded ? (
                  <CaretDown size={13} className="mt-0.5 shrink-0 text-muted-foreground" />
                ) : (
                  <CaretRight size={13} className="mt-0.5 shrink-0 text-muted-foreground" />
                );
                return (
                  <div
                    key={key}
                    style={{ paddingLeft: 12 + depth * 18 }}
                    className={cn(
                      "flex items-start gap-2 py-2.5 pr-3 hover:bg-[#111114]",
                      dimmed && "opacity-55",
                    )}
                  >
                    {isLeaf ? (
                      <div className="flex min-w-0 flex-1 items-start gap-2">
                        {caret}
                        {main}
                      </div>
                    ) : (
                      <button
                        type="button"
                        aria-expanded={expanded}
                        aria-label={`${expanded ? "Collapse" : "Zoom"} ${rangeLabel(span)}`}
                        disabled={zoomBusy.has(key)}
                        onClick={() => void toggleZoom(span)}
                        className="flex min-w-0 flex-1 items-start gap-2 text-left"
                      >
                        {caret}
                        {main}
                      </button>
                    )}

                    {forgettable && (
                      <div className="flex shrink-0 items-center gap-1">
                        {confirmForget === key ? (
                          <>
                            <Button
                              variant="destructive"
                              size="sm"
                              disabled={busy !== null}
                              onClick={() => void forget(span)}
                            >
                              Forget
                            </Button>
                            <Button variant="ghost" size="sm" onClick={() => setConfirmForget(null)}>
                              Cancel
                            </Button>
                          </>
                        ) : (
                          <Button
                            variant="ghost"
                            size="sm"
                            disabled={!writable || busy !== null}
                            title={isLeaf ? "Forget this episode" : "Forget this summary"}
                            onClick={() => setConfirmForget(key)}
                          >
                            Forget
                          </Button>
                        )}
                      </div>
                    )}
                  </div>
                );
              })}
            </div>
          )}
        </div>
      </div>
    </main>
  );
}
