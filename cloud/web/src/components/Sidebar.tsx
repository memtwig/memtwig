import * as React from "react";
import {
  CaretRight,
  DotsThree,
  FileText,
  Graph,
  MagnifyingGlass,
  NotePencil,
  PencilSimple,
  Plus,
  PlugsConnected,
  SidebarSimple,
  Sparkle,
  UserCircle,
  Trash,
  X,
} from "@phosphor-icons/react";
import { AgentAvatar } from "@/components/AgentAvatar";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Input } from "@/components/ui/input";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { filterTree, PROFILE_PATH, type TreeNode, type TreeSpace, type TreeState } from "@/lib/note-tree";
import type { PortalNote } from "@/lib/portal-types";
import type { Section } from "@/lib/router";
import { cn } from "@/lib/utils";

/** Row geometry, shared by the rows and the reddit-style connectors so the curves land on the carets. */
const ROW_H = 36;
const ROW_MID = ROW_H / 2;
/** Child list offset: puts the connector line under the parent caret's centre. */
const LINE_X = 15;
/** Horizontal run of the connector curve before it reaches the child row. */
const CHILD_INSET = 10;
/** Gap between the parent row (and its hover box) and the start of the first child's line. */
const FIRST_GAP = 3;
const CURVE_R = 5;
/** Stroke width shared with the other sidebar outlines: one device pixel on high-density screens. */
const HAIRLINE = typeof window !== "undefined" && window.devicePixelRatio >= 2 ? 0.5 : 1;
/** Centre of a HAIRLINE stroke, so it lands on whole device pixels. */
const H = HAIRLINE / 2;
/** Space left between the connector tip and the child row, so it never touches a hover or active box. */
const TIP_GAP = 3;

export type SidebarActions = {
  onNewChild: (node: TreeNode) => void;
  onRename: (node: TreeNode) => void;
  onDelete: (node: TreeNode) => void;
  /** Re-parent a note (with its sub-notes) under `target`. */
  onMove: (path: string, target: TreeNode) => void;
  onNewInSpace: (space: TreeSpace) => void;
};

