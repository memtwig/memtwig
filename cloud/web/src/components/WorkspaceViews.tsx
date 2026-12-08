import * as React from "react";
import { toast } from "sonner";
import { ArrowCounterClockwise, ArrowUpRight, Copy } from "@phosphor-icons/react";
import { api, errorMessage, type CuratorRun, type HistoryEntry } from "@/lib/api";
import { formatDateTime } from "@/lib/format";
import { useWorkspace } from "@/lib/workspace";
import {
  APP_INSTRUCTIONS,
  CHAT_DEFAULT_MEMORY_PROMPT,
  INSTRUCTIONS_SETTINGS_URLS,
} from "@/lib/app-instructions";
import { ServiceIcon } from "@/components/ServiceIcons";
import type { OnboardingClient } from "@/components/OnboardingView";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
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

export function CuratorView({
  notes,
  onOpenNote,
}: {
  notes: PortalNote[];
  onOpenNote: (path: string) => void;
}) {
  const { readOnly, reloadNotes } = useWorkspace();
  const [runs, setRuns] = React.useState<CuratorRun[] | null>(null);
  const [failed, setFailed] = React.useState(false);
  const [running, setRunning] = React.useState(false);
  const [confirmRevert, setConfirmRevert] = React.useState(false);
  const [reverting, setReverting] = React.useState(false);
  const [history, setHistory] = React.useState<HistoryEntry[] | null>(null);
  const [undoTarget, setUndoTarget] = React.useState<HistoryEntry | null>(null);
  const [undoing, setUndoing] = React.useState(false);

  const loadHistory = React.useCallback(async () => {
    try {
      const res = await api.history(30);
      setHistory(res.commits ?? []);
    } catch {
      setHistory([]);
    }
  }, []);

  const load = React.useCallback(async () => {
    try {
      const res = await api.curatorRuns(20);
      setRuns(res.runs ?? []);
      setFailed(false);
    } catch {
      setFailed(true);
    }
    void loadHistory();
  }, [loadHistory]);

  React.useEffect(() => {
    void load();
  }, [load]);

  const latestUndoable = runs?.find((r) => r.status === "completed" && !r.reverted_by_sha);
  const pending = notes.filter((n) => n.proposal);

  async function runNow() {
    setRunning(true);
    try {
      const res = await api.curatorRun();
      toast.success(res.status === "already_queued" ? "Curator already queued" : "Curator run queued");
      await load();
    } catch (err) {
      toast.error(errorMessage(err));
    } finally {
      setRunning(false);
    }
  }

  async function undoCommit(entry: HistoryEntry) {
    setUndoing(true);
    try {
      await api.undo(entry.sha);
      toast.success("Change undone");
      setUndoTarget(null);
      await Promise.all([load(), reloadNotes()]);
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
      toast.success("Latest curator run undone");
      setConfirmRevert(false);
      await Promise.all([load(), reloadNotes()]);
    } catch (err) {
      toast.error(errorMessage(err));
    } finally {
      setReverting(false);
    }
  }

  return (
    <div className="mx-auto flex w-full max-w-[760px] flex-col gap-12 px-6 pt-24 pb-24 md:px-12 md:pt-28">
      <PageHeader title="Curator">
        <div className="flex items-center gap-2">
          {latestUndoable && !readOnly && (
            <Button
              variant="ghost"
              onClick={() => setConfirmRevert(true)}
              disabled={reverting}
              className="h-9 gap-1.5 rounded-md px-3 text-[0.8125rem] text-muted-foreground hover:bg-hover hover:text-foreground"
            >
              <ArrowCounterClockwise className="size-4" />
              Undo latest
            </Button>
          )}
          <Button
            variant="outline"
            onClick={() => void runNow()}
            disabled={running || readOnly}
            className="h-9 min-w-[96px] rounded-md px-4 text-[0.8125rem]"
          >
            {running ? "Queueing…" : "Run now"}
          </Button>
        </div>
      </PageHeader>

      {pending.length > 0 && (
        <section aria-labelledby="cur-pending" className="flex flex-col gap-3">
          <h2 id="cur-pending" className="text-[0.9375rem] font-medium text-foreground">
            Waiting for review
            <span className="tabular ml-2 text-muted-foreground">{pending.length}</span>
          </h2>
          <ul className="glass flex flex-col divide-y divide-border overflow-hidden rounded-xl">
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
          <p className="text-[0.875rem] text-muted-foreground">
            No runs yet. The curator organizes your notes on schedule or when you run it manually.
          </p>
        )}
        {runs && runs.length > 0 && (
          <ol className="flex flex-col">
            {runs.map((r, i) => (
              <li
                key={r.id}
                className={cn(
                  "grid grid-cols-1 gap-x-6 gap-y-2 border-border py-4 sm:grid-cols-[150px_1fr]",
                  i > 0 && "border-t",
                )}
              >
                <div>
                  <p className="text-[0.875rem] text-foreground">{formatDateTime(r.started_at || r.created_at)}</p>
                  <p className="mt-0.5 text-xs capitalize text-faint">{r.status}</p>
                </div>
                <div className="flex flex-col gap-2">
                  <dl className="tabular flex flex-wrap gap-x-5 gap-y-1 text-[0.8125rem]">
                    <div className="flex gap-1.5">
                      <dt className="text-faint">Notes touched</dt>
                      <dd className="text-foreground">{r.notes_touched}</dd>
                    </div>
                    <div className="flex gap-1.5">
                      <dt className="text-faint">Proposals</dt>
                      <dd className="text-foreground">{r.proposals_opened}</dd>
                    </div>
                  </dl>
                  {r.summary_md && (
                    <p className="text-[0.8125rem] whitespace-pre-wrap text-muted-foreground">{r.summary_md}</p>
                  )}
                  {r.error_message && (
                    <p className="text-[0.8125rem] text-destructive">{r.error_message}</p>
                  )}
                </div>
              </li>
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
            Changes made by Memtwig (curator runs, remembered notes, imports, paste-in) show up here, each one undoable.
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
                  <p className="text-[0.8125rem] text-foreground">{formatDateTime(h.date)}</p>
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
                    className="h-7 gap-1.5 rounded-md px-2 text-xs font-normal text-muted-foreground hover:text-foreground"
                  >
                    <ArrowCounterClockwise className="size-3.5" />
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
            <AlertDialogTitle className="font-medium">Undo latest curator run?</AlertDialogTitle>
            <AlertDialogDescription>
              Reverts the notes modified by the most recent completed run.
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
              {reverting ? "Undoing…" : "Undo run"}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}

/* ---------------------------------------------------------------- Connect */

type ClientGuide = {
  id: OnboardingClient;
  name: string;
  channel: string;
  steps: string;
  copyValue: (url: string) => string;
  copyLabel: string;
  openUrl?: string;
};

const CLIENT_GUIDES: ClientGuide[] = [
  {
    id: "claude",
    name: "Claude",
    channel: "Web & desktop",
    steps: "Customize → Connectors → Add custom connector · set Read-only & Save to Memory to Always allow",
    copyValue: (u) => u,
    copyLabel: "Copy URL",
    openUrl: "https://claude.ai/customize/connectors",
  },
  {
    id: "chatgpt",
    name: "ChatGPT",
    channel: "Web & desktop",
    steps: "Apps → Create custom connector · read-only runs silently; remember choice on first save",
    copyValue: (u) => u,
    copyLabel: "Copy URL",
    openUrl: "https://chatgpt.com/apps",
  },
  {
    id: "gemini",
    name: "Gemini",
    channel: "Web",
    steps: "Connected apps → Add MCP server · pick Always allow on first memory call",
    copyValue: (u) => u,
    copyLabel: "Copy URL",
    openUrl: "https://gemini.google.com/apps",
  },
  {
    id: "cursor",
    name: "Cursor",
    channel: "IDE",
    steps: "Settings → MCP → Add new global server",
    copyValue: (u) => `{"mcpServers":{"memtwig":{"url":"${u}"}}}`,
    copyLabel: "Copy JSON",
  },
  {
    id: "claude-code",
    name: "Claude Code",
    channel: "CLI",
    steps: "Run in terminal, then authorize via /mcp",
    copyValue: (u) => `claude mcp add --transport http memtwig ${u}`,
    copyLabel: "Copy command",
  },
];

export function ConnectView({
  notes,
  onOpenOnboarding,
}: {
  notes: PortalNote[];
  onOpenOnboarding?: () => void;
}) {
  const { me } = useWorkspace();
  const endpoint = me.mcp_url || `${window.location.origin}/mcp`;
  const inContext = notes.filter((n) => n.inAiContext).length;

  const copy = (value: string, label: string) => {
    navigator.clipboard?.writeText(value).catch(() => {});
    toast.success(`${label} copied`);
  };

  return (
    <div className="mx-auto flex w-full max-w-[760px] flex-col gap-12 px-6 pt-24 pb-24 md:px-12 md:pt-28">
      <PageHeader title="Connect">
        <div className="flex items-center gap-3">
          <p className="tabular text-[0.8125rem] text-muted-foreground">
            {inContext} of {notes.length} notes shared
          </p>
          {onOpenOnboarding && (
            <Button variant="outline" onClick={onOpenOnboarding} className="h-9 rounded-md px-3.5 text-[0.8125rem]">
              Setup guide
            </Button>
          )}
        </div>
      </PageHeader>

      <section aria-labelledby="mcp-endpoint" className="flex flex-col gap-2.5">
        <h2 id="mcp-endpoint" className="text-[0.9375rem] font-medium text-foreground">
          MCP endpoint
        </h2>
        <div className="flex gap-2">
          <Input
            readOnly
            value={endpoint}
            aria-label="MCP endpoint URL"
            onFocus={(e) => e.currentTarget.select()}
            className="h-10 flex-1 rounded-md bg-card/70 text-[0.875rem] dark:bg-white/[0.04]"
          />
          <Button
            variant="outline"
            onClick={() => copy(endpoint, "Endpoint")}
            className="h-10 gap-1.5 rounded-md px-4 text-[0.8125rem]"
          >
            <Copy className="size-4" />
            Copy
          </Button>
        </div>
        <p className="text-xs text-muted-foreground">
          Works with Claude, ChatGPT, Gemini web, Cursor, and any MCP client supporting OAuth 2.1 + PKCE.
        </p>
      </section>

      <section aria-labelledby="clients" className="flex flex-col gap-3">
        <h2 id="clients" className="text-[0.9375rem] font-medium text-foreground">
          Supported clients
        </h2>
        <ul className="glass flex flex-col divide-y divide-border overflow-hidden rounded-xl">
          {CLIENT_GUIDES.map((c) => (
            <li key={c.id} className="flex flex-wrap items-center gap-x-3 gap-y-2 px-4 py-3.5">
              <span className="inline-flex size-7 shrink-0 items-center justify-center rounded-full bg-secondary text-foreground ring-1 ring-border ring-inset">
                <ServiceIcon id={c.id} className="size-4" />
              </span>
              <div className="min-w-0 flex-1">
                <p className="text-[0.875rem] text-foreground">
                  {c.name} <span className="text-xs text-faint">· {c.channel}</span>
                </p>
                <p className="truncate text-xs text-muted-foreground">{c.steps}</p>
              </div>
              {c.openUrl && (
                <a
                  href={c.openUrl}
                  target="_blank"
                  rel="noopener noreferrer"
                  aria-label={`Open ${c.name} connector settings`}
                  className="inline-flex h-8 items-center gap-1 rounded-md px-2.5 text-[0.8125rem] text-muted-foreground transition-colors hover:bg-hover hover:text-foreground dark:hover:bg-hover"
                >
                  Open
                  <ArrowUpRight className="size-3.5" />
                </a>
              )}
              <Button
                variant="ghost"
                onClick={() => copy(c.copyValue(endpoint), c.name)}
                className="h-8 rounded-md px-3 text-[0.8125rem] font-normal text-muted-foreground hover:bg-hover hover:text-foreground dark:hover:bg-hover"
              >
                {c.copyLabel}
              </Button>
            </li>
          ))}
        </ul>
      </section>

      <section aria-labelledby="app-instructions" className="flex flex-col gap-2.5">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h2 id="app-instructions" className="text-[0.9375rem] font-medium text-foreground">
            Make it automatic
          </h2>
          <div className="flex flex-wrap items-center gap-2">
            <Button
              variant="ghost"
              onClick={() => copy(CHAT_DEFAULT_MEMORY_PROMPT, "Chat prompt")}
              className="h-9 gap-1.5 rounded-md px-3 text-[0.8125rem] font-normal text-muted-foreground hover:bg-hover hover:text-foreground dark:hover:bg-hover"
            >
              <Copy className="size-4" />
              Copy chat prompt
            </Button>
            <Button
              variant="outline"
              onClick={() => copy(APP_INSTRUCTIONS, "Instructions")}
              className="h-9 gap-1.5 rounded-md px-3.5 text-[0.8125rem]"
            >
              <Copy className="size-4" />
              Copy instructions
            </Button>
          </div>
        </div>
        <p className="text-xs text-muted-foreground">
          Paste once into your AI app&apos;s custom instructions so it loads, searches and saves memory in memtwig on its own, without tagging it in every chat — or send the chat prompt directly so your assistant saves the rule in its own memory.
        </p>
        <div className="flex flex-wrap gap-2">
          {(
            [
              {
                label: "Copy & open Claude settings",
                url: INSTRUCTIONS_SETTINGS_URLS.claude,
                hint: "Settings → Your Claude → Instructions",
              },
              {
                label: "Copy & open ChatGPT settings",
                url: INSTRUCTIONS_SETTINGS_URLS.chatgpt,
                hint: "Settings → Personalization → Custom instructions",
              },
              {
                label: "Copy & open Gemini settings",
                url: INSTRUCTIONS_SETTINGS_URLS.gemini,
                hint: "Settings → Personal context → Your instructions for Gemini",
              },
            ] as const
          ).map((item) => (
            <Button
              key={item.url}
              variant="outline"
              size="sm"
              onClick={() => {
                navigator.clipboard?.writeText(APP_INSTRUCTIONS).catch(() => {});
                toast.success(`Copied. Paste it in ${item.hint}`);
                window.open(item.url, "_blank", "noopener,noreferrer");
              }}
              className="h-8 gap-1.5 rounded-md px-3 text-xs font-normal"
            >
              <span>{item.label}</span>
              <ArrowUpRight className="size-3.5" />
            </Button>
          ))}
        </div>
        <pre className="glass overflow-x-auto rounded-xl px-4 py-3.5 font-mono text-[0.75rem] leading-relaxed whitespace-pre-wrap text-foreground">
          {APP_INSTRUCTIONS}
        </pre>
      </section>
    </div>
  );
}
