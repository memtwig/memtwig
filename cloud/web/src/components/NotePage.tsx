import * as React from "react";
import { CaretRight, FileText, FolderSimple, Plus } from "@phosphor-icons/react";
import { AgentAvatar, YouAvatar } from "@/components/AgentAvatar";
import { NoteEditor, type NoteEditorHandle } from "@/components/NoteEditor";
import type { SyncState } from "@/components/ContextPanel";
import { Button } from "@/components/ui/button";
import { Textarea } from "@/components/ui/textarea";
import { AGENTS, type AiProposal, type PortalNote } from "@/lib/portal-types";
import type { TreeNode } from "@/lib/note-tree";
import { wordCount } from "@/lib/note-utils";
import { cn } from "@/lib/utils";

export function NotePage({
  note,
  childNodes,
  readOnly = false,
  loading = false,
  userInitial = "Y",
  editorRef,
  titleRef,
  onTitle,
  onContent,
  onAccept,
  onDismiss,
  onOpenNode,
  onAddSubpage,
}: {
  note: PortalNote;
  childNodes: TreeNode[];
  sync: SyncState;
  readOnly?: boolean;
  loading?: boolean;
  userInitial?: string;
  editorRef: React.Ref<NoteEditorHandle>;
  titleRef: React.Ref<HTMLTextAreaElement>;
  onTitle: (title: string) => void;
  onContent: (html: string) => void;
  onAccept: () => void;
  onDismiss: () => void;
  onOpenNode: (node: TreeNode) => void;
  onAddSubpage?: () => void;
}) {
  const isAi = note.source !== "you";
  const words = React.useMemo(() => wordCount(note.content), [note.content]);
  // Session cards already name their author, so the top author chip would only repeat it.
  const hasSessions = React.useMemo(() => note.content.includes("data-agent-session"), [note.content]);
  const localEditor = React.useRef<NoteEditorHandle | null>(null);

  const setEditor = React.useCallback(
    (h: NoteEditorHandle | null) => {
      localEditor.current = h;
      if (typeof editorRef === "function") editorRef(h);
      else if (editorRef) (editorRef as React.RefObject<NoteEditorHandle | null>).current = h;
    },
    [editorRef],
  );

  return (
    <article
      className={cn(
        "mx-auto w-full max-w-[720px] px-6 pt-24 pb-40 md:px-12 md:pt-28",
        childNodes.length > 0 && "note-page-has-children",
      )}
    >
      <Textarea
        ref={titleRef}
        value={note.title}
        readOnly={readOnly}
        onChange={(e) => {
          if (!readOnly) onTitle(e.target.value.replace(/\n/g, ""));
        }}
        onKeyDown={(e) => {
          if (e.key === "Enter" || (e.key === "ArrowDown" && e.currentTarget.selectionStart === e.currentTarget.value.length)) {
            e.preventDefault();
            localEditor.current?.focusStart();
          }
        }}
        rows={1}
        placeholder="Untitled"
        aria-label="Note title"
        spellCheck
        className="field-sizing-content min-h-0 resize-none rounded-none border-0 bg-transparent p-0 text-[2.5rem] leading-[1.08] font-medium tracking-[-0.032em] text-balance text-foreground shadow-none placeholder:text-foreground/25 focus-visible:ring-0 md:text-[3.25rem] dark:bg-transparent"
      />

      <div className="mt-5 flex flex-wrap items-center gap-x-4 gap-y-2 text-[0.8125rem] text-muted-foreground">
        {hasSessions ? null : isAi ? (
          <span className="flex items-center gap-2">
            <AgentAvatar agent={note.source as Exclude<PortalNote["source"], "you">} size="sm" />
            <span className="text-ai">Saved by {AGENTS[note.source as keyof typeof AGENTS].name}</span>
            {note.origin && <span className="text-faint">from {note.origin}</span>}
          </span>
        ) : (
          <span className="flex items-center gap-2">
            <YouAvatar initial={userInitial} />
            <span className="text-foreground/80">You</span>
          </span>
        )}
        {(!hasSessions || note.updatedLabel) && <span className="tabular">{note.updatedLabel}</span>}
        <span className="tabular">{words} words</span>
      </div>

      {note.proposal && <ProposalCard proposal={note.proposal} onAccept={onAccept} onDismiss={onDismiss} />}

      <div className="mt-10">
        {loading ? (
          <p className="text-sm text-muted-foreground">Loading note…</p>
        ) : (
          <NoteEditor key={`${note.path}:${note.loaded ? "1" : "0"}`} ref={setEditor} content={note.content} editable={!readOnly} onChange={onContent} />
        )}
      </div>

      {(childNodes.length > 0 || onAddSubpage) && (
        <section aria-labelledby="subnotes-title" className="mt-12 border-t border-border pt-7">
          <div className="flex items-center justify-between gap-3 pb-4">
            <h2 id="subnotes-title" className="flex items-baseline gap-2 text-[0.9375rem] font-medium text-foreground">
              Sub-notes
              {childNodes.length > 0 && (
                <span className="tabular text-[0.8125rem] font-normal text-faint">{childNodes.length}</span>
              )}
            </h2>
            {onAddSubpage && (
              <Button
                variant="ghost"
                size="sm"
                onClick={onAddSubpage}
                className="-mr-2.5 h-8 gap-1.5 rounded-md px-2.5 text-[0.8125rem] font-normal text-muted-foreground hover:bg-hover hover:text-foreground dark:hover:bg-hover"
              >
                <Plus className="size-4" />
                New sub-note
              </Button>
            )}
          </div>
          {childNodes.length === 0 ? (
            <p className="text-[0.875rem] text-faint">No sub-notes yet.</p>
          ) : (
            <ul className="grid grid-cols-[repeat(auto-fill,minmax(150px,1fr))] gap-2.5">
              {childNodes.map((child) => {
                const branch = child.children.length > 0 || !child.note;
                const childAi = child.note && child.note.source !== "you";
                const Icon = branch ? FolderSimple : FileText;
                return (
                  <li key={child.id}>
                    <button
                      type="button"
                      onClick={() => onOpenNode(child)}
                      className="subnote-card group flex h-full w-full flex-col gap-3 rounded-xl border border-border px-3.5 pt-3.5 pb-3 text-left transition-colors"
                    >
                      <span className="flex items-center justify-between gap-2">
                        {childAi ? (
                          <AgentAvatar agent={child.note!.source as Exclude<PortalNote["source"], "you">} size="sm" />
                        ) : (
                          <span className="grid size-8 place-items-center rounded-lg bg-black/[0.05] text-muted-foreground dark:bg-white/[0.06]">
                            <Icon className="size-[17px]" weight={branch ? "fill" : "regular"} />
                          </span>
                        )}
                        <CaretRight className="size-3.5 text-faint opacity-0 transition-opacity group-hover:opacity-100" />
                      </span>
                      <span className="min-w-0">
                        <span
                          className={cn(
                            "block truncate text-[0.9375rem] text-foreground",
                            !(child.note ? child.note.title : child.label) && "text-faint",
                          )}
                        >
                          {(child.note ? child.note.title : child.label) || "Untitled"}
                        </span>
                        <span className="tabular mt-0.5 block truncate text-[0.8125rem] text-faint">
                          {child.descendants > 0
                            ? `${child.descendants} ${child.descendants === 1 ? "note" : "notes"}`
                            : child.note?.updatedLabel || child.id.split("/").pop()}
                        </span>
                      </span>
                    </button>
                  </li>
                );
              })}
            </ul>
          )}
        </section>
      )}
    </article>
  );
}

