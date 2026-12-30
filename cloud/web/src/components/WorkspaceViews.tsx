import * as React from "react";
import { toast } from "sonner";
import {
  CaretDown,
  CircleNotch,
} from "@phosphor-icons/react";
import {
  api,
  errorMessage,
  type CuratorActiveJob,
  type CuratorRun,
  type HistoryEntry,
} from "@/lib/api";
import { formatDateTime } from "@/lib/format";
import { useWorkspace } from "@/lib/workspace";
import { ConnectWizard } from "@/components/ConnectWizard";
import type { ConnectTool } from "@/lib/connect-guides";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import type { PortalNote } from "@/lib/portal-types";
import { cn } from "@/lib/utils";

function PageHeader({ title, children }: { title: string; children?: React.ReactNode }) {
  return (
    <header className="flex flex-wrap items-end justify-between gap-4">
      <h1 className="text-[2.5rem] leading-[1.08] font-medium tracking-[-0.032em] text-foreground md:text-[3.25rem]">
        {title}
      </h1>
      {children}
    </header>
  );
}

export { GraphView } from "@/components/GraphView";

/* ---------------------------------------------------------------- Curator */

const POLL_MS = 2500;

const isRunBusy = (run: CuratorRun) => run.status === "running" || run.status === "queued";

function runStatus(run: CuratorRun): "running" | "completed" | "failed" | "reverted" {
  if (run.reverted_by_sha || run.status === "reverted") return "reverted";
  if (run.status === "failed") return "failed";
  if (isRunBusy(run)) return "running";
  return "completed";
}

const STATUS_LABEL = { running: "Running", completed: "Completed", failed: "Failed", reverted: "Reverted" } as const;

/**
 * Extracts per-run metrics from stored counters + summary text.
 * While running, counters are still zero so we omit misleading 0s.
 */
function runMetrics(run: CuratorRun): Array<[string, number | null]> {
  if (isRunBusy(run)) return [];
  const summary = run.summary_md ?? "";
  const pick = (re: RegExp) => {
    const hit = re.exec(summary);
    return hit ? Number(hit[1]) : null;
  };
  const proposals = Math.max(run.proposals_opened ?? 0, pick(/(\d+)\s+proposals?\s+created/i) ?? 0);
  return [
    ["Indexed", pick(/indexed\s+(\d+)/i) ?? run.notes_touched],
    ["Proposals", proposals],
    ["Stale", pick(/(\d+)\s+stale\b/i)],
    ["Oversize", pick(/(\d+)\s+oversize/i)],
  ];
}

