import * as React from "react";
import { AgentAvatar, YouAvatar } from "@/components/AgentAvatar";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogDescription,
} from "@/components/ui/dialog";
import { Switch } from "@/components/ui/switch";
import { AGENTS, type PortalNote } from "@/lib/portal-types";
import { inAiContextOf } from "@/lib/notes";
import { toChunks, toMarkdown } from "@/lib/note-utils";
import { cn } from "@/lib/utils";

export type SyncState = "synced" | "saving";

export function ContextPanel({
  note,
  notes,
  sync,
  contextBusy,
  onToggleContext,
  onJumpToHeading,
  onOpenNote,
  className,
}: {
  note: PortalNote;
  notes: PortalNote[];
  sync: SyncState;
  /** True while the note is being moved into or out of Private. */
  contextBusy?: boolean;
  onToggleContext: () => void;
  onJumpToHeading: (heading: string) => void;
  onOpenNote: (path: string) => void;
  className?: string;
}) {
  const deferredContent = React.useDeferredValue(note.content);
  const chunks = React.useMemo(() => toChunks(note.title, deferredContent), [note.title, deferredContent]);
  const tokens = chunks.reduce((sum, c) => sum + c.tokens, 0);
  const [mdOpen, setMdOpen] = React.useState(false);
  const linked = note.links
    .map((p) => notes.find((n) => n.path === p))
    .filter((n): n is PortalNote => Boolean(n));
  const backlinks = notes.filter((n) => n.links.includes(note.path) && !note.links.includes(n.path));
  const on = inAiContextOf(note);

  return (
    <div className={cn("flex flex-col gap-7 text-[0.8125rem]", className)}>
      <section aria-labelledby="ctx-title" className="flex flex-col gap-3">
        <div className="flex items-center justify-between gap-3">
          <h2 id="ctx-title" className="text-[0.9375rem] font-medium text-foreground">
            AI context
          </h2>
          <Switch
            checked={on}
            onCheckedChange={onToggleContext}
            disabled={contextBusy}
            aria-label="Include in AI context"
          />
        </div>
        <p aria-live="polite" className="text-muted-foreground">
          {!on ? "Private · hidden from AI" : sync === "saving" ? "Syncing" : "Live · synced just now"}
        </p>
        <dl className="grid grid-cols-3 divide-x divide-border border-y border-border py-3">
          {[
            { k: "Chunks", v: on ? chunks.length : 0 },
            { k: "Tokens", v: on ? tokens : 0 },
            { k: "Reads", v: note.reads.length },
          ].map((s) => (
            <div key={s.k} className="flex flex-col gap-0.5 px-3 first:pl-0">
              <dt className="text-xs text-faint">{s.k}</dt>
              <dd className="tabular text-[1.375rem] leading-tight font-normal tracking-tight text-foreground">{s.v.toLocaleString("en-US")}</dd>
            </div>
          ))}
        </dl>
      </section>

      <section aria-labelledby="ctx-chunks" className={cn("flex flex-col gap-1.5", !on && "opacity-50")}>
        <div className="flex items-center justify-between">
          <h3 id="ctx-chunks" className="text-xs text-faint">
            What agents read
          </h3>
          <Button
            variant="ghost"
            size="sm"
            onClick={() => setMdOpen(true)}
            className="-mr-2 h-7 rounded-md px-2 text-xs font-normal text-muted-foreground hover:bg-hover hover:text-foreground dark:hover:bg-hover"
          >
            Markdown
          </Button>
        </div>
        <ol className="flex flex-col gap-px">
          {chunks.map((c, i) => (
            <li key={`${c.heading}-${i}`}>
              <Button
                variant="ghost"
                onClick={() => onJumpToHeading(c.heading)}
                className="h-auto w-full items-start justify-start gap-2.5 rounded-md px-2 py-1.5 text-left font-normal whitespace-normal hover:bg-hover dark:hover:bg-hover"
              >
                <span
                  aria-hidden="true"
                  className={cn("mt-[7px] h-3 w-0.5 shrink-0 rounded-full", c.ai ? "bg-ai-line" : "bg-foreground/20")}
                />
                <span className="flex min-w-0 flex-1 flex-col gap-0.5">
                  <span className="truncate text-[0.8125rem] text-foreground">{c.heading}</span>
                  <span className="tabular text-xs text-faint">
                    {c.lines.length} {c.lines.length === 1 ? "line" : "lines"} · {c.tokens} tokens
                    {c.ai ? " · AI" : ""}
                  </span>
                </span>
              </Button>
            </li>
          ))}
          {chunks.length === 0 && <li className="px-2 py-1.5 text-faint">Empty</li>}
        </ol>
      </section>

      <section aria-labelledby="ctx-reads" className="flex flex-col gap-2">
        <h3 id="ctx-reads" className="text-xs text-faint">
          Recent reads
        </h3>
        {note.reads.length === 0 ? (
          <p className="text-muted-foreground">None yet</p>
        ) : (
          <ul className="flex flex-col gap-3">
            {note.reads.map((r, i) => (
              <li key={i} className="flex gap-2.5">
                <AgentAvatar agent={r.agent} size="sm" className="mt-px" />
                <div className="min-w-0 flex-1">
                  <p className="flex items-baseline justify-between gap-2">
                    <span className="text-foreground">{AGENTS[r.agent].name}</span>
                    <span className="shrink-0 text-xs text-faint">{r.when}</span>
                  </p>
                  {r.query && <p className="mt-0.5 text-muted-foreground">“{r.query}”</p>}
                </div>
              </li>
            ))}
          </ul>
        )}
      </section>

      {(linked.length > 0 || backlinks.length > 0) && (
        <section aria-labelledby="ctx-links" className="flex flex-col gap-1">
          <h3 id="ctx-links" className="mb-0.5 text-xs text-faint">
            Linked notes
          </h3>
          {[...linked, ...backlinks].map((n) => (
            <Button
              key={n.path}
              variant="ghost"
              onClick={() => onOpenNote(n.path)}
              className="h-8 w-full justify-start gap-2 rounded-md px-2 text-[0.8125rem] font-normal text-foreground/85 hover:bg-hover hover:text-foreground dark:hover:bg-hover"
            >
              {n.source !== "you" ? (
                <AgentAvatar agent={n.source} size="xs" />
              ) : (
                <YouAvatar size="xs" />
              )}
              <span className="truncate">{n.title}</span>
            </Button>
          ))}
        </section>
      )}

      <Dialog open={mdOpen} onOpenChange={setMdOpen}>
        <DialogContent className="max-h-[85vh] gap-4 overflow-hidden sm:max-w-xl">
          <DialogHeader>
            <DialogTitle className="font-medium">{note.path}</DialogTitle>
            <DialogDescription className="tabular">
              {chunks.length} chunks · {tokens} tokens
            </DialogDescription>
          </DialogHeader>
          <pre className="scroll-thin max-h-[60vh] overflow-auto rounded-lg border border-border bg-secondary p-4 font-sans text-[0.8125rem] leading-relaxed whitespace-pre-wrap text-prose">
            {toMarkdown(note.title, note.content)}
          </pre>
        </DialogContent>
      </Dialog>
    </div>
  );
}