function ProposalCard({
  proposal,
  onAccept,
  onDismiss,
}: {
  proposal: AiProposal;
  onAccept: () => void;
  onDismiss: () => void;
}) {
  const [expanded, setExpanded] = React.useState(false);
  const agent = AGENTS[proposal.agent];
  const count = proposal.replace.length + proposal.add.length;
  return (
    <section
      aria-labelledby="proposal-title"
      className="glass relative mt-8 overflow-hidden rounded-lg animate-in fade-in-0 slide-in-from-bottom-1 duration-300"
    >
      <header className="flex flex-wrap items-center justify-between gap-3 px-4 py-3">
        <div className="flex min-w-0 items-center gap-2.5">
          <AgentAvatar agent={proposal.agent} size="sm" />
          <div className="min-w-0 leading-tight">
            <h2 id="proposal-title" className="text-[0.875rem] font-medium text-foreground">
              {agent.name} proposes {count} {count === 1 ? "change" : "changes"}
            </h2>
            {expanded && (
              <p className="mt-0.5 text-xs text-faint">
                {proposal.section} · {proposal.origin} · {proposal.createdAt}
              </p>
            )}
          </div>
        </div>
        <div className="flex items-center gap-1.5">
          <Button
            variant="ghost"
            size="sm"
            onClick={() => setExpanded((v) => !v)}
            className="h-8 rounded-md px-3 text-[0.8125rem] text-muted-foreground hover:bg-hover hover:text-foreground dark:hover:bg-hover"
          >
            {expanded ? "Hide" : "Review"}
          </Button>
          {expanded && (
            <Button
              variant="ghost"
              size="sm"
              onClick={onDismiss}
              className="h-8 rounded-md px-3 text-[0.8125rem] text-muted-foreground hover:bg-hover hover:text-foreground dark:hover:bg-hover"
            >
              Dismiss
            </Button>
          )}
          <Button size="sm" onClick={onAccept} className="h-8 rounded-md px-3.5 text-[0.8125rem]">
            Accept
          </Button>
        </div>
      </header>
      {expanded && (
        <ol aria-label="Changes" className="flex flex-col gap-px border-t border-border p-2 text-[0.875rem] leading-relaxed">
          {proposal.replace.map((r) => (
            <React.Fragment key={r.from}>
              <DiffRow kind="remove" text={r.from} />
              <DiffRow kind="add" text={r.to} />
            </React.Fragment>
          ))}
          {proposal.add.map((t) => (
            <DiffRow key={t} kind="add" text={t} />
          ))}
        </ol>
      )}
    </section>
  );
}

function DiffRow({ kind, text }: { kind: "add" | "remove"; text: string }) {
  const add = kind === "add";
  return (
    <li
      className={cn(
        "grid grid-cols-[1.25rem_1fr] gap-1 rounded-md px-2.5 py-1.5",
        add ? "bg-add-soft text-foreground" : "bg-remove-soft text-muted-foreground",
      )}
    >
      <span aria-hidden="true" className={cn("tabular select-none", add ? "text-add" : "text-remove")}>
        {add ? "+" : "−"}
      </span>
      <span className={cn(!add && "line-through decoration-remove/50")}>
        <span className="sr-only">{add ? "Added: " : "Removed: "}</span>
        {text}
      </span>
    </li>
  );
}