export function Sidebar({
  notes,
  spaces,
  tree,
  actions,
  activePath,
  section,
  query,
  searchOpen,
  searchRef,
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
  spaces: TreeSpace[];
  tree: TreeState;
  actions: SidebarActions;
  activePath: string | null;
  section: Section;
  query: string;
  searchOpen: boolean;
  searchRef?: React.Ref<HTMLInputElement>;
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
  onNewNote: () => void;
  onCollapse?: () => void;
  className?: string;
}) {
  const trimmedQuery = query.trim().toLowerCase();
  const isSearching = trimmedQuery.length > 0;

  const visibleSpaces = React.useMemo(() => {
    if (!trimmedQuery) return spaces;
    return filterTree(spaces, (node) => {
      const n = node.note;
      if (!n) return node.label.toLowerCase().includes(trimmedQuery) || node.dir.toLowerCase().includes(trimmedQuery);
      return (
        n.title.toLowerCase().includes(trimmedQuery) ||
        n.path.toLowerCase().includes(trimmedQuery) ||
        (n.excerpt ?? "").toLowerCase().includes(trimmedQuery) ||
        n.content.toLowerCase().includes(trimmedQuery)
      );
    });
  }, [spaces, trimmedQuery]);

  const inContext = notes.filter((n) => n.inAiContext).length;

  // Drag a note onto another note or folder to nest it there.
  const [dragPath, setDragPath] = React.useState<string | null>(null);
  const [dropId, setDropId] = React.useState<string | null>(null);
  const canDropOn = (target: TreeNode) => {
    if (!dragPath || readOnly) return false;
    if (target.note && target.note.source !== "you") return false;
    const stem = dragPath.replace(/\.md$/, "");
    const currentDir = dragPath.includes("/") ? dragPath.slice(0, dragPath.lastIndexOf("/")) : "";
    return target.id !== dragPath && target.dir !== stem && !target.dir.startsWith(`${stem}/`) && target.dir !== currentDir;
  };

  function renderNode(node: TreeNode, depth: number, isFirst: boolean, isLast: boolean) {
    const note = node.note;
    const hasChildren = node.children.length > 0;
    const isExpanded = hasChildren && (isSearching || tree.expanded.has(node.id));
    const active = section === "notes" && note !== null && note.path === activePath;
    const isAi = note !== null && note.source !== "you";
    const canAddChild = !readOnly && !isAi;
    const canEdit = !readOnly && note !== null;
    const draggable = canEdit && !isAi && note !== null && note.path !== PROFILE_PATH && !isSearching;
    const isDropTarget = dropId === node.id;
    const label = note ? note.title || "Untitled" : node.label;

    const lineTop = isFirst ? FIRST_GAP : 0;
    const curveY = ROW_MID;

    return (
      <li key={node.id} role="treeitem" aria-expanded={hasChildren ? isExpanded : undefined} className="relative" style={depth > 0 ? { paddingLeft: CHILD_INSET } : undefined}>
        {depth > 0 && (
          <>
            {!isLast && (
              <span
                aria-hidden="true"
                className="pointer-events-none absolute bottom-0 left-0 bg-[var(--tree-line)]"
                style={{ top: lineTop, width: HAIRLINE }}
              />
            )}
            <svg
              aria-hidden="true"
              width={CHILD_INSET}
              height={curveY + 1}
              viewBox={`0 0 ${CHILD_INSET} ${curveY + 1}`}
              fill="none"
              className="pointer-events-none absolute top-0 left-0 overflow-visible"
            >
              <path
                d={`M ${H} ${isLast ? lineTop : curveY - CURVE_R} L ${H} ${curveY - CURVE_R} Q ${H} ${curveY - H} ${CURVE_R + H} ${curveY - H} L ${CHILD_INSET - TIP_GAP} ${curveY - H}`}
                stroke="var(--tree-line)"
                strokeWidth={HAIRLINE}
              />
            </svg>
          </>
        )}

        <div
          draggable={draggable}
          onDragStart={(e) => {
            if (!note) return;
            e.dataTransfer.effectAllowed = "move";
            e.dataTransfer.setData("text/plain", note.path);
            setDragPath(note.path);
          }}
          onDragEnd={() => {
            setDragPath(null);
            setDropId(null);
          }}
          onDragOver={(e) => {
            if (!canDropOn(node)) return;
            e.preventDefault();
            e.dataTransfer.dropEffect = "move";
            if (dropId !== node.id) setDropId(node.id);
          }}
          onDragLeave={(e) => {
            if (!e.currentTarget.contains(e.relatedTarget as Node | null)) setDropId((id) => (id === node.id ? null : id));
          }}
          onDrop={(e) => {
            e.preventDefault();
            const from = dragPath;
            setDragPath(null);
            setDropId(null);
            if (from && canDropOn(node)) actions.onMove(from, node);
          }}
          className={cn(
            "group/row relative flex items-center gap-2 rounded-md pr-1 pl-1.5 text-[0.875rem] transition-colors",
            active ? "nav-pill-active text-foreground" : "text-foreground/85 hover:bg-hover hover:text-foreground",
            isDropTarget && "drop-target",
            dragPath === note?.path && "opacity-50",
          )}
          style={{ height: ROW_H }}
        >
          {hasChildren ? (
            <button
              type="button"
              aria-label={isExpanded ? `Collapse ${label}` : `Expand ${label}`}
              onClick={() => tree.toggleNode(node.id)}
              className="-mx-1 flex size-[26px] shrink-0 items-center justify-center rounded-xs text-faint transition-colors hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
            >
              <CaretRight
                weight="bold"
                className={cn(
                  "size-4 transition-transform duration-150 motion-reduce:transition-none",
                  isExpanded && "rotate-90",
                )}
              />
            </button>
          ) : null}

          <button
            type="button"
            aria-current={active ? "page" : undefined}
            onClick={() => {
              if (note) onOpenNote(note.path);
              else tree.toggleNode(node.id);
            }}
            className="flex h-full min-w-0 flex-1 items-center gap-2 text-left outline-none focus-visible:underline"
          >
            {/* Branches lead with their caret; leaves lead with their icon, so labels line up. */}
            {hasChildren ? null : isAi ? (
              <AgentAvatar agent={note!.source as Exclude<PortalNote["source"], "you">} size="xs" />
            ) : (
              <FileText aria-hidden="true" className={cn("size-[18px] shrink-0", active ? "text-foreground/70" : "text-faint")} />
            )}
            <span className={cn("min-w-0 flex-1 truncate", note && !note.title && "text-faint")}>{label}</span>
            {node.id === PROFILE_PATH && label.trim().toLowerCase() !== "profile" && (
              <span className="shrink-0 rounded-full bg-black/[0.06] px-1.5 py-px text-[0.75rem] leading-4 text-faint dark:bg-white/[0.08]">
                Profile
              </span>
            )}
            {note && !note.inAiContext && <span className="shrink-0 px-1 text-xs text-faint">Off</span>}
          </button>

          {hasChildren && (
            <span
              aria-label={`${node.children.length} inside`}
              className="tabular inline-flex h-5 min-w-5 shrink-0 items-center justify-center rounded-md bg-black/[0.05] px-1.5 text-[0.75rem] text-muted-foreground group-hover/row:hidden group-has-[:focus-visible]/row:hidden dark:bg-white/[0.07]"
            >
              {node.children.length}
            </span>
          )}

          {(canAddChild || canEdit) && (
            <div
              className={cn(
                "hidden shrink-0 items-center group-hover/row:flex group-has-[:focus-visible]/row:flex has-[[data-state=open]]:flex [@media(hover:none)]:flex",
                active && !hasChildren && "flex",
              )}
            >
              <RowMenu node={node} label={label} canAddChild={canAddChild} canEdit={canEdit} actions={actions} />
              {canAddChild && (
                <Tooltip>
                  <TooltipTrigger asChild>
                    <Button
                      variant="ghost"
                      size="icon-xs"
                      aria-label={`New sub-note in ${label}`}
                      onClick={() => {
                        tree.expandNodes([node.id]);
                        actions.onNewChild(node);
                      }}
                      className="size-6 rounded-xs text-muted-foreground hover:bg-hover hover:text-foreground"
                    >
                      <Plus className="size-4" />
                    </Button>
                  </TooltipTrigger>
                  <TooltipContent side="bottom">New sub-note</TooltipContent>
                </Tooltip>
              )}
            </div>
          )}
        </div>

        {isExpanded && (
          <ul role="group" className="relative flex flex-col" style={{ marginLeft: LINE_X }}>
            {node.children.map((child, idx) => renderNode(child, depth + 1, idx === 0, idx === node.children.length - 1))}
          </ul>
        )}
      </li>
    );
  }

  return (
    <aside aria-label="Workspace" className={cn("flex h-full min-h-0 flex-col", className)}>
      <div className="flex h-16 shrink-0 items-center justify-between gap-2 pr-2.5 pl-4">
        <button
          type="button"
          onClick={() => onSection("account")}
          className="flex min-w-0 items-center gap-2.5 rounded-md py-1 pr-2 text-left transition-colors hover:bg-hover"
        >
          <span className="flex size-8 shrink-0 items-center justify-center rounded-full bg-[#1b2636] text-[0.8125rem] font-medium text-white shadow-[inset_0_1px_0_rgb(255_255_255/0.25)]">
            {(userName?.trim()[0] || userEmail?.trim()[0] || "M").toUpperCase()}
          </span>
          <div className="min-w-0">
            <p className="truncate text-[0.9375rem] font-medium leading-tight text-foreground">
              {userName?.trim() || userEmail?.split("@")[0] || "Workspace"}
            </p>
            <p className="tabular truncate text-[0.75rem] text-muted-foreground">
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
                onClick={onNewNote}
                className="text-muted-foreground hover:bg-hover hover:text-foreground dark:hover:bg-hover"
              >
                <NotePencil className="size-5" />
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
                  <SidebarSimple className="size-5" />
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
            className="pointer-events-none absolute top-1/2 left-3 size-[17px] -translate-y-1/2 text-faint"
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
            className="hairline-field h-9 rounded-md border-0 bg-black/[0.03] pr-9 pl-9 text-[0.875rem] shadow-none placeholder:text-faint focus-visible:bg-background md:text-[0.875rem] dark:bg-white/[0.035] dark:focus-visible:bg-white/[0.06] [&::-webkit-search-cancel-button]:hidden"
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
              className="absolute top-1/2 right-1.5 size-6 -translate-y-1/2 rounded-xs text-faint hover:bg-transparent hover:text-foreground"
            >
              <X className="size-3.5" />
            </Button>
          ) : (
            <span className="pointer-events-none absolute top-1/2 right-3 -translate-y-1/2 text-[0.75rem] text-faint">
              ⌘K
            </span>
          )}
        </div>

        {/* Mobile-only section links (desktop uses the floating dark AppRail) */}
        <nav aria-label="Mobile sections" className="grid grid-cols-4 gap-1 pt-0.5 md:hidden">
          {(
            [
              ["graph", "Graph", Graph],
              ["curator", "Curator", Sparkle],
              ["connect", "Connect", PlugsConnected],
              ["account", "Account", UserCircle],
            ] as const
          ).map(([key, text, Icon]) => (
            <Button
              key={key}
              variant="ghost"
              size="sm"
              aria-current={section === key ? "page" : undefined}
              onClick={() => onSection(key)}
              className={cn(
                "h-auto flex-col justify-center gap-1 rounded-md px-1 py-2 text-[0.75rem] font-normal text-muted-foreground",
                section === key && "nav-pill-active text-foreground",
              )}
            >
              <Icon className="size-5" />
              <span>{text}</span>
            </Button>
          ))}
        </nav>
      </div>

      <div className="scroll-thin mt-2 min-h-0 flex-1 overflow-y-auto px-2.5 pb-4">
        {visibleSpaces.length === 0 && (
          <p className="px-3 py-6 text-[0.875rem] text-muted-foreground">No matches</p>
        )}
        {visibleSpaces.map((space) => {
          const isOpen = isSearching || !tree.collapsedSpaces.has(space.name);
          const isAiSpace = space.name === "AI memory";
          return (
            <section key={space.name} aria-label={space.name} className="pt-4 first:pt-1.5">
              <div className="flex h-8 items-center gap-1 pr-1 pl-1.5">
                <button
                  type="button"
                  aria-expanded={isOpen}
                  onClick={() => tree.toggleSpace(space.name)}
                  className="flex h-full min-w-0 flex-1 items-center gap-2 rounded-md text-left text-[0.8125rem] font-medium text-muted-foreground transition-colors hover:text-foreground"
                >
                  <span className="flex size-[18px] shrink-0 items-center justify-center text-faint">
                    <CaretRight
                      weight="bold"
                      className={cn("size-3.5 transition-transform duration-150 motion-reduce:transition-none", isOpen && "rotate-90")}
                    />
                  </span>
                  <span className="truncate">{space.name}</span>
                  <span className="tabular ml-1 text-[0.75rem] font-normal text-faint">{space.total}</span>
                </button>
                {!isAiSpace && !readOnly && (
                  <Tooltip>
                    <TooltipTrigger asChild>
                      <Button
                        variant="ghost"
                        size="icon-xs"
                        aria-label={`New note in ${space.name}`}
                        onClick={() => actions.onNewInSpace(space)}
                        className="size-6 rounded-xs text-muted-foreground hover:bg-hover hover:text-foreground"
                      >
                        <Plus className="size-4" />
                      </Button>
                    </TooltipTrigger>
                    <TooltipContent side="bottom">New note in {space.name}</TooltipContent>
                  </Tooltip>
                )}
              </div>
              {isOpen && (
                <ul role="tree" aria-label={space.name} className="flex flex-col">
                  {space.roots.map((root, idx) => renderNode(root, 0, idx === 0, idx === space.roots.length - 1))}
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
            <div className="flex items-center justify-between gap-2 text-[0.8125rem]">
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

function RowMenu({
  node,
  label,
  canAddChild,
  canEdit,
  actions,
}: {
  node: TreeNode;
  label: string;
  canAddChild: boolean;
  canEdit: boolean;
  actions: SidebarActions;
}) {
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button
          variant="ghost"
          size="icon-xs"
          aria-label={`Actions for ${label}`}
          className="size-6 rounded-xs text-muted-foreground hover:bg-hover hover:text-foreground data-[state=open]:bg-hover data-[state=open]:text-foreground"
        >
          <DotsThree className="size-[18px]" weight="bold" />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="start" side="right" sideOffset={6} className="w-48">
        {canAddChild && (
          <DropdownMenuItem onSelect={() => actions.onNewChild(node)}>
            <Plus className="size-4" />
            New sub-note
          </DropdownMenuItem>
        )}
        {canEdit && (
          <>
            <DropdownMenuItem onSelect={() => actions.onRename(node)}>
              <PencilSimple className="size-4" />
              Rename
            </DropdownMenuItem>
            <DropdownMenuSeparator />
            <DropdownMenuItem variant="destructive" onSelect={() => actions.onDelete(node)}>
              <Trash className="size-4" />
              Delete
            </DropdownMenuItem>
          </>
        )}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
