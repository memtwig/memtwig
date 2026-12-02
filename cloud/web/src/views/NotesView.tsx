import * as React from "react";
import { MagnifyingGlass, Plus, X } from "@phosphor-icons/react";
import { api, type NoteSummary, type SearchResponse } from "@/lib/api";
import { navigate, useLocation } from "@/lib/router";
import { useWorkspace } from "@/lib/workspace";
import { useShortcut } from "@/lib/shortcuts";
import { formatDay } from "@/lib/format";
import { plainPreview, type TitleLookup } from "@/lib/text";
import { cn } from "@/lib/utils";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { NoteDetail } from "@/views/NoteDetail";
import { StatusFlags } from "@/components/Shell";

function useIsDesktop() {
  const query = "(min-width: 768px)";
  return React.useSyncExternalStore(
    (fn) => {
      const mq = window.matchMedia(query);
      mq.addEventListener("change", fn);
      return () => mq.removeEventListener("change", fn);
    },
    () => window.matchMedia(query).matches,
  );
}

export function NotesView() {
  const { notes, readOnly } = useWorkspace();
  const loc = useLocation();
  const isDesktop = useIsDesktop();
  const openPath = loc.params.get("note");
  const isNew = loc.params.get("new") === "1" && !readOnly;
  const list = notes.status === "ready" ? notes.notes : [];

  useShortcut("c", () => !readOnly && navigate("/notes?new=1"));

  // Desktop opens the most recently updated note so the reader is never blank.
  React.useEffect(() => {
    if (!isDesktop || openPath || isNew || list.length === 0) return;
    const latest = [...list].sort((a, b) => (b.updated || "").localeCompare(a.updated || ""))[0];
    navigate(`/notes?note=${encodeURIComponent(latest.path)}`, { replace: true });
  }, [isDesktop, openPath, isNew, list]);

  if (notes.status === "ready" && list.length === 0 && !isNew) {
    return <EmptyVault readOnly={readOnly} />;
  }

  const detailOpen = Boolean(openPath || isNew);

  return (
    <div className="flex h-full min-h-0 md:py-2 md:pr-2">
      <div className="flex min-h-0 min-w-0 flex-1 overflow-hidden bg-background md:rounded-xl md:bg-surface">
        <NoteList className={cn(detailOpen && "hidden md:flex")} activePath={openPath} />
        <section
          className={cn(
            "min-h-0 min-w-0 flex-1 flex-col md:my-1.5 md:mr-1.5 md:rounded-sm md:bg-background",
            detailOpen ? "flex" : "hidden md:flex",
          )}
        >
          {isNew ? (
            <NoteDetail key="__new__" path={null} />
          ) : openPath ? (
            <NoteDetail key={openPath} path={openPath} />
          ) : (
            <div className="flex-1" />
          )}
        </section>
      </div>
    </div>
  );
}

