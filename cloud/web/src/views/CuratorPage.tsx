import * as React from "react";
import { toast } from "sonner";
import { api, ApiError, errorMessage, type CuratorRun } from "@/lib/api";
import { useWorkspace } from "@/lib/workspace";
import { formatDateTime } from "@/lib/format";
import { Page, Dot } from "@/components/Page";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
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

type State = { status: "loading" } | { status: "error" } | { status: "ready"; runs: CuratorRun[] };

const POLL_MS = 1500;
const POLL_MAX = 14;

function undoable(runs: CuratorRun[]): CuratorRun | null {
  // The server reverts the latest completed run that has not been undone yet.
  return runs.find((r) => r.status === "completed" && r.commit_sha && !r.reverted_by_sha) ?? null;
}

export function CuratorPage() {
  const { readOnly, reloadNotes } = useWorkspace();
  const [state, setState] = React.useState<State>({ status: "loading" });
  const [busy, setBusy] = React.useState<"idle" | "run" | "undo">("idle");
  const [waiting, setWaiting] = React.useState(false);
  const [confirmUndo, setConfirmUndo] = React.useState(false);
  const alive = React.useRef(true);

  const load = React.useCallback(async () => {
    try {
      const res = await api.curatorRuns(20);
      if (alive.current) setState({ status: "ready", runs: res.runs ?? [] });
      return res.runs ?? [];
    } catch {
      if (alive.current) setState((s) => (s.status === "ready" ? s : { status: "error" }));
      return null;
    }
  }, []);

  React.useEffect(() => {
    alive.current = true;
    void load();
    return () => {
      alive.current = false;
    };
  }, [load]);

  const runs = state.status === "ready" ? state.runs : [];
  const target = undoable(runs);

  async function runNow() {
    setBusy("run");
    const before = new Set(runs.map((r) => `${r.id}:${r.status}`));
    try {
      const res = await api.curatorRun();
      toast.success(res.status === "already_queued" ? "A curator run is already queued" : "Curator run queued");
      setWaiting(true);
      // Poll until a new or changed run settles, then stop.
      for (let i = 0; i < POLL_MAX && alive.current; i++) {
        await new Promise((r) => setTimeout(r, POLL_MS));
        const next = await load();
        if (!next) continue;
        const changed = next.some((r) => !before.has(`${r.id}:${r.status}`));
        const settled = next.every((r) => r.status !== "running");
        if (changed && settled) {
          const fresh = next.find((r) => !before.has(`${r.id}:${r.status}`));
          if (fresh?.status === "failed") toast.error("The curator run failed");
          void reloadNotes();
          break;
        }
        if (i === POLL_MAX - 1) toast("No changes to curate since the last run");
      }
    } catch (err) {
      toast.error(err instanceof ApiError && err.code === "rate_limited" ? "You can start one run per minute. Try again shortly." : errorMessage(err));
    } finally {
      if (alive.current) {
        setWaiting(false);
        setBusy("idle");
      }
    }
  }

  async function undo() {
    setBusy("undo");
    try {
      await api.curatorRevert();
      toast.success("Curator run undone");
      setConfirmUndo(false);
      await load();
      void reloadNotes();
    } catch (err) {
      toast.error(errorMessage(err));
      setConfirmUndo(false);
      if (err instanceof ApiError && err.code === "no_curator_commit") void load();
    } finally {
      setBusy("idle");
    }
  }

  const actions = (
    <>
      <ReadOnlyHint readOnly={readOnly}>
        <Button
          variant="outline"
          className="h-10 md:h-9"
          disabled={readOnly || !target || busy !== "idle"}
          onClick={() => setConfirmUndo(true)}
        >
          Undo latest run
        </Button>
      </ReadOnlyHint>
      <ReadOnlyHint readOnly={readOnly}>
        <Button className="h-10 md:h-9" disabled={readOnly || busy !== "idle"} onClick={runNow}>
          {busy === "run" ? (waiting ? "Running..." : "Queuing...") : "Run curator now"}
        </Button>
      </ReadOnlyHint>
    </>
  );

  return (
    <Page title="Curator" actions={state.status === "ready" && runs.length === 0 ? undefined : actions}>
      {state.status === "loading" && (
        <div className="space-y-3" aria-busy="true" aria-label="Loading runs">
          {[0, 1, 2].map((i) => (
            <Skeleton key={i} className="h-[92px] rounded-[10px] bg-raised/60" />
          ))}
        </div>
      )}
      {state.status === "error" && (
        <div className="rounded-[10px] bg-raised/60 p-6">
          <h2 className="text-[15px] font-semibold">Couldn't load curator runs</h2>
          <Button variant="outline" className="mt-4" onClick={() => void load()}>
            Try again
          </Button>
        </div>
      )}
      {state.status === "ready" && runs.length === 0 && (
        <div className="flex flex-col items-start gap-6 rounded-[10px] bg-raised/60 p-6 md:p-8">
          <h2 className="text-xl font-semibold tracking-tight">No curator runs yet</h2>
          <ReadOnlyHint readOnly={readOnly}>
            <Button size="lg" className="h-11 px-5" disabled={readOnly || busy !== "idle"} onClick={runNow}>
              {busy === "run" ? (waiting ? "Running..." : "Queuing...") : "Run curator now"}
            </Button>
          </ReadOnlyHint>
        </div>
      )}
      {state.status === "ready" && runs.length > 0 && (
        <ol className="space-y-3">
          {runs.map((r) => (
            <li key={r.id}>
              <RunCard run={r} />
            </li>
          ))}
        </ol>
      )}

      <AlertDialog open={confirmUndo} onOpenChange={(o) => busy !== "undo" && setConfirmUndo(o)}>
        <AlertDialogContent className="sm:max-w-md">
          <AlertDialogHeader>
            <AlertDialogTitle>Undo the latest curator run?</AlertDialogTitle>
            <AlertDialogDescription>
              {target ? `Run from ${formatDateTime(target.started_at)}` : ""}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={busy === "undo"}>Cancel</AlertDialogCancel>
            <AlertDialogAction
              disabled={busy === "undo"}
              onClick={(e) => {
                e.preventDefault();
                void undo();
              }}
            >
              {busy === "undo" ? "Undoing..." : "Undo run"}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </Page>
  );
}

