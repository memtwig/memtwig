import * as React from "react";
import { toast } from "sonner";
import { CaretLeft, DotsThree } from "@phosphor-icons/react";
import { api, ApiError, errorMessage, type Note } from "@/lib/api";
import { navigate, setNavGuard } from "@/lib/router";
import { useWorkspace } from "@/lib/workspace";
import { useShortcut } from "@/lib/shortcuts";
import { formatBytes, formatDay, isMac, slugify } from "@/lib/format";
import { cn } from "@/lib/utils";
import { splitTitle } from "@/lib/notes";

// react-markdown + remark-gfm are the heaviest part of the bundle: load them with the first note.
const Markdown = React.lazy(() => import("@/components/Markdown").then((m) => ({ default: m.Markdown })));
import { useShellUI } from "@/components/Shell";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { Skeleton } from "@/components/ui/skeleton";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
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

type LoadState = { status: "loading" } | { status: "error"; code: string } | { status: "ready"; note: Note };

export function NoteDetail({ path }: { path: string | null }) {
  const isNew = path === null;
  const { readOnly } = useWorkspace();
  const [state, setState] = React.useState<LoadState>(isNew ? { status: "loading" } : { status: "loading" });
  const [editing, setEditing] = React.useState(isNew);

  React.useEffect(() => {
    if (isNew) return;
    let cancelled = false;
    setState({ status: "loading" });
    api
      .note(path)
      .then((note) => !cancelled && setState({ status: "ready", note }))
      .catch((err) => !cancelled && setState({ status: "error", code: err instanceof ApiError ? err.code : "unknown" }));
    return () => {
      cancelled = true;
    };
  }, [path, isNew]);

  useShortcut("e", () => !readOnly && state.status === "ready" && setEditing(true), !editing);

  if (isNew || (editing && state.status === "ready")) {
    return (
      <NoteEditor
        note={state.status === "ready" ? state.note : null}
        onDone={(saved) => {
          if (saved) setState({ status: "ready", note: saved });
          setEditing(false);
          if (isNew) {
            if (saved) navigate(`/notes?note=${encodeURIComponent(saved.path)}`, { replace: true });
            else window.history.length > 1 ? window.history.back() : navigate("/notes", { replace: true });
          }
        }}
      />
    );
  }

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <DetailBar
        left={
          state.status === "ready" ? (
            <span className="truncate text-[13px] text-muted-foreground">{state.note.path}</span>
          ) : null
        }
        right={
          state.status === "ready" ? (
            <ReaderActions note={state.note} onEdit={() => setEditing(true)} />
          ) : null
        }
      />
      <div className="min-h-0 flex-1 overflow-y-auto">
        <article className="mx-auto w-full max-w-[720px] px-5 pt-4 pb-32 md:px-10 md:pt-8 md:pb-16">
          {state.status === "loading" && <ReaderSkeleton />}
          {state.status === "error" && (
            <div className="py-16">
              <h1 className="text-2xl font-semibold tracking-tight">
                {state.code === "not_found" ? "Note not found" : "Couldn't open this note"}
              </h1>
              <Button variant="outline" className="mt-6" onClick={() => navigate("/notes")}>
                Back to notes
              </Button>
            </div>
          )}
          {state.status === "ready" && <Reader note={state.note} />}
        </article>
      </div>
    </div>
  );
}

function DetailBar({ left, right }: { left?: React.ReactNode; right?: React.ReactNode }) {
  return (
    <div className="flex h-14 shrink-0 items-center gap-2 px-2 md:h-12 md:px-4">
      <Button
        variant="ghost"
        size="icon"
        aria-label="Back to notes"
        className="size-10 shrink-0 md:hidden"
        onClick={() => navigate("/notes")}
      >
        <CaretLeft className="size-5" />
      </Button>
      <div className="flex min-w-0 flex-1 items-center">{left}</div>
      <div className="flex shrink-0 items-center gap-1.5">{right}</div>
    </div>
  );
}