/** Summary text as readable lines: bullet runs become lists, everything else stays a paragraph. */
function SummaryLines({ text }: { text: string }) {
  const blocks = React.useMemo(() => {
    const out: Array<{ type: "p"; text: string } | { type: "ul"; items: string[] }> = [];
    for (const raw of text.split("\n")) {
      const line = raw.trim();
      if (!line) continue;
      const bullet = /^[-*]\s+(.*)$/.exec(line);
      const last = out[out.length - 1];
      if (bullet) {
        if (last?.type === "ul") last.items.push(bullet[1]);
        else out.push({ type: "ul", items: [bullet[1]] });
      } else {
        out.push({ type: "p", text: line.replace(/^#+\s*/, "") });
      }
    }
    return out;
  }, [text]);

  return (
    <div className="flex flex-col gap-1.5 text-[0.8125rem] leading-relaxed text-muted-foreground">
      {blocks.map((b) =>
        b.type === "p" ? (
          <p key={b.text}>{b.text}</p>
        ) : (
          <ul key={b.items[0]} className="list-disc space-y-1 pl-4">
            {b.items.map((item) => (
              <li key={item}>{item}</li>
            ))}
          </ul>
        ),
      )}
    </div>
  );
}

/** One run: status, counts and, once expanded, the files it touched, its summary and the revert action. */
function CuratorRunRow({
  run,
  open,
  onToggle,
  canRevert,
  reverting,
  onRevert,
  notePaths,
  onOpenNote,
}: {
  run: CuratorRun;
  open: boolean;
  onToggle: () => void;
  canRevert: boolean;
  reverting: boolean;
  onRevert: () => void;
  notePaths: Set<string>;
  onOpenNote: (path: string) => void;
}) {
  const status = runStatus(run);
  const panelId = `curator-run-${run.id}`;
  const metrics = runMetrics(run).filter((m): m is [string, number] => m[1] !== null);
  const files = run.files_touched ?? [];

  return (
    <li>
      <button
        type="button"
        aria-expanded={open}
        aria-controls={panelId}
        onClick={onToggle}
        className="flex w-full items-start gap-3 px-4 py-3.5 text-left transition-colors hover:bg-hover"
      >
        <span className="flex min-w-0 flex-1 flex-col gap-1">
          <span className="flex flex-wrap items-baseline gap-x-2">
            <span className="text-[0.875rem] text-foreground tabular-nums">
              {formatDateTime(run.started_at || run.created_at)}
            </span>
            <span
              className={cn(
                "inline-flex items-center gap-1.5 text-xs",
                status === "failed"
                  ? "text-destructive"
                  : status === "reverted"
                    ? "text-faint"
                    : "text-muted-foreground",
              )}
            >
              {status === "running" && <CircleNotch aria-hidden="true" className="size-4 animate-spin" />}
              {STATUS_LABEL[status]}
            </span>
          </span>
          {metrics.length > 0 && (
            <span className="flex flex-wrap gap-x-4 gap-y-1 text-[0.8125rem] tabular-nums">
              {metrics.map(([label, value]) => (
                <span key={label} className="flex gap-1.5">
                  <span className="text-faint">{label}</span>
                  <span className="text-foreground">{value}</span>
                </span>
              ))}
            </span>
          )}
        </span>
        <CaretDown
          aria-hidden="true"
          className={cn(
            "mt-0.5 size-4 shrink-0 text-faint transition-transform duration-150 motion-reduce:transition-none",
            open && "rotate-180",
          )}
        />
      </button>
      {open && (
        <div id={panelId} className="flex flex-col gap-4 px-4 pt-1 pb-4">
          {files.length > 0 && (
            <div className="flex flex-col gap-1">
              <h3 className="text-xs text-faint">Files touched</h3>
              <ul className="scroll-thin flex max-h-64 flex-col overflow-y-auto">
                {files.map((file) =>
                  notePaths.has(file) ? (
                    <li key={file}>
                      <button
                        type="button"
                        onClick={() => onOpenNote(file)}
                        className="flex h-7 w-full items-center rounded-md px-2 text-left text-[0.8125rem] text-foreground/85 transition-colors hover:bg-hover hover:text-foreground"
                      >
                        <span className="truncate">{file}</span>
                      </button>
                    </li>
                  ) : (
                    <li key={file} className="flex h-7 items-center px-2 text-[0.8125rem] text-faint">
                      <span className="truncate">{file}</span>
                    </li>
                  ),
                )}
              </ul>
            </div>
          )}
          {run.summary_md && <SummaryLines text={run.summary_md} />}
          {run.error_message && (
            <p className="text-[0.8125rem] leading-relaxed text-destructive">{run.error_message}</p>
          )}
          {canRevert && (
            <div>
              <Button
                variant="outline"
                size="sm"
                onClick={onRevert}
                disabled={reverting}
                className="h-8 rounded-md px-3 text-xs"
              >
                Revert run
              </Button>
            </div>
          )}
        </div>
      )}
    </li>
  );
}

export function CuratorView({
  notes,
  onOpenNote,
}: {
  notes: PortalNote[];
  onOpenNote: (path: string) => void;
}) {
  const { readOnly, reloadNotes } = useWorkspace();
  const [runs, setRuns] = React.useState<CuratorRun[] | null>(null);
  const [activeJob, setActiveJob] = React.useState<CuratorActiveJob | null>(null);
  const [failed, setFailed] = React.useState(false);
  const [queued, setQueued] = React.useState(false);
  const [queueing, setQueueing] = React.useState(false);
  const [openIds, setOpenIds] = React.useState<Set<string>>(() => new Set());
  const [confirmRevert, setConfirmRevert] = React.useState(false);
  const [reverting, setReverting] = React.useState(false);
  const [history, setHistory] = React.useState<HistoryEntry[] | null>(null);
  const [undoTarget, setUndoTarget] = React.useState<HistoryEntry | null>(null);
  const [undoing, setUndoing] = React.useState(false);
  const baselineRunId = React.useRef<string | null>(null);
  const sawActive = React.useRef(false);
  const requestedAt = React.useRef(0);

  const load = React.useCallback(async () => {
    try {
      const res = await api.curatorRuns(20);
      setRuns(res.runs ?? []);
      setActiveJob(res.active_job ?? null);
      setFailed(false);
      return res;
    } catch {
      setFailed(true);
      return null;
    }
  }, []);

  const reloadHistory = React.useCallback(async () => {
    try {
      const commits = await api.history(30);
      setHistory(commits.commits ?? []);
    } catch {
      setHistory((prev) => prev ?? []);
    }
  }, []);

  React.useEffect(() => {
    let cancelled = false;
    void (async () => {
      const res = await load();
      if (cancelled || !res) return;
      await reloadHistory();
    })();
    return () => {
      cancelled = true;
    };
  }, [load, reloadHistory]);

  const ordered = React.useMemo(
    () =>
      (runs ?? []).slice().sort((a, b) => {
        const at = Date.parse(a.started_at || a.created_at) || 0;
        const bt = Date.parse(b.started_at || b.created_at) || 0;
        return bt - at;
      }),
    [runs],
  );
  const busy = queued || activeJob !== null || ordered.some(isRunBusy);
  const latestRevertable = ordered.find((r) => runStatus(r) === "completed" && Boolean(r.commit_sha));
  const pending = notes.filter((n) => n.proposal);
  const notePaths = React.useMemo(() => new Set(notes.map((n) => n.path)), [notes]);

  // Live polling: every 2.5s while a run is queued or running, then refresh notes + change history.
  React.useEffect(() => {
    if (!busy) return;
    let cancelled = false;
    let finished = false;
    const tick = async () => {
      const res = await load();
      if (cancelled || !res || finished) return;
      const list = res.runs ?? [];
      if (res.active_job || list.some(isRunBusy)) {
        sawActive.current = true;
        return;
      }
      if (requestedAt.current) {
        const newestId = list[0]?.id ?? null;
        const newRunAppeared = newestId !== null && newestId !== baselineRunId.current;
        const elapsed = Date.now() - requestedAt.current;
        // Stop immediately when a new run ID arrived or an observed active job cleared;
        // otherwise keep a short grace window (10s) for fast worker pickup without hanging on clock skew.
        if (!newRunAppeared && !sawActive.current && elapsed < 10_000) return;
        requestedAt.current = 0;
        sawActive.current = false;
        setQueued(false);
      }
      finished = true;
      const newest = list[0];
      if (newest) setOpenIds((prev) => new Set(prev).add(newest.id));
      void reloadNotes();
      void reloadHistory();
    };
    const id = window.setInterval(() => void tick(), POLL_MS);
    return () => {
      cancelled = true;
      window.clearInterval(id);
    };
  }, [busy, load, reloadNotes, reloadHistory]);

  async function runNow() {
    setQueueing(true);
    try {
      baselineRunId.current = ordered[0]?.id ?? null;
      sawActive.current = false;
      const res = await api.curatorRun();
      toast.success(res.status === "already_queued" ? "Curator already queued" : "Curator run queued");
      requestedAt.current = Date.now();
      setQueued(true);
      const next = await load();
      if (next?.active_job || (next?.runs ?? []).some(isRunBusy)) {
        sawActive.current = true;
      }
    } catch (err) {
      toast.error(errorMessage(err));
    } finally {
      setQueueing(false);
    }
  }

  async function undoCommit(entry: HistoryEntry) {
    setUndoing(true);
    try {
      await api.undo(entry.sha);
      toast.success("Change undone");
      setUndoTarget(null);
      await Promise.all([load(), reloadNotes(), reloadHistory()]);
    } catch (err) {
      toast.error(errorMessage(err));
    } finally {
      setUndoing(false);
    }
  }

  async function revertLatest() {
    setReverting(true);
    try {
      await api.curatorRevert();
      toast.success("Curator run reverted");
      setConfirmRevert(false);
      await Promise.all([load(), reloadNotes(), reloadHistory()]);
    } catch (err) {
      toast.error(errorMessage(err));
    } finally {
      setReverting(false);
    }
  }

  function toggleRun(id: string) {
    setOpenIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  }

  const runButton = (
    <Button
      onClick={() => void runNow()}
      disabled={busy || queueing || readOnly}
      className="h-9 rounded-md px-4 text-[0.8125rem]"
    >
      Run curator now
    </Button>
  );

  return (
    <div className="mx-auto flex w-full max-w-[760px] flex-col gap-12 px-6 pt-24 pb-24 md:px-12 md:pt-28">
      <PageHeader title="Curator">{runButton}</PageHeader>

      {busy && (
        <div
          role="status"
          aria-live="polite"
          className="flex items-center gap-2.5 rounded-2xl border border-border bg-surface px-3.5 py-3 text-[0.8125rem] text-muted-foreground"
        >
          <CircleNotch className="size-[18px] shrink-0 animate-spin" />
          <span>{activeJob?.status === "queued" ? "Curator run queued" : "Curator run in progress"}</span>
        </div>
      )}

      {pending.length > 0 && (
        <section aria-labelledby="cur-pending" className="flex flex-col gap-3">
          <h2 id="cur-pending" className="text-[0.9375rem] font-medium text-foreground">
            Waiting for review
            <span className="ml-2 text-muted-foreground tabular-nums">{pending.length}</span>
          </h2>
          <ul className="glass flex flex-col divide-y divide-border overflow-hidden rounded-[20px]">
            {pending.map((n) => (
              <li key={n.path} className="flex items-center gap-3 px-4 py-3.5">
                <div className="min-w-0 flex-1">
                  <p className="truncate text-[0.875rem] text-foreground">{n.title}</p>
                </div>
                <Button
                  variant="ghost"
                  onClick={() => onOpenNote(n.path)}
                  className="h-8 rounded-md px-3 text-[0.8125rem] hover:bg-hover dark:hover:bg-hover"
                >
                  Review
                </Button>
              </li>
            ))}
          </ul>
        </section>
      )}

      <section aria-labelledby="cur-runs" className="flex flex-col gap-3">
        <h2 id="cur-runs" className="text-[0.9375rem] font-medium text-foreground">
          Runs
        </h2>
        {runs === null && !failed && (
          <div className="space-y-2" aria-busy="true">
            <Skeleton className="h-16 rounded-lg bg-secondary" />
            <Skeleton className="h-16 rounded-lg bg-secondary" />
          </div>
        )}
        {failed && <p className="text-sm text-muted-foreground">Couldn't load curator history.</p>}
        {runs && runs.length === 0 && (
          <p className="text-[0.875rem] text-muted-foreground">No curator runs yet.</p>
        )}
        {ordered.length > 0 && (
          <ol className="glass flex flex-col divide-y divide-border overflow-hidden rounded-[20px]">
            {ordered.map((run) => (
              <CuratorRunRow
                key={run.id}
                run={run}
                open={openIds.has(run.id)}
                onToggle={() => toggleRun(run.id)}
                canRevert={!readOnly && latestRevertable?.id === run.id}
                reverting={reverting}
                onRevert={() => setConfirmRevert(true)}
                notePaths={notePaths}
                onOpenNote={onOpenNote}
              />
            ))}
          </ol>
        )}
      </section>

      <section aria-labelledby="cur-history" className="flex flex-col gap-3">
        <h2 id="cur-history" className="text-[0.9375rem] font-medium text-foreground">
          Change history
        </h2>
        {history === null && (
          <div className="space-y-2" aria-busy="true">
            <Skeleton className="h-12 rounded-lg bg-secondary" />
          </div>
        )}
        {history && history.length === 0 && (
          <p className="text-[0.875rem] text-muted-foreground">
            Changes made by Orbit Atlas (curator runs, remembered notes, imports, paste-in) show up here, each one undoable.
          </p>
        )}
        {history && history.length > 0 && (
          <ol className="flex flex-col">
            {history.map((h, i) => (
              <li
                key={h.sha}
                className={cn(
                  "grid grid-cols-[1fr_auto] items-center gap-x-4 gap-y-1 border-border py-3 sm:grid-cols-[150px_1fr_auto]",
                  i > 0 && "border-t",
                )}
              >
                <div className="col-span-2 sm:col-span-1">
                  <p className="text-[0.8125rem] text-foreground tabular-nums">{formatDateTime(h.date)}</p>
                  <p className="mt-0.5 font-mono text-[0.6875rem] text-faint">
                    {h.kind} · {h.short}
                  </p>
                </div>
                <p
                  className={cn(
                    "min-w-0 truncate text-[0.8125rem]",
                    h.reverted ? "text-faint line-through" : "text-muted-foreground",
                  )}
                  title={h.subject}
                >
                  {h.subject}
                </p>
                {h.reverted ? (
                  <span className="text-xs text-faint">Undone</span>
                ) : (
                  <Button
                    variant="ghost"
                    size="sm"
                    disabled={readOnly || undoing}
                    onClick={() => setUndoTarget(h)}
                    className="h-7 rounded-md px-2 text-xs font-normal text-muted-foreground hover:text-foreground"
                  >
                    Undo
                  </Button>
                )}
              </li>
            ))}
          </ol>
        )}
      </section>

      <AlertDialog open={undoTarget !== null} onOpenChange={(o) => !undoing && !o && setUndoTarget(null)}>
        <AlertDialogContent className="sm:max-w-md">
          <AlertDialogHeader>
            <AlertDialogTitle className="font-medium">Undo this change?</AlertDialogTitle>
            <AlertDialogDescription className="break-words">
              {undoTarget?.subject}. Your own later edits stay untouched; if they overlap, nothing is changed.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={undoing}>Cancel</AlertDialogCancel>
            <AlertDialogAction
              disabled={undoing}
              onClick={(e) => {
                e.preventDefault();
                if (undoTarget) void undoCommit(undoTarget);
              }}
            >
              {undoing ? "Undoing…" : "Undo change"}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>

      <AlertDialog open={confirmRevert} onOpenChange={(o) => !reverting && setConfirmRevert(o)}>
        <AlertDialogContent className="sm:max-w-md">
          <AlertDialogHeader>
            <AlertDialogTitle className="font-medium">Revert this run?</AlertDialogTitle>
            <AlertDialogDescription>
              Reverts the notes modified by this curator run. Your own later edits stay untouched.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={reverting}>Cancel</AlertDialogCancel>
            <AlertDialogAction
              disabled={reverting}
              onClick={(e) => {
                e.preventDefault();
                void revertLatest();
              }}
            >
              {reverting ? "Reverting…" : "Revert run"}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}

/* ---------------------------------------------------------------- Connect */

export function ConnectView({
  notes,
  onOpenOnboarding,
}: {
  notes: PortalNote[];
  onOpenOnboarding?: () => void;
}) {
  const { me, refreshMe } = useWorkspace();
  const endpoint = me.mcp_url || `${window.location.origin}/mcp`;
  const inContext = notes.filter((n) => n.inAiContext).length;
  const [tool, setTool] = React.useState<ConnectTool>("claude");
  const connected = Boolean(
    me.tenant.trial_ends_at || me.tenant.trial_started_at || (me.tenant.plan && me.tenant.plan !== "trial"),
  );

  return (
    <div className="mx-auto flex w-full max-w-[760px] flex-col gap-12 px-6 pt-24 pb-24 md:px-12 md:pt-28">
      <PageHeader title="Connect">
        <div className="flex items-center gap-3">
          <p className="text-[0.8125rem] text-muted-foreground tabular-nums">
            {inContext} of {notes.length} notes shared
          </p>
          {onOpenOnboarding && (
            <Button variant="outline" onClick={onOpenOnboarding} className="h-9 rounded-md px-3.5 text-[0.8125rem]">
              Setup guide
            </Button>
          )}
        </div>
      </PageHeader>

      <ConnectWizard
        key={tool}
        tool={tool}
        onToolChange={setTool}
        mcpUrl={endpoint}
        connected={connected}
        onCheck={refreshMe}
      />
    </div>
  );
}