function NoteList({ className, activePath }: { className?: string; activePath: string | null }) {
  const { notes, readOnly } = useWorkspace();
  const [query, setQuery] = React.useState("");
  const [search, setSearch] = React.useState<{ status: "idle" | "loading" | "error" } | { status: "ready"; data: SearchResponse }>({
    status: "idle",
  });
  const inputRef = React.useRef<HTMLInputElement>(null);

  useShortcut("/", () => inputRef.current?.focus());

  React.useEffect(() => {
    const q = query.trim();
    if (!q) {
      setSearch({ status: "idle" });
      return;
    }
    setSearch((s) => (s.status === "ready" ? s : { status: "loading" }));
    let cancelled = false;
    const t = window.setTimeout(async () => {
      try {
        const data = await api.search(q, 30);
        if (!cancelled) setSearch({ status: "ready", data });
      } catch {
        if (!cancelled) setSearch({ status: "error" });
      }
    }, 220);
    return () => {
      cancelled = true;
      window.clearTimeout(t);
    };
  }, [query]);

  const open = (path: string) => navigate(`/notes?note=${encodeURIComponent(path)}`);
  const lookup = useTitleLookup(notes.status === "ready" ? notes.notes : []);

  return (
    <div className={cn("flex min-h-0 w-full shrink-0 flex-col md:w-[320px] lg:w-[340px]", className)}>
      <div className="px-4 pt-5 pb-3 md:px-3 md:pt-4">
        <div className="flex h-9 items-center justify-between gap-3 px-1">
          <h1 className="text-2xl font-semibold tracking-tight md:text-lg">Notes</h1>
          <div className="flex items-center gap-1 md:hidden">
            <StatusFlags compact />
            <Button
              size="icon"
              aria-label="New note"
              disabled={readOnly}
              onClick={() => navigate("/notes?new=1")}
              className="size-10"
            >
              <Plus weight="bold" className="size-5" />
            </Button>
          </div>
        </div>
        <div className="relative mt-3">
          <MagnifyingGlass className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-faint" aria-hidden="true" />
          <Input
            ref={inputRef}
            type="search"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Escape") {
                setQuery("");
                inputRef.current?.blur();
              }
            }}
            placeholder="Search notes"
            aria-label="Search notes"
            className="h-10 border-transparent bg-raised pr-9 pl-9 text-[14px] md:h-9 md:text-[13.5px] [&::-webkit-search-cancel-button]:hidden"
          />
          {query ? (
            <Button
              variant="ghost"
              size="icon-xs"
              aria-label="Clear search"
              onClick={() => setQuery("")}
              className="absolute top-1/2 right-2 -translate-y-1/2 text-muted-foreground"
            >
              <X />
            </Button>
          ) : (
            <kbd className="pointer-events-none absolute top-1/2 right-2.5 hidden -translate-y-1/2 rounded-xs bg-white/[0.06] px-1.5 py-0.5 text-[11px] text-muted-foreground md:block">
              /
            </kbd>
          )}
        </div>
      </div>

      <div className="min-h-0 flex-1 overflow-y-auto px-2 pb-28 md:pb-3">
        {query.trim() ? (
          <SearchResults state={search} activePath={activePath} onOpen={open} titleLookup={lookup} />
        ) : notes.status === "loading" ? (
          <ListSkeleton />
        ) : notes.status === "error" ? (
          <p className="px-3 py-6 text-sm text-muted-foreground">Couldn't load notes.</p>
        ) : (
          <FolderGroups notes={notes.notes} activePath={activePath} onOpen={open} />
        )}
      </div>
    </div>
  );
}

function groupByFolder(notes: NoteSummary[]) {
  const groups = new Map<string, NoteSummary[]>();
  for (const n of notes) {
    const key = n.folder || "";
    const list = groups.get(key) ?? [];
    list.push(n);
    groups.set(key, list);
  }
  return [...groups.entries()]
    .sort(([a], [b]) => (a === "" ? -1 : b === "" ? 1 : a.localeCompare(b)))
    .map(([folder, items]) => ({
      folder,
      items: items.sort((a, b) => (b.updated || "").localeCompare(a.updated || "") || a.title.localeCompare(b.title)),
    }));
}

export function useTitleLookup(notes: NoteSummary[]): TitleLookup {
  return React.useMemo(() => {
    const m = new Map<string, string>();
    for (const n of notes) {
      const noExt = n.path.replace(/\.md$/, "").toLowerCase();
      m.set(noExt, n.title);
      const base = noExt.split("/").pop()!;
      if (!m.has(base)) m.set(base, n.title);
    }
    return (t: string) => {
      const k = t.replace(/\.md$/, "").toLowerCase();
      return m.get(k) ?? m.get(k.split("/").pop()!);
    };
  }, [notes]);
}

function FolderGroups({
  notes,
  activePath,
  onOpen,
}: {
  notes: NoteSummary[];
  activePath: string | null;
  onOpen: (p: string) => void;
}) {
  const groups = React.useMemo(() => groupByFolder(notes), [notes]);
  const lookup = useTitleLookup(notes);
  return (
    <div className="space-y-5">
      {groups.map((g) => (
        <section key={g.folder || "__root"} aria-label={g.folder || "Vault root"}>
          <h2 className="flex items-center justify-between px-3 pb-1.5 text-xs font-medium text-muted-foreground">
            <span className="truncate">{g.folder || "Root"}</span>
            <span className="tabular-nums text-faint">{g.items.length}</span>
          </h2>
          <ul className="space-y-0.5">
            {g.items.map((n) => (
              <li key={n.path}>
                <NoteRow
                  title={n.title || n.path}
                  sub={plainPreview(n.excerpt || "", n.title, lookup)}
                  meta={formatDay(n.updated)}
                  active={n.path === activePath}
                  onClick={() => onOpen(n.path)}
                />
              </li>
            ))}
          </ul>
        </section>
      ))}
    </div>
  );
}