function ReadOnlyHint({ readOnly, children }: { readOnly: boolean; children: React.ReactNode }) {
  if (!readOnly) return <>{children}</>;
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <span tabIndex={0} className="rounded-md outline-none">
          {children}
        </span>
      </TooltipTrigger>
      <TooltipContent side="bottom">Read-only workspace</TooltipContent>
    </Tooltip>
  );
}

const STATUS: Record<string, { label: string; tone: "ok" | "warn" | "bad" | "muted" }> = {
  completed: { label: "Completed", tone: "ok" },
  running: { label: "Running", tone: "warn" },
  failed: { label: "Failed", tone: "bad" },
  reverted: { label: "Undone", tone: "muted" },
};

const plural = (n: number, one: string, many: string) => `${n} ${n === 1 ? one : many}`;
const SUMMARY_RE = /^indexed (\d+) notes?, (\d+) proposals? created, (\d+) stale, (\d+) oversize$/;

/** The worker writes a fixed English summary; restate it as plain sentences and skip the zeros. */
function readableSummary(raw: string): string | null {
  const m = SUMMARY_RE.exec(raw);
  if (!m) return null;
  const [indexed, proposals, stale, oversize] = m.slice(1).map(Number);
  const parts = [`Indexed ${plural(indexed, "note", "notes")}.`];
  if (proposals) parts.push(`Opened ${plural(proposals, "proposal", "proposals")}.`);
  if (stale) parts.push(`${plural(stale, "note", "notes")} not updated in 60 days.`);
  if (oversize) parts.push(`${plural(oversize, "note is", "notes are")} over 8 KB.`);
  if (!proposals && !stale && !oversize) parts.push("Nothing to fix.");
  return parts.join(" ");
}

function RunCard({ run }: { run: CuratorRun }) {
  const undone = Boolean(run.reverted_by_sha) || run.status === "reverted";
  const st = undone ? STATUS.reverted : STATUS[run.status] ?? { label: run.status, tone: "muted" as const };
  const raw = run.status === "failed" ? "" : (run.summary_md?.trim() ?? "");
  const readable = raw ? readableSummary(raw) : null;
  const summary = run.status === "failed" ? "The run stopped before finishing." : (readable ?? raw);
  return (
    <article className="rounded-[10px] bg-raised/60 p-1.5">
      <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-1 px-3.5 pt-2.5 pb-2">
        <h2 className="text-[15px] font-semibold tabular-nums">{formatDateTime(run.started_at)}</h2>
        <span className="inline-flex items-center gap-2 text-[13px] text-subtle">
          <Dot tone={st.tone} />
          {st.label}
        </span>
      </div>
      <div className="rounded-sm bg-background/70 px-3.5 py-3">
        {summary && <p className="text-[14px] leading-relaxed text-foreground/90">{summary}</p>}
        <p className="mt-1.5 flex flex-wrap empty:hidden gap-x-4 gap-y-1 text-[13px] text-muted-foreground tabular-nums">
          {!readable && <span>{plural(run.notes_touched, "note", "notes")}</span>}
          {!readable && <span>{plural(run.proposals_opened, "proposal", "proposals")}</span>}
          {run.commit_sha && <span>Commit {run.commit_sha.slice(0, 7)}</span>}
          {run.reverted_by_sha && <span>Undone by {run.reverted_by_sha.slice(0, 7)}</span>}
        </p>
      </div>
    </article>
  );
}
