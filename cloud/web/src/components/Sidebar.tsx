import * as React from "react";
import {
  Graph,
  MagnifyingGlass,
  NotePencil,
  Plus,
  SidebarSimple,
  Sparkle,
  X,
} from "@phosphor-icons/react";
import { AgentAvatar } from "@/components/AgentAvatar";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import type { PortalNote } from "@/lib/portal-types";
import type { Section } from "@/lib/router";
import { cn } from "@/lib/utils";

const SPACE_ORDER = ["Work", "Personal", "AI memory"];
const PROFILE_PATH = "persona/profile.md";

export function Sidebar({
  notes,
  activePath,
  section,
  query,
  searchOpen,
  searchRef,
  pendingCount: _pendingCount,
  connectedCount: _connectedCount,
  userName,
  userEmail,
  readOnly,
  stubMode,
  setupProgress,
  onOpenOnboarding,
  onSearchOpenChange,
  onQuery,
  onOpenNote,
  onSection,
  onNewNote,
  onCollapse,
  className,
}: {
  notes: PortalNote[];
  activePath: string | null;
  section: Section;
  query: string;
  searchOpen: boolean;
  searchRef?: React.Ref<HTMLInputElement>;
  pendingCount: number;
  connectedCount: number;
  userName?: string;
  userEmail?: string;
  readOnly?: boolean;
  stubMode?: boolean;
  setupProgress?: { done: number; total: number } | null;
  onOpenOnboarding?: () => void;
  onSearchOpenChange: (open: boolean) => void;
  onQuery: (q: string) => void;
  onOpenNote: (path: string) => void;
  onSection: (s: Section) => void;
  onNewNote: (template: "blank" | "meeting", opts?: { parentPath?: string; folder?: string }) => void;
  onCollapse?: () => void;
  className?: string;
}) {
  const [expandedPages, setExpandedPages] = React.useState<Set<string>>(
    () =>
      new Set([
        "work/memtwig-cloud.md",
        "projects/memtwig-cloud-launch.md",
        "clients/acme.md",
        "personal/2027-focus.md",
      ]),
  );
  const [collapsedSpaces, setCollapsedSpaces] = React.useState<Set<string>>(() => new Set());

  const childrenByParent = React.useMemo(() => {
    const map = new Map<string, PortalNote[]>();
    for (const n of notes) {
      if (!n.parentPath) continue;
      const list = map.get(n.parentPath) ?? [];
      list.push(n);
      map.set(n.parentPath, list);
    }
    for (const list of map.values()) {
      list.sort((a, b) => b.updatedOrder - a.updatedOrder);
    }
    return map;
  }, [notes]);

  const trimmedQuery = query.trim().toLowerCase();
  const isSearching = trimmedQuery.length > 0;

  const matchingPaths = React.useMemo(() => {
    const matched = new Set<string>();
    const byPath = new Map(notes.map((n) => [n.path, n]));

    for (const n of notes) {
      const ok =
        !trimmedQuery ||
        n.title.toLowerCase().includes(trimmedQuery) ||
        n.path.toLowerCase().includes(trimmedQuery) ||
        (n.excerpt ?? "").toLowerCase().includes(trimmedQuery) ||
        n.content.toLowerCase().includes(trimmedQuery);
      if (ok) {
        matched.add(n.path);
        let cur = n.parentPath;
        while (cur && byPath.has(cur)) {
          matched.add(cur);
          cur = byPath.get(cur)?.parentPath;
        }
      }
    }
    return matched;
  }, [notes, trimmedQuery]);

  const spaces = React.useMemo(() => {
    const map = new Map<string, PortalNote[]>();
    for (const n of notes) {
      if (n.parentPath) continue;
      if (!matchingPaths.has(n.path)) continue;
      const list = map.get(n.folder) ?? [];
      list.push(n);
      map.set(n.folder, list);
    }
    for (const list of map.values()) {
      // Pin the canonical profile note first; everything else by recency.
      list.sort(
        (a, b) =>
          Number(b.path === PROFILE_PATH) - Number(a.path === PROFILE_PATH) || b.updatedOrder - a.updatedOrder,
      );
    }
    return [...map.entries()].sort(([a], [b]) => {
      const ia = SPACE_ORDER.indexOf(a);
      const ib = SPACE_ORDER.indexOf(b);
      if (ia !== -1 && ib !== -1) return ia - ib;
      if (ia !== -1) return -1;
      if (ib !== -1) return 1;
      return a.localeCompare(b);
    });
  }, [notes, matchingPaths]);

  const togglePage = (path: string) => {
    setExpandedPages((prev) => {
      const next = new Set(prev);
      if (next.has(path)) next.delete(path);
      else next.add(path);
      return next;
    });
  };

  const toggleSpace = (space: string) => {
    setCollapsedSpaces((prev) => {
      const next = new Set(prev);
      if (next.has(space)) next.delete(space);
      else next.add(space);
      return next;
    });
  };

  const handleAddChild = (parent: PortalNote) => {
    setExpandedPages((prev) => new Set(prev).add(parent.path));
    onNewNote("blank", { parentPath: parent.path, folder: parent.folder });
  };

  const inContext = notes.filter((n) => n.inAiContext).length;

  function renderNode(note: PortalNote, depth: number, isFirst: boolean, isLast: boolean) {
    const children = (childrenByParent.get(note.path) ?? []).filter((c) => matchingPaths.has(c.path));
    const hasChildren = children.length > 0;
    const isExpanded = isSearching || expandedPages.has(note.path);
    const active = section === "notes" && note.path === activePath;
    const isAi = note.source !== "you";

    return (
      <li key={note.path} className={cn("relative", depth > 0 && "pl-3.5")}>
        {depth > 0 && (
          <>
            {!isLast ? (
              <>
                <span
                  aria-hidden="true"
                  className={cn(
                    "pointer-events-none absolute bottom-0 left-0 w-px bg-[var(--tree-line)]",
                    isFirst ? "-top-1" : "top-0",
                  )}
                />
                <svg
                  aria-hidden="true"
                  width="13"
                  height="10"
                  viewBox="0 0 13 10"
                  fill="none"
                  className="pointer-events-none absolute top-[9px] left-0 overflow-visible"
                >
                  <path
                    d="M 0.5 0 Q 0.5 7.5 7.5 7.5 L 12.5 7.5"
                    stroke="var(--tree-line)"
                    strokeWidth="1"
                  />
                </svg>
              </>
            ) : (
              <svg
                aria-hidden="true"
                width="13"
                height={isFirst ? 21 : 17}
                viewBox={`0 0 13 ${isFirst ? 21 : 17}`}
                fill="none"
                className={cn(
                  "pointer-events-none absolute left-0 overflow-visible",
                  isFirst ? "-top-1" : "top-0",
                )}
              >
                <path
                  d={
                    isFirst
                      ? "M 0.5 0 L 0.5 13 Q 0.5 20.5 7.5 20.5 L 12.5 20.5"
                      : "M 0.5 0 L 0.5 9 Q 0.5 16.5 7.5 16.5 L 12.5 16.5"
                  }
                  stroke="var(--tree-line)"
                  strokeWidth="1"
                />
              </svg>
            )}
          </>
        )}

        <div
          className={cn(
            "group relative flex h-8 items-center rounded-md pr-1 pl-2 text-[0.8125rem] transition-all",
            active ? "nav-pill-active text-foreground" : "text-foreground/85 hover:bg-hover hover:text-foreground",
          )}
        >
          <Button
            variant="ghost"
            aria-current={active ? "page" : undefined}
            onClick={() => {
              if (hasChildren && active) togglePage(note.path);
              else {
                if (hasChildren && !isExpanded) togglePage(note.path);
                onOpenNote(note.path);
              }
            }}
            className="h-8 min-w-0 flex-1 justify-start gap-2 rounded-none bg-transparent px-0 text-left text-[0.8125rem] font-normal text-inherit hover:bg-transparent dark:hover:bg-transparent"
          >
            {isAi && <AgentAvatar agent={note.source as Exclude<typeof note.source, "you">} size="xs" />}
            <span className={cn("min-w-0 flex-1 truncate", !note.title && "text-faint")}>
              {note.title || "Untitled"}
            </span>
            {note.path === PROFILE_PATH && (
              <span className="shrink-0 rounded-full bg-black/[0.06] px-1.5 py-px text-[0.6875rem] leading-4 text-faint dark:bg-white/[0.08]">
                Profile
              </span>
            )}
          </Button>

          <div className="flex shrink-0 items-center gap-1">
            {hasChildren && !isExpanded ? (
              <span className="tabular inline-flex size-5 items-center justify-center rounded-full bg-black/[0.06] text-[0.6875rem] text-faint group-hover:hidden dark:bg-white/[0.08]">
                {children.length}
              </span>
            ) : !note.inAiContext ? (
              <span className="px-1 text-xs text-faint group-hover:hidden">Off</span>
            ) : null}
            {!isAi && !readOnly && (
              <Button
                variant="ghost"
                size="icon-xs"
                aria-label={`Add page inside ${note.title || "note"}`}
                onClick={() => handleAddChild(note)}
                className="size-6 rounded-xs text-faint opacity-0 transition-opacity hover:bg-hover hover:text-foreground group-hover:opacity-100 focus-visible:opacity-100"
              >
                <Plus className="size-3.5" />
              </Button>
            )}
          </div>
        </div>

        {hasChildren && isExpanded && (
          <ul className="relative ml-[14px] flex flex-col">
            {children.map((child, idx) => renderNode(child, depth + 1, idx === 0, idx === children.length - 1))}
          </ul>
        )}
      </li>
    );
  }

  return (
    <aside aria-label="Workspace" className={cn("flex h-full min-h-0 flex-col", className)}>
      {/* Profile header inspired by ref 6 */}
      <div className="flex h-14 shrink-0 items-center justify-between gap-2 pr-2 pl-3.5">
        <button
          type="button"
          onClick={() => onSection("account")}
          className="flex min-w-0 items-center gap-2.5 rounded-md py-1 pr-2 text-left transition-colors hover:bg-hover"
        >
          <span className="flex size-7 shrink-0 items-center justify-center rounded-full bg-[#14783a] text-xs font-medium text-white shadow-[inset_0_1px_0_rgb(255_255_255/0.25)]">
            {(userName?.trim()[0] || userEmail?.trim()[0] || "M").toUpperCase()}
          </span>
          <div className="min-w-0">
            <p className="truncate text-[0.875rem] font-medium leading-tight text-foreground">
              {userName?.trim() || userEmail?.split("@")[0] || "Workspace"}
            </p>
            <p className="tabular truncate text-[0.6875rem] text-muted-foreground">
              {readOnly ? "Read-only" : stubMode ? "Staging" : `${inContext} notes`}
            </p>
          </div>
        </button>
        <div className="flex items-center gap-0.5">
          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                variant="ghost"
                size="icon-sm"
                aria-label="New note"
                disabled={readOnly}
                onClick={() => onNewNote("blank")}
                className="text-muted-foreground hover:bg-hover hover:text-foreground dark:hover:bg-hover"
              >
                <NotePencil className="size-[17px]" />
              </Button>
            </TooltipTrigger>
            <TooltipContent side="bottom">
              New note <span className="opacity-60">⌘N</span>
            </TooltipContent>
          </Tooltip>
          {onCollapse && (
            <Tooltip>
              <TooltipTrigger asChild>
                <Button
                  variant="ghost"
                  size="icon-sm"
                  aria-label="Hide sidebar"
                  onClick={onCollapse}
                  className="text-muted-foreground hover:bg-hover hover:text-foreground dark:hover:bg-hover"
                >
                  <SidebarSimple className="size-[17px]" />
                </Button>
              </TooltipTrigger>
              <TooltipContent side="bottom">
                Hide sidebar <span className="opacity-60">⌘\</span>
              </TooltipContent>
            </Tooltip>
          )}
        </div>
      </div>

      {/* Recessed search bar + mobile section shortcuts */}
      <div className="flex shrink-0 flex-col gap-1.5 px-3 pt-1">
        <div className="relative">
          <MagnifyingGlass
            aria-hidden="true"
            className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-faint"
          />
          <Input
            ref={searchRef}
            type="search"
            value={query}
            onFocus={() => onSearchOpenChange(true)}
            onChange={(e) => {
              onQuery(e.target.value);
              if (section !== "notes") onSection("notes");
            }}
            onKeyDown={(e) => {
              if (e.key === "Escape") {
                onQuery("");
                onSearchOpenChange(false);
                e.currentTarget.blur();
              }
            }}
            placeholder="Search"
            aria-label="Search notes"
            className="h-8 rounded-md border border-border bg-black/[0.03] pr-8 pl-8 text-[0.8125rem] shadow-none placeholder:text-faint focus-visible:border-ring/50 focus-visible:bg-background md:text-[0.8125rem] dark:bg-white/[0.035] dark:focus-visible:bg-white/[0.06] [&::-webkit-search-cancel-button]:hidden"
          />
          {isSearching || searchOpen ? (
            <Button
              variant="ghost"
              size="icon-xs"
              aria-label="Clear search"
              onClick={() => {
                onQuery("");
                onSearchOpenChange(false);
              }}
              className="absolute top-1/2 right-1.5 size-5 -translate-y-1/2 rounded-xs text-faint hover:bg-transparent hover:text-foreground"
            >
              <X className="size-3.5" />
            </Button>
          ) : (
            <span className="pointer-events-none absolute top-1/2 right-2.5 -translate-y-1/2 text-[0.6875rem] text-faint">
              ⌘K
            </span>
          )}
        </div>

        {/* Mobile-only section links (desktop uses the floating dark AppRail) */}
        <nav aria-label="Mobile sections" className="grid grid-cols-4 gap-1 pt-0.5 md:hidden">
          <Button
            variant="ghost"
            size="sm"
            aria-current={section === "graph" ? "page" : undefined}
            onClick={() => onSection("graph")}
            className={cn(
              "h-8 justify-center gap-1 rounded-md px-1.5 text-xs font-normal text-muted-foreground",
              section === "graph" && "nav-pill-active text-foreground",
            )}
          >
            <Graph className="size-3.5" />
            <span>Graph</span>
          </Button>
          <Button
            variant="ghost"
            size="sm"
            aria-current={section === "curator" ? "page" : undefined}
            onClick={() => onSection("curator")}
            className={cn(
              "h-8 justify-center gap-1 rounded-md px-1.5 text-xs font-normal text-muted-foreground",
              section === "curator" && "nav-pill-active text-foreground",
            )}
          >
            <Sparkle className="size-3.5" />
            <span>Curator</span>
          </Button>
          <Button
            variant="ghost"
            size="sm"
            aria-current={section === "connect" ? "page" : undefined}
            onClick={() => onSection("connect")}
            className={cn(
              "h-8 justify-center gap-1 rounded-md px-1.5 text-xs font-normal text-muted-foreground",
              section === "connect" && "nav-pill-active text-foreground",
            )}
          >
            <span>Connect</span>
          </Button>
          <Button
            variant="ghost"
            size="sm"
            aria-current={section === "account" ? "page" : undefined}
            onClick={() => onSection("account")}
            className={cn(
              "h-8 justify-center gap-1 rounded-md px-1.5 text-xs font-normal text-muted-foreground",
              section === "account" && "nav-pill-active text-foreground",
            )}
          >
            <span>Account</span>
          </Button>
        </nav>
      </div>

      <div className="scroll-thin mt-2 min-h-0 flex-1 overflow-y-auto px-2.5 pb-3">
        {spaces.length === 0 && (
          <p className="px-2.5 py-6 text-[0.8125rem] text-muted-foreground">No matches</p>
        )}
        {spaces.map(([space, roots]) => {
          const isOpen = isSearching || !collapsedSpaces.has(space);
          const isAiSpace = space === "AI memory";
          return (
            <section key={space} aria-label={space} className="pt-3.5 first:pt-1.5">
              <div className="group flex items-center justify-between px-1 pb-1">
                <Button
                  variant="ghost"
                  size="sm"
                  onClick={() => toggleSpace(space)}
                  className="h-6 rounded-xs px-1.5 text-xs font-medium text-faint hover:bg-transparent hover:text-muted-foreground"
                >
                  <span>{space}</span>
                </Button>
                {!isAiSpace && !readOnly && (
                  <Button
                    variant="ghost"
                    size="icon-xs"
                    aria-label={`New page in ${space}`}
                    onClick={() => onNewNote("blank", { folder: space })}
                    className="size-6 rounded-xs text-faint opacity-0 transition-opacity hover:bg-hover hover:text-foreground group-hover:opacity-100 focus-visible:opacity-100"
                  >
                    <Plus className="size-3.5" />
                  </Button>
                )}
              </div>
              {isOpen && (
                <ul className="flex flex-col gap-px">
                  {roots.map((root, idx) => renderNode(root, 0, idx === 0, idx === roots.length - 1))}
                </ul>
              )}
            </section>
          );
        })}
      </div>

      {setupProgress && onOpenOnboarding && (
        <div className="shrink-0 px-3 pb-3">
          <Button
            variant="ghost"
            onClick={onOpenOnboarding}
            className="h-auto w-full flex-col items-stretch gap-1.5 rounded-lg border border-border bg-background/70 px-3 py-2.5 text-left font-normal hover:bg-background dark:bg-white/[0.03] dark:hover:bg-white/[0.06]"
          >
            <div className="flex items-center justify-between gap-2 text-xs">
              <span className="font-medium text-foreground">Finish setup</span>
              <span className="tabular text-faint">
                {setupProgress.done}/{setupProgress.total}
              </span>
            </div>
            <div aria-hidden="true" className="h-1 w-full overflow-hidden rounded-full bg-secondary">
              <div
                className="h-full origin-left rounded-full bg-brand transition-transform duration-300"
                style={{ transform: `scaleX(${Math.max(0.15, setupProgress.done / setupProgress.total)})` }}
              />
            </div>
          </Button>
        </div>
      )}
    </aside>
  );
}