function Reader({ note }: { note: Note }) {
  const { notes } = useWorkspace();
  const list = notes.status === "ready" ? notes.notes : [];
  const { title } = splitTitle(note.content);
  const showStatus = note.status && note.status !== "active";
  return (
    <>
      <h1 className="text-3xl leading-tight font-semibold tracking-tight text-balance md:text-4xl">
        {title || note.title || note.path}
      </h1>
      <p className="mt-3 flex flex-wrap items-center gap-x-3 gap-y-1 text-[13px] text-muted-foreground">
        {showStatus && (
          <span className="inline-flex items-center gap-1.5">
            <span className="size-1.5 rounded-full bg-amber-400" aria-hidden="true" />
            {note.status}
          </span>
        )}
        {note.updated && <span>Updated {formatDay(note.updated)}</span>}
        <span className="tabular-nums">{formatBytes(note.size_bytes)}</span>
      </p>
      <div className="mt-8">
        <React.Suspense fallback={<BodySkeleton />}>
        <Markdown
          raw={note.content}
          notes={list}
          fromPath={note.path}
          onOpenNote={(p) => navigate(`/notes?note=${encodeURIComponent(p)}`)}
        />
        </React.Suspense>
      </div>
    </>
  );
}

function ReaderActions({ note, onEdit }: { note: Note; onEdit: () => void }) {
  const { readOnly, reloadNotes, refreshMe } = useWorkspace();
  const [confirmOpen, setConfirmOpen] = React.useState(false);
  const [deleting, setDeleting] = React.useState(false);

  async function doDelete() {
    setDeleting(true);
    try {
      await api.deleteNote(note.path);
      toast.success("Note deleted");
      setConfirmOpen(false);
      await reloadNotes();
      void refreshMe();
      navigate("/notes", { replace: true });
    } catch (err) {
      toast.error(errorMessage(err));
    } finally {
      setDeleting(false);
    }
  }

  return (
    <>
      <Tooltip>
        <TooltipTrigger asChild>
          <span tabIndex={readOnly ? 0 : -1} className="rounded-md outline-none">
            <Button variant="outline" size="sm" disabled={readOnly} onClick={onEdit} className="h-9 px-3.5 md:h-8">
              Edit
            </Button>
          </span>
        </TooltipTrigger>
        <TooltipContent side="bottom">{readOnly ? "Read-only workspace" : "Edit  E"}</TooltipContent>
      </Tooltip>
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button variant="ghost" size="icon" aria-label="More actions" className="size-10 md:size-8">
            <DotsThree weight="bold" className="size-5" />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end" className="w-48">
          <DropdownMenuItem
            onSelect={() => {
              void navigator.clipboard?.writeText(note.path).then(
                () => toast.success("Path copied"),
                () => toast.error("Couldn't copy"),
              );
            }}
          >
            Copy path
          </DropdownMenuItem>
          <DropdownMenuSeparator />
          <DropdownMenuItem variant="destructive" disabled={readOnly} onSelect={() => setConfirmOpen(true)}>
            Delete note
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>

      <AlertDialog open={confirmOpen} onOpenChange={(o) => !deleting && setConfirmOpen(o)}>
        <AlertDialogContent className="sm:max-w-md">
          <AlertDialogHeader>
            <AlertDialogTitle>Delete this note?</AlertDialogTitle>
            <AlertDialogDescription className="break-all">{note.path}</AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={deleting}>Cancel</AlertDialogCancel>
            <AlertDialogAction
              disabled={deleting}
              onClick={(e) => {
                e.preventDefault();
                void doDelete();
              }}
              variant="destructive"
            >
              {deleting ? "Deleting..." : "Delete"}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </>
  );
}

function BodySkeleton() {
  return (
    <div className="space-y-3" aria-busy="true">
      {[100, 94, 97, 60].map((w, i) => (
        <Skeleton key={i} className="h-3.5 bg-raised/70" style={{ width: `${w}%` }} />
      ))}
    </div>
  );
}

