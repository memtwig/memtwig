import * as React from "react";
import { toast } from "sonner";
import { ArrowsClockwise, CaretDown, CaretRight, ClockCountdown } from "@phosphor-icons/react";
import { api, type EpisodePendingBlock, type EpisodeSpan, type EpisodesTimeline } from "@/lib/api";
import {
  EPISODE_BUDGETS,
  episodeByteLength,
  episodeError,
  episodeRangeLabel,
  flattenTimeline,
  isForgetable,
  isValidScope,
  MAX_EPISODE_BYTES,
  normalizeEpisodeText,
  normalizeScope,
  spanKey,
  spanSize,
} from "@/lib/episodes";
import { formatDay } from "@/lib/format";
import { cn } from "@/lib/utils";
import { useWorkspace } from "@/lib/workspace";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";

const FIELD =
  "hairline-field h-9 rounded-lg border-0 bg-surface text-[0.875rem] shadow-none placeholder:text-faint focus-visible:bg-background dark:bg-white/[0.035] dark:focus-visible:bg-white/[0.06]";

/** Everything the timeline is keyed by. A new object means a new tiling. */
type TimelineCtx = { scope: string; budget: number };

/** The block the server says is ready: its inputs and a one-line summary field. */
function PendingPanel({
  block,
  readOnly,
  busy,
  onCompress,
}: {
  block: EpisodePendingBlock;
  readOnly: boolean;
  busy: boolean;
  onCompress: (summary: string) => void;
}) {
  const [summary, setSummary] = React.useState("");
  const [inputsOpen, setInputsOpen] = React.useState(false);
  const clean = normalizeEpisodeText(summary);
  const bytes = episodeByteLength(clean);
  const over = bytes > MAX_EPISODE_BYTES;
  const inputs = block.inputs ?? [];

  return (
    <div className="glass flex flex-col gap-3 rounded-[20px] px-4 py-4">
      <div className="flex flex-wrap items-center justify-between gap-2 text-[0.8125rem]">
        <span className="flex flex-wrap items-baseline gap-x-2">
          <span className="text-foreground tabular-nums">
            [{block.start}..{block.end})
          </span>
          <span className="text-muted-foreground">
            {block.mode} · {inputs.length} {inputs.length === 1 ? "input" : "inputs"}
          </span>
        </span>
        <Button
          variant="ghost"
          size="sm"
          onClick={() => setInputsOpen((v) => !v)}
          className="h-7 rounded-md px-2 text-xs font-normal text-muted-foreground hover:bg-hover hover:text-foreground dark:hover:bg-hover"
        >
          {inputsOpen ? "Hide inputs" : "Show inputs"}
        </Button>
      </div>

      {inputsOpen && (
        <ul className="flex flex-col gap-1.5 border-l border-border pl-3 text-[0.8125rem] leading-relaxed text-muted-foreground">
          {inputs.length === 0 ? (
            <li className="text-faint">No inputs available.</li>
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
        className="flex items-center gap-2"
      >
        <Input
          value={summary}
          onChange={(e) => setSummary(e.target.value)}
          placeholder="One-line summary"
          aria-label="Summary"
          disabled={readOnly || busy}
          className={cn(FIELD, "min-w-0 flex-1")}
        />
        <span className={cn("shrink-0 text-xs tabular-nums", over ? "text-destructive" : "text-faint")}>
          {bytes}/{MAX_EPISODE_BYTES}
        </span>
        <Button
          type="submit"
          disabled={readOnly || busy || !clean || over}
          className="h-9 rounded-md px-4 text-[0.8125rem]"
        >
          Save
        </Button>
      </form>
    </div>
  );
}

/** One timeline block: a leaf, or a dyadic node that zooms into its two halves. */
function EpisodeRow({
  span,
  depth,
  expanded,
  zoomBusy,
  readOnly,
  busy,
  confirm,
  onToggle,
  onAskForget,
  onCancelForget,
  onForget,
}: {
  span: EpisodeSpan;
  depth: number;
  expanded: boolean;
  zoomBusy: boolean;
  readOnly: boolean;
  busy: boolean;
  confirm: boolean;
  onToggle: () => void;
  onAskForget: () => void;
  onCancelForget: () => void;
  onForget: () => void;
}) {
  const isLeaf = spanSize(span) <= 1;
  const forgettable = isForgetable(span);
  const body = span.summary || span.text || "";
  const caret = isLeaf ? (
    <span aria-hidden="true" className="mt-1 size-3.5 shrink-0" />
  ) : expanded ? (
    <CaretDown aria-hidden="true" className="mt-1 size-3.5 shrink-0 text-faint" />
  ) : (
    <CaretRight aria-hidden="true" className="mt-1 size-3.5 shrink-0 text-faint" />
  );
  const content = (
    <span className="flex min-w-0 flex-1 flex-col gap-1">
      <span className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5 text-xs text-muted-foreground">
        <span className="text-foreground tabular-nums">{episodeRangeLabel(span)}</span>
        {span.date && (
          <span className="tabular-nums">{isLeaf ? formatDay(span.date) : `from ${formatDay(span.date)}`}</span>
        )}
        {!isLeaf && <span>{span.mode === "merge" ? "merge" : "raw"}</span>}
        {span.pending && <span className="text-pending">Pending</span>}
        {span.forgotten && <span className="text-faint">Forgotten</span>}
      </span>
      <span
        className={cn(
          "break-words text-[0.875rem] leading-relaxed",
          span.pending || span.forgotten ? "text-muted-foreground" : "text-foreground/90",
        )}
      >
        {body}
      </span>
    </span>
  );

  return (
    <li
      style={{ paddingLeft: 16 + depth * 16 }}
      className={cn(
        "flex flex-col gap-2 px-4 py-3.5 sm:flex-row sm:items-start sm:gap-3",
        span.forgotten && "opacity-60",
      )}
    >
      {isLeaf ? (
        <div className="flex min-w-0 flex-1 items-start gap-2.5">
          {caret}
          {content}
        </div>
      ) : (
        <button
          type="button"
          aria-expanded={expanded}
          aria-label={`${expanded ? "Collapse" : "Zoom"} ${episodeRangeLabel(span)}`}
          disabled={zoomBusy}
          onClick={onToggle}
          className="flex min-w-0 flex-1 items-start gap-2.5 text-left"
        >
          {caret}
          {content}
        </button>
      )}

      {forgettable && (
        <div className="flex shrink-0 items-center gap-1 pl-6 sm:pl-0">
          {confirm ? (
            <>
              <Button
                variant="destructive"
                size="sm"
                disabled={busy}
                onClick={onForget}
                className="h-7 rounded-md px-2.5 text-xs"
              >
                Forget
              </Button>
              <Button
                variant="ghost"
                size="sm"
                onClick={onCancelForget}
                className="h-7 rounded-md px-2.5 text-xs font-normal text-muted-foreground hover:bg-hover hover:text-foreground dark:hover:bg-hover"
              >
                Cancel
              </Button>
            </>
          ) : (
            <Button
              variant="ghost"
              size="sm"
              disabled={readOnly || busy}
              onClick={onAskForget}
              className="h-7 rounded-md px-2.5 text-xs font-normal text-muted-foreground hover:bg-hover hover:text-foreground dark:hover:bg-hover"
            >
              Forget
            </Button>
          )}
        </div>
      )}
    </li>
  );
}

/**
 * Episodic memory: an append-only line per episode, tiled into a logarithmic timeline where old
 * episodes collapse into larger summaries and recent ones stay raw.
 */
export function EpisodesView() {
  const { readOnly } = useWorkspace();
  const [ctx, setCtx] = React.useState<TimelineCtx>({ scope: "default", budget: 20 });
  const { scope, budget } = ctx;
  const [newScope, setNewScope] = React.useState("");
  const [data, setData] = React.useState<EpisodesTimeline | null>(null);
  const [loading, setLoading] = React.useState(false);
  const [failed, setFailed] = React.useState(false);
  const [pending, setPending] = React.useState<EpisodePendingBlock | null>(null);
  const [pendingCount, setPendingCount] = React.useState(0);
  const [text, setText] = React.useState("");
  const [busy, setBusy] = React.useState(false);
  const [children, setChildren] = React.useState<Record<string, EpisodeSpan[]>>({});
  const [open, setOpen] = React.useState<Set<string>>(() => new Set());
  const [zoomBusy, setZoomBusy] = React.useState<Set<string>>(() => new Set());
  const [confirmForget, setConfirmForget] = React.useState<string | null>(null);

  // A response is applied only if the view still wants it:
  //  - ctxRef mirrors ctx synchronously, so a fetch bound to an older scope/budget is dropped;
  //  - loadSeqRef makes the newest timeline request win over one that is still in flight;
  //  - zoomGenRef is bumped by resetZoom(), so halves fetched for an older tiling are dropped.
  const ctxRef = React.useRef(ctx);
  const loadSeqRef = React.useRef(0);
  const zoomGenRef = React.useRef(0);

  const scopeOptions = React.useMemo(() => [...new Set([scope, ...(data?.scopes ?? [])])], [scope, data?.scopes]);

  const load = React.useCallback(async (): Promise<EpisodesTimeline | null> => {
    const seq = ++loadSeqRef.current;
    const stale = () => ctxRef.current !== ctx || loadSeqRef.current !== seq;
    setLoading(true);
    try {
      const res = await api.episodes(ctx.scope, ctx.budget);
      if (stale()) return null;
      setData(res);
      setPendingCount(res.pending_count ?? 0);
      setFailed(false);
      return res;
    } catch {
      if (!stale()) setFailed(true);
      return null;
    } finally {
      if (loadSeqRef.current === seq) setLoading(false);
    }
  }, [ctx]);

  const refresh = React.useCallback(async () => {
    const res = await load();
    if (res) setPending(res.next_pending ?? null);
  }, [load]);

  React.useEffect(() => {
    void refresh();
  }, [refresh]);

  /** The tiling changed (scope, budget, or a write): drop every expansion and every zoom in flight. */
  function resetZoom() {
    zoomGenRef.current += 1;
    setChildren({});
    setOpen(new Set());
    setZoomBusy(new Set());
    setConfirmForget(null);
  }

  /** Scope and budget changes re-tile the timeline: drop every expansion, then switch. */
  function applyCtx(next: TimelineCtx) {
    resetZoom();
    ctxRef.current = next;
    setCtx(next);
  }

  function applyNewScope(e: React.FormEvent) {
    e.preventDefault();
    const candidate = normalizeScope(newScope);
    if (!isValidScope(candidate)) {
      toast.error("Invalid scope: use a-z, 0-9, - and _ (max 64 characters)");
      return;
    }
    setNewScope("");
    if (candidate === scope) return;
    applyCtx({ ...ctx, scope: candidate });
  }

  async function addEpisode(e: React.FormEvent) {
    e.preventDefault();
    const clean = normalizeEpisodeText(text);
    if (!clean || episodeByteLength(clean) > MAX_EPISODE_BYTES) return;
    const mine = ctx;
    setBusy(true);
    try {
      const res = await api.episodeAdd({ scope: mine.scope, text: clean });
      setText("");
      // The view moved to another scope/budget meanwhile: its own load owns the state now.
      if (ctxRef.current !== mine) return;
      // Cover(T+1, budget) re-tiles the tree, so every expansion is stale.
      resetZoom();
      // The block this episode just closed is the one worth summarising now.
      setPending(res.pending_compression ?? res.next_pending ?? null);
      await load();
      toast.success(`Episode #${res.episode?.idx ?? res.total - 1} added`);
    } catch (err) {
      toast.error(episodeError(err));
    } finally {
      setBusy(false);
    }
  }

  async function compress(block: EpisodePendingBlock, summary: string) {
    const mine = ctx;
    setBusy(true);
    try {
      const res = await api.episodeCompress({ scope: mine.scope, start: block.start, end: block.end, summary });
      if (ctxRef.current !== mine) return;
      resetZoom();
      setPending(res.next_pending ?? null);
      await load();
      toast.success(`Summary saved for [${block.start}..${block.end})`);
    } catch (err) {
      toast.error(episodeError(err));
    } finally {
      setBusy(false);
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
      const res = await api.episodeZoom(scope, span.start, span.end);
      if (zoomGenRef.current !== gen) return;
      setChildren((prev) => ({ ...prev, [key]: res.spans ?? [] }));
      setOpen((prev) => new Set(prev).add(key));
    } catch (err) {
      if (zoomGenRef.current === gen) toast.error(episodeError(err));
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
    setBusy(true);
    try {
      await api.episodeForget({ scope: mine.scope, start: span.start, end: span.end });
      if (ctxRef.current !== mine) return;
      resetZoom();
      const res = await load();
      if (res) setPending(res.next_pending ?? null);
      toast(
        spanSize(span) === 1
          ? `Episode #${span.start} forgotten`
          : `Summary #${span.start}..${span.end - 1} forgotten`,
      );
    } catch (err) {
      toast.error(episodeError(err));
    } finally {
      setBusy(false);
    }
  }

  const cleanText = normalizeEpisodeText(text);
  const textBytes = episodeByteLength(cleanText);
  const textOver = textBytes > MAX_EPISODE_BYTES;
  const newScopeValid = isValidScope(newScope);
  const rows = React.useMemo(
    () => flattenTimeline(data?.spans ?? [], 0, children, open),
    [data?.spans, children, open],
  );
  const total = data?.total ?? 0;

  return (
    <div className="mx-auto flex w-full max-w-[760px] flex-col gap-10 px-6 pt-24 pb-24 md:px-12 md:pt-28">
      <header className="flex flex-wrap items-end justify-between gap-4">
        <h1 className="text-[2.5rem] leading-[1.08] font-medium tracking-[-0.032em] text-foreground md:text-[3.25rem]">
          Episodes
        </h1>
        <div className="flex items-center gap-3">
          <p className="text-[0.8125rem] text-muted-foreground tabular-nums">
            {total} {total === 1 ? "episode" : "episodes"} · {scope}
          </p>
          <Button
            variant="outline"
            onClick={() => void refresh()}
            disabled={loading}
            className="h-9 rounded-md px-3.5 text-[0.8125rem]"
          >
            <ArrowsClockwise className={cn("size-4", loading && "animate-spin")} />
            Refresh
          </Button>
        </div>
      </header>

      <section aria-label="Timeline controls" className="flex flex-wrap items-center gap-2">
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button variant="outline" className="h-9 rounded-md px-3 text-[0.8125rem] font-normal">
              <span className="text-muted-foreground">Scope</span>
              <span className="text-foreground">{scope}</span>
              <CaretDown className="size-3.5 text-faint" />
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="start" className="w-48">
            <DropdownMenuRadioGroup
              value={scope}
              onValueChange={(v) => {
                if (v !== scope) applyCtx({ ...ctx, scope: v });
              }}
            >
              {scopeOptions.map((name) => (
                <DropdownMenuRadioItem key={name} value={name}>
                  {name}
                </DropdownMenuRadioItem>
              ))}
            </DropdownMenuRadioGroup>
          </DropdownMenuContent>
        </DropdownMenu>

        <form onSubmit={applyNewScope} className="flex items-center gap-2">
          <Input
            value={newScope}
            onChange={(e) => setNewScope(e.target.value)}
            placeholder="New scope"
            aria-label="New scope"
            aria-invalid={newScope !== "" && !newScopeValid}
            title="Lowercase letters, digits, - and _ (max 64 characters)"
            className={cn(FIELD, "w-32 sm:w-36")}
          />
          <Button
            type="submit"
            variant="outline"
            disabled={!newScopeValid}
            className="h-9 rounded-md px-3.5 text-[0.8125rem]"
          >
            Use
          </Button>
        </form>

        <div
          role="group"
          aria-label="Timeline budget"
          className="inline-flex rounded-lg border border-border bg-surface p-0.5"
        >
          {EPISODE_BUDGETS.map((b) => (
            <Button
              key={b}
              type="button"
              variant="ghost"
              size="sm"
              aria-pressed={budget === b}
              onClick={() => {
                if (b !== budget) applyCtx({ ...ctx, budget: b });
              }}
              className={cn(
                "h-7 rounded-md px-2.5 text-xs tabular-nums text-muted-foreground hover:bg-hover hover:text-foreground dark:hover:bg-hover",
                budget === b && "bg-accent text-foreground",
              )}
            >
              {b}
            </Button>
          ))}
        </div>
      </section>

      <section aria-labelledby="ep-add" className="flex flex-col gap-3">
        <h2 id="ep-add" className="text-[0.9375rem] font-medium text-foreground">
          Add an episode
        </h2>
        <form onSubmit={addEpisode} className="flex items-center gap-2">
          <Input
            value={text}
            onChange={(e) => setText(e.target.value)}
            placeholder="What happened?"
            aria-label="Episode text"
            disabled={readOnly}
            className={cn(FIELD, "min-w-0 flex-1")}
          />
          <span className={cn("shrink-0 text-xs tabular-nums", textOver ? "text-destructive" : "text-faint")}>
            {textBytes}/{MAX_EPISODE_BYTES}
          </span>
          <Button
            type="submit"
            disabled={readOnly || busy || !cleanText || textOver}
            className="h-9 rounded-md px-4 text-[0.8125rem]"
          >
            Add
          </Button>
        </form>
        <p className="text-[0.8125rem] text-muted-foreground">
          {readOnly
            ? "Your workspace is read-only: episodes can be read, not added."
            : "One line, 280 bytes at most. Episodes are append-only: forgetting one keeps its slot."}
        </p>
      </section>

      {pending && (
        <section aria-labelledby="ep-pending" className="flex flex-col gap-3">
          <h2 id="ep-pending" className="text-[0.9375rem] font-medium text-foreground">
            Pending summaries
            <span className="ml-2 text-muted-foreground tabular-nums">{pendingCount}</span>
          </h2>
          <PendingPanel
            key={`${scope}:${pending.start}-${pending.end}`}
            block={pending}
            readOnly={readOnly}
            busy={busy}
            onCompress={(summary) => void compress(pending, summary)}
          />
        </section>
      )}

      <section aria-labelledby="ep-timeline" className="flex flex-col gap-3">
        <h2 id="ep-timeline" className="text-[0.9375rem] font-medium text-foreground">
          Timeline
        </h2>
        <p className="text-[0.8125rem] text-muted-foreground">
          Old episodes collapse into larger summaries, recent ones stay raw. Open a block to see its two halves.
        </p>

        {data === null && !failed && (
          <div className="space-y-2" aria-busy="true">
            <Skeleton className="h-16 rounded-lg bg-secondary" />
            <Skeleton className="h-16 rounded-lg bg-secondary" />
          </div>
        )}
        {failed && <p className="text-sm text-muted-foreground">Couldn't load episodes.</p>}
        {data && rows.length === 0 && (
          <div className="flex flex-col items-start gap-2">
            <ClockCountdown aria-hidden="true" className="size-5 text-faint" />
            <p className="text-[0.875rem] text-muted-foreground">No episodes in this scope yet.</p>
          </div>
        )}
        {rows.length > 0 && (
          <ol className="glass flex flex-col divide-y divide-border overflow-hidden rounded-[20px]">
            {rows.map(({ span, depth }) => {
              const key = spanKey(span);
              return (
                <EpisodeRow
                  key={key}
                  span={span}
                  depth={depth}
                  expanded={open.has(key)}
                  zoomBusy={zoomBusy.has(key)}
                  readOnly={readOnly}
                  busy={busy}
                  confirm={confirmForget === key}
                  onToggle={() => void toggleZoom(span)}
                  onAskForget={() => setConfirmForget(key)}
                  onCancelForget={() => setConfirmForget(null)}
                  onForget={() => void forget(span)}
                />
              );
            })}
          </ol>
        )}
      </section>
    </div>
  );
}