function NoteRow({
  title,
  sub,
  meta,
  active,
  onClick,
}: {
  title: string;
  sub?: string;
  meta?: string;
  active?: boolean;
  onClick: () => void;
}) {
  return (
    <Button
      variant="ghost"
      onClick={onClick}
      aria-current={active ? "true" : undefined}
      className={cn(
        "h-auto w-full flex-col items-stretch gap-0.5 rounded-md px-3 py-2.5 text-left font-normal whitespace-normal hover:bg-white/[0.035] dark:hover:bg-white/[0.035]",
        active && "bg-raised hover:bg-raised dark:hover:bg-raised",
      )}
    >
      <span className="flex items-baseline gap-3">
        <span className={cn("min-w-0 flex-1 truncate text-[14px] font-medium text-foreground/90", active && "text-foreground")}>
          {title}
        </span>
        {meta && <span className="shrink-0 text-xs text-faint tabular-nums">{meta}</span>}
      </span>
      {sub && <span className="line-clamp-1 text-[13px] leading-snug text-muted-foreground">{sub}</span>}
    </Button>
  );
}

function SearchResults({
  state,
  activePath,
  onOpen,
  titleLookup,
}: {
  titleLookup: TitleLookup;
  state: { status: "idle" | "loading" | "error" } | { status: "ready"; data: SearchResponse };
  activePath: string | null;
  onOpen: (p: string) => void;
}) {
  if (state.status !== "ready") {
    return state.status === "error" ? (
      <p className="px-3 py-6 text-sm text-muted-foreground">Search failed. Try again.</p>
    ) : (
      <ListSkeleton rows={4} />
    );
  }
  const { data } = state;
  const lookup = titleLookup;
  return (
    <div>
      {data.warning && (
        <Tooltip>
          <TooltipTrigger asChild>
            <p tabIndex={0} className="mx-3 mb-2 flex w-fit items-center gap-2 text-xs text-muted-foreground outline-none">
              <span className="size-1.5 rounded-full bg-amber-400" aria-hidden="true" />
              Keyword matches only
            </p>
          </TooltipTrigger>
          <TooltipContent side="bottom">Semantic search is unavailable right now</TooltipContent>
        </Tooltip>
      )}
      {data.results.length === 0 ? (
        <p className="px-3 py-6 text-sm text-muted-foreground">No notes match "{data.query}".</p>
      ) : (
        <ul className="space-y-0.5">
          {data.results.map((r) => (
            <li key={r.path}>
              <NoteRow
                title={r.title || r.path}
                sub={plainPreview(r.snippet || "", r.title, lookup) || r.path}
                meta={formatDay(r.updated)}
                active={r.path === activePath}
                onClick={() => onOpen(r.path)}
              />
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

function ListSkeleton({ rows = 7 }: { rows?: number }) {
  return (
    <div className="space-y-1 px-1" aria-busy="true" aria-label="Loading">
      {Array.from({ length: rows }, (_, i) => (
        <div key={i} className="space-y-2 rounded-md px-3 py-3">
          <Skeleton className="h-3.5 w-2/3 bg-raised" />
          <Skeleton className="h-3 w-full bg-raised/70" />
        </div>
      ))}
    </div>
  );
}

function EmptyVault({ readOnly }: { readOnly: boolean }) {
  return (
    <div className="flex h-full min-h-0 md:py-2 md:pr-2">
      <div className="flex flex-1 items-center justify-center bg-background px-6 pb-24 md:rounded-xl md:bg-surface md:pb-0">
        <div className="w-full max-w-sm text-center">
          <h1 className="text-3xl font-semibold tracking-tight md:text-4xl">Your vault is empty</h1>
          <div className="mt-8 flex flex-col items-center gap-3">
            <Button size="lg" className="h-11 px-6 text-[15px]" disabled={readOnly} onClick={() => navigate("/notes?new=1")}>
              Create note
            </Button>
            <Button variant="link" className="text-[14px] text-subtle" onClick={() => navigate("/connect")}>
              Connect Claude or ChatGPT
            </Button>
          </div>
        </div>
      </div>
    </div>
  );
}