function ReaderSkeleton() {
  return (
    <div aria-busy="true" aria-label="Loading note">
      <Skeleton className="h-9 w-3/4 bg-raised" />
      <Skeleton className="mt-4 h-3.5 w-40 bg-raised/70" />
      <div className="mt-10 space-y-3">
        {[100, 94, 97, 60, 0, 88, 92, 70].map((w, i) =>
          w === 0 ? <div key={i} className="h-3" /> : <Skeleton key={i} className="h-3.5 bg-raised/70" style={{ width: `${w}%` }} />,
        )}
      </div>
    </div>
  );
}

function NoteEditor({ note, onDone }: { note: Note | null; onDone: (saved: Note | null) => void }) {
  const { notes, reloadNotes, refreshMe } = useWorkspace();
  const { setImmersive } = useShellUI();
  const isNew = note === null;
  const initial = React.useMemo(() => {
    if (!note) return { before: "", title: "", body: "" };
    const s = splitTitle(note.content);
    return { before: s.before, title: s.title ?? "", body: s.after };
  }, [note]);

  const [title, setTitle] = React.useState(initial.title);
  const [body, setBody] = React.useState(initial.body);
  const [folder, setFolder] = React.useState("");
  const [saving, setSaving] = React.useState(false);
  const [problem, setProblem] = React.useState<string | null>(null);
  const titleRef = React.useRef<HTMLTextAreaElement>(null);
  const bodyRef = React.useRef<HTMLTextAreaElement>(null);

  const dirty = title !== initial.title || body !== initial.body || (isNew && folder !== "");
  const folders = React.useMemo(() => {
    const list = notes.status === "ready" ? notes.notes : [];
    return [...new Set(list.map((n) => n.folder).filter(Boolean))].sort();
  }, [notes]);

  const cleanFolder = folder
    .trim()
    .split("/")
    .map((seg) => slugify(seg))
    .filter(Boolean)
    .join("/");
  const newPath = `${cleanFolder ? cleanFolder + "/" : ""}${slugify(title) || "untitled"}.md`;

  React.useEffect(() => {
    setImmersive(true);
    return () => setImmersive(false);
  }, [setImmersive]);

  React.useEffect(() => {
    if (isNew) titleRef.current?.focus();
    else bodyRef.current?.focus({ preventScroll: true });
  }, [isNew]);

  // Unsaved edits: in-app navigation waits for the discard dialog, tab close gets the browser prompt.
  const [pendingLeave, setPendingLeave] = React.useState<(() => void) | null>(null);
  React.useEffect(() => {
    if (!dirty) return;
    setNavGuard((proceed) => {
      setPendingLeave(() => proceed);
      return false;
    });
    const onBeforeUnload = (e: BeforeUnloadEvent) => e.preventDefault();
    window.addEventListener("beforeunload", onBeforeUnload);
    return () => {
      setNavGuard(null);
      window.removeEventListener("beforeunload", onBeforeUnload);
    };
  }, [dirty]);

  function assemble(): string {
    const t = title.trim();
    const head = t ? `# ${t}\n\n` : "";
    const before = initial.before.trim() ? initial.before.replace(/\n+$/, "") + "\n\n" : "";
    const b = body.replace(/^\n+/, "");
    return `${before}${head}${b}`.replace(/\s+$/, "") + "\n";
  }

  async function save() {
    if (saving) return;
    setProblem(null);
    if (isNew && !title.trim()) {
      setProblem("Give the note a title.");
      titleRef.current?.focus();
      return;
    }
    const target = isNew ? newPath : note!.path;
    if (isNew && notes.status === "ready" && notes.notes.some((n) => n.path === target)) {
      setProblem(`${target} already exists. Pick another title or folder.`);
      return;
    }
    setSaving(true);
    try {
      const saved = await api.saveNote(target, assemble());
      setNavGuard(null);
      toast.success(isNew ? "Note created" : "Saved");
      await reloadNotes();
      void refreshMe();
      onDone(saved);
    } catch (err) {
      const code = err instanceof ApiError ? err.code : "";
      if (code === "invalid_path") setProblem(errorMessage(err));
      else toast.error(errorMessage(err));
    } finally {
      setSaving(false);
    }
  }

  function cancel() {
    if (dirty) {
      setPendingLeave(() => () => onDone(null));
      return;
    }
    setNavGuard(null);
    onDone(null);
  }

  function discard() {
    const proceed = pendingLeave;
    setPendingLeave(null);
    setNavGuard(null);
    proceed?.();
  }

  useShortcut("mod+s", () => void save());

  return (
    <div
      className="flex min-h-0 flex-1 flex-col"
      onKeyDown={(e) => {
        if (e.key === "Escape") {
          e.preventDefault();
          cancel();
        }
      }}
    >
      <div className="flex h-14 shrink-0 items-center gap-2 px-3 md:h-12 md:px-4">
        <div className="flex min-w-0 flex-1 items-center gap-2 text-[13px] text-muted-foreground">
          {dirty && <span className="size-1.5 shrink-0 rounded-full bg-brand" aria-label="Unsaved changes" />}
          <span className="truncate">{isNew ? newPath : note!.path}</span>
        </div>
        <Button variant="ghost" onClick={cancel} disabled={saving} className="h-9 md:h-8">
          Cancel
        </Button>
        <Tooltip>
          <TooltipTrigger asChild>
            <Button onClick={() => void save()} disabled={saving || (!dirty && !isNew)} className="h-9 px-4 md:h-8">
              {saving ? "Saving..." : isNew ? "Create" : "Save"}
            </Button>
          </TooltipTrigger>
          <TooltipContent side="bottom">{isMac() ? "Cmd S" : "Ctrl S"}</TooltipContent>
        </Tooltip>
      </div>

      <div className="min-h-0 flex-1 overflow-y-auto">
        <div className="mx-auto w-full max-w-[720px] px-5 pt-4 pb-24 md:px-10 md:pt-8 md:pb-16">
          <Textarea
            ref={titleRef}
            value={title}
            onChange={(e) => setTitle(e.target.value.replace(/\n/g, " "))}
            onKeyDown={(e) => {
              if (e.key === "Enter") {
                e.preventDefault();
                bodyRef.current?.focus();
              }
            }}
            rows={1}
            placeholder="Title"
            aria-label="Title"
            className="field-sizing-content min-h-0 resize-none rounded-none border-0 bg-transparent p-0 text-3xl leading-tight font-semibold tracking-tight shadow-none focus-visible:ring-0 md:text-4xl dark:bg-transparent"
          />
          {isNew && (
            <div className="mt-4 flex items-center gap-3">
              <label htmlFor="note-folder" className="text-[13px] text-muted-foreground">
                Folder
              </label>
              <Input
                id="note-folder"
                list="note-folders"
                value={folder}
                onChange={(e) => setFolder(e.target.value)}
                placeholder="inbox"
                className="h-8 max-w-[240px] border-transparent bg-raised text-[13px]"
              />
              <datalist id="note-folders">
                {folders.map((f) => (
                  <option key={f} value={f} />
                ))}
              </datalist>
            </div>
          )}
          {problem && (
            <p role="alert" className="mt-3 flex items-center gap-2 text-sm text-[#f4a493]">
              <span aria-hidden="true" className="size-1.5 rounded-full bg-[#f0604f]" />
              {problem}
            </p>
          )}
          <Textarea
            ref={bodyRef}
            value={body}
            onChange={(e) => setBody(e.target.value)}
            placeholder="Write in Markdown"
            aria-label="Note body"
            className={cn(
              "field-sizing-content mt-6 min-h-[50vh] resize-none rounded-none border-0 bg-transparent p-0 text-[15px] leading-7 text-[#d6d6da] shadow-none focus-visible:ring-0 md:text-[15.5px] dark:bg-transparent",
            )}
          />
        </div>
      </div>
      <AlertDialog open={pendingLeave !== null} onOpenChange={(o) => !o && setPendingLeave(null)}>
        <AlertDialogContent className="sm:max-w-md">
          <AlertDialogHeader>
            <AlertDialogTitle>Discard unsaved changes?</AlertDialogTitle>
            <AlertDialogDescription className="break-all">{isNew ? newPath : note!.path}</AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Keep editing</AlertDialogCancel>
            <AlertDialogAction variant="destructive" onClick={discard}>
              Discard
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}
