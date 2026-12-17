import * as React from "react";
import {
  ArrowsInLineVertical,
  ArrowsOutLineVertical,
  ClockCountdown,
  Copy,
  Folder,
  FolderOpen,
  FolderPlus,
  FolderSimple,
  FolderSimpleLock,
  FolderSimpleStar,
  FolderSimpleUser,
  Graph,
  LinkSimple,
  MagnifyingGlass,
  NotePencil,
  PencilSimple,
  PlugsConnected,
  Plus,
  SidebarSimple,
  SlidersHorizontal,
  Sparkle,
  Trash,
  UserCircle,
  X,
} from "@phosphor-icons/react";
import { Button } from "@/components/ui/button";
import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuSeparator,
  ContextMenuTrigger,
} from "@/components/ui/context-menu";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Input } from "@/components/ui/input";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import {
  allFolders,
  canDropOnSection,
  canMoveInto,
  dirOf,
  filterNodes,
  isStructuralFolder,
  PERSONAL_NOTES_DIR,
  PRIVATE_DIR,
  sectionDropDir,
  sectionOfPath,
  SORT_LABELS,
  type FolderNode,
  type SectionId,
  type SectionNode,
  type SortMode,
  type TreeNode,
  type TreeState,
} from "@/lib/note-tree";
import type { PortalNote } from "@/lib/portal-types";
import type { Section } from "@/lib/router";
import { cn } from "@/lib/utils";

const ROW_H = 34;
const SECTION_H = 40;
const INDENT = 20;
const PAD = 8;
/** Width of the caret slot; notes reserve it too so names line up, like Obsidian. */
const SLOT = 20;

const SECTION_ICONS = {
  personal: FolderSimpleUser,
  ai: FolderSimpleStar,
  private: FolderSimpleLock,
} as const;

/** File explorer actions, implemented by the Shell (API calls and state). */
export type ExplorerActions = {
  newNote: (dir: string) => void;
  /** Creates folder `name` inside `dir`. */
  createFolder: (dir: string, name: string) => void;
  renameNote: (path: string, title: string) => void;
  renameFolder: (path: string, name: string) => void;
  requestMove: (node: TreeNode) => void;
  requestDelete: (node: TreeNode) => void;
  duplicate: (path: string) => void;
  copyLink: (path: string) => void;
  /** Drag & drop: move a note (path ends in .md) or a folder into folder `dir` ("" = vault root). */
  moveInto: (path: string, dir: string) => void;
};

const foldersAboveDir = (dir: string) => {
  const out: string[] = [];
  for (let d = dirOf(dir); d; d = dirOf(d)) out.unshift(d);
  return out;
};

/** Drop targets are keyed so a section header never collides with a folder of the same name. */
const sectionKey = (id: SectionId) => `section:${id}`;
const folderKey = (path: string) => `folder:${path}`;
const ROOT_KEY = "root";

type ShownSection = Omit<SectionNode, "children"> & {
  children: TreeNode[] | null;
};

const sectionFolders = (sections: SectionNode[]) =>
  sections.flatMap((s) =>
    s.children.filter((c): c is FolderNode => c.kind === "folder").flatMap((c) => allFolders(c)),
  );

export function Sidebar({
  notes,
  sections,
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
  sections: SectionNode[];
  tree: TreeState;
  actions: ExplorerActions;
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
  const isSearching = query.trim().length > 0;
  const shown = React.useMemo(
    () => sections.map((s) => ({ ...s, children: filterNodes(s.children, query) })),
    [sections, query],
  );
  const visible = isSearching ? shown.filter((s) => s.children !== null) : shown;
  const anyExpanded = tree.expanded.size > 0 || tree.sections.size > 0;

  const [renaming, setRenaming] = React.useState<string | null>(null);
  const [dragPath, setDragPath] = React.useState<string | null>(null);
  const [dropTarget, setDropTarget] = React.useState<string | null>(null);

  const editable = !readOnly;
  const isOpen = (f: FolderNode) => isSearching || tree.expanded.has(f.path);

  // New folder, as in Obsidian: a name field appears right away in the target folder;
  // the folder is created once, with that name, on Enter.
  const [creatingIn, setCreatingIn] = React.useState<string | null>(null);
  function newFolderIn(dir: string) {
    tree.expandSection(sectionOfPath(dir));
    if (dir) tree.expandFolders([...foldersAboveDir(dir), dir]);
    setCreatingIn(dir);
  }
  const newFolderRow = (dir: string, depth: number) =>
    creatingIn === dir ? (
      <li key="__new-folder" role="treeitem" aria-expanded={false}>
        <div
          className="flex items-center rounded-md pr-2 text-[0.875rem]"
          style={{ height: ROW_H, paddingLeft: PAD + depth * INDENT }}
        >
          <RenameInput
            initial=""
            placeholder="Folder name"
            onDone={(value) => {
              setCreatingIn(null);
              if (value) actions.createFolder(dir, value);
            }}
          />
        </div>
      </li>
    ) : null;

  /** Drag source handlers for a note or folder row. */
  function dragSource(node: TreeNode) {
    const canDrag = editable && !isSearching && renaming !== node.path && (node.kind === "note" || !isStructuralFolder(node.path));
    return {
      draggable: canDrag,
      onDragStart: (e: React.DragEvent) => {
        if (!canDrag) return;
        e.dataTransfer.effectAllowed = "move";
        e.dataTransfer.setData("text/plain", node.path);
        setDragPath(node.path);
      },
      onDragEnd: () => {
        setDragPath(null);
        setDropTarget(null);
      },
    };
  }

  /** Drop handlers for folder `dir` ("" = vault root). */
  function folderDropHandlers(dir: string) {
    const key = dir ? folderKey(dir) : ROOT_KEY;
    return {
      onDragOver: (e: React.DragEvent) => {
        if (!dragPath || !canMoveInto(dragPath, dir)) {
          if (dropTarget === key) setDropTarget(null);
          return;
        }
        e.preventDefault();
        e.stopPropagation();
        e.dataTransfer.dropEffect = "move";
        if (dropTarget !== key) setDropTarget(key);
      },
      onDragLeave: (e: React.DragEvent) => {
        if (e.currentTarget.contains(e.relatedTarget as Node | null)) return;
        if (dropTarget === key) setDropTarget(null);
      },
      onDrop: (e: React.DragEvent) => {
        e.preventDefault();
        e.stopPropagation();
        const from = dragPath;
        setDragPath(null);
        setDropTarget(null);
        if (from && canMoveInto(from, dir)) actions.moveInto(from, dir);
      },
    };
  }

  function sectionDropHandlers(id: SectionId) {
    const dir = sectionDropDir(id);
    const key = sectionKey(id);
    return {
      onDragOver: (e: React.DragEvent) => {
        if (!dragPath || !canDropOnSection(dragPath, id)) {
          if (dropTarget === key) setDropTarget(null);
          return;
        }
        e.preventDefault();
        e.stopPropagation();
        e.dataTransfer.dropEffect = "move";
        if (dropTarget !== key) setDropTarget(key);
      },
      onDragLeave: (e: React.DragEvent) => {
        if (e.currentTarget.contains(e.relatedTarget as Node | null)) return;
        if (dropTarget === key) setDropTarget(null);
      },
      onDrop: (e: React.DragEvent) => {
        e.preventDefault();
        e.stopPropagation();
        const from = dragPath;
        setDragPath(null);
        setDropTarget(null);
        if (from && dir !== undefined && canDropOnSection(from, id)) actions.moveInto(from, dir);
      },
    };
  }

  function renderNode(node: TreeNode, depth: number): React.ReactNode {
    const left = PAD + depth * INDENT;
    if (node.kind === "folder") {
      const open = isOpen(node);
      const name = node.label ?? node.name;
      return (
        <li
          key={node.path}
          role="treeitem"
          aria-expanded={open}
          className={cn("relative rounded-md", dropTarget === folderKey(node.path) && "drop-target")}
        >
          <ContextMenu>
            <ContextMenuTrigger asChild disabled={renaming === node.path}>
              <div
                {...dragSource(node)}
                {...folderDropHandlers(node.path)}
                onClick={() => renaming !== node.path && tree.toggleFolder(node.path)}
                className={cn(
                  "group/row explorer-row relative flex cursor-default items-center rounded-md pr-2 text-[0.875rem] data-[state=open]:bg-hover data-[state=open]:text-foreground text-foreground/80 select-none hover:bg-hover hover:text-foreground",
                  dragPath === node.path && "opacity-50",
                )}
                style={{ height: ROW_H, paddingLeft: left }}
              >
                {open ? (
                  <FolderOpen
                    aria-hidden="true"
                    weight="duotone"
                    className="size-[18px] shrink-0 text-muted-foreground"
                  />
                ) : (
                  <Folder aria-hidden="true" weight="duotone" className="size-[18px] shrink-0 text-muted-foreground" />
                )}
                {renaming === node.path ? (
                  <RenameInput
                    initial={node.name}
                    onDone={(value) => {
                      setRenaming(null);
                      if (value && value !== node.name) actions.renameFolder(node.path, value);
                    }}
                  />
                ) : (
                  <button
                    type="button"
                    aria-label={`${open ? "Collapse" : "Expand"} ${name}`}
                    className="min-w-0 flex-1 truncate pl-2 text-left outline-none focus-visible:underline"
                  >
                    {name}
                  </button>
                )}
                {node.noteCount > 0 && (
                  <span className="shrink-0 pl-2 text-xs text-faint tabular-nums">{node.noteCount}</span>
                )}
                {editable && renaming !== node.path && (
                  <Button
                    variant="ghost"
                    size="icon-sm"
                    aria-label={`New note in ${name}`}
                    onClick={(e) => {
                      e.stopPropagation();
                      tree.expandFolders([node.path]);
                      actions.newNote(node.path);
                    }}
                    className="-mr-1 ml-1 size-7 shrink-0 rounded-md text-faint hover:bg-hover hover:text-foreground dark:hover:bg-hover"
                  >
                    <Plus className="size-4" />
                  </Button>
                )}
              </div>
            </ContextMenuTrigger>
            {editable && (
              <ContextMenuContent>
                <ContextMenuItem onSelect={() => actions.newNote(node.path)}>
                  <NotePencil /> New note
                </ContextMenuItem>
                <ContextMenuItem onSelect={() => newFolderIn(node.path)}>
                  <FolderPlus /> New folder
                </ContextMenuItem>
                {!isStructuralFolder(node.path) && (
                  <>
                    <ContextMenuSeparator />
                    <ContextMenuItem onSelect={() => actions.requestMove(node)}>
                      <FolderSimple /> Move folder to…
                    </ContextMenuItem>
                    <ContextMenuItem onSelect={() => setRenaming(node.path)}>
                      <PencilSimple /> Rename…
                    </ContextMenuItem>
                    <ContextMenuSeparator />
                    <ContextMenuItem variant="destructive" onSelect={() => actions.requestDelete(node)}>
                      <Trash /> Delete
                    </ContextMenuItem>
                  </>
                )}
              </ContextMenuContent>
            )}
          </ContextMenu>
          {open && (node.children.length > 0 || creatingIn === node.path) && (
            <ul role="group" className="relative">
              <span
                aria-hidden="true"
                className="pointer-events-none absolute top-0 bottom-1 bg-[var(--line)]"
                style={{ left: left + SLOT / 2, width: "var(--hairline)" }}
              />
              {newFolderRow(node.path, depth + 1)}
              {node.children.map((c) => renderNode(c, depth + 1))}
            </ul>
          )}
        </li>
      );
    }

    const note = node.note;
    const active = section === "notes" && note.path === activePath;
    const noteDropDir = dirOf(note.path) || PERSONAL_NOTES_DIR;
    return (
      <li key={node.path} role="treeitem" aria-selected={active}>
        <ContextMenu>
          <ContextMenuTrigger asChild disabled={renaming === note.path}>
            <div
              {...dragSource(node)}
              {...folderDropHandlers(noteDropDir)}
              onClick={() => renaming !== note.path && onOpenNote(note.path)}
              className={cn(
                "group/row explorer-row relative flex cursor-default items-center rounded-md pr-2 text-[0.875rem] data-[state=open]:bg-hover data-[state=open]:text-foreground select-none",
                active ? "nav-pill-active text-foreground" : "text-foreground/80 hover:bg-hover hover:text-foreground",
                dragPath === note.path && "opacity-50",
              )}
              style={{ height: ROW_H, paddingLeft: left + SLOT }}
            >
              {renaming === note.path ? (
                <RenameInput
                  initial={note.title}
                  onDone={(value) => {
                    setRenaming(null);
                    if (value && value !== note.title) actions.renameNote(note.path, value);
                  }}
                />
              ) : (
                <button
                  type="button"
                  aria-current={active ? "page" : undefined}
                  className={cn(
                    "min-w-0 flex-1 truncate pl-1 text-left outline-none focus-visible:underline",
                    !note.title && "text-faint",
                  )}
                >
                  {note.title || "Untitled"}
                </button>
              )}
            </div>
          </ContextMenuTrigger>
          <ContextMenuContent>
            {editable && (
              <>
                <ContextMenuItem onSelect={() => actions.requestMove(node)}>
                  <FolderSimple /> Move file to…
                </ContextMenuItem>
                <ContextMenuItem onSelect={() => setRenaming(note.path)}>
                  <PencilSimple /> Rename…
                </ContextMenuItem>
                <ContextMenuItem onSelect={() => actions.duplicate(note.path)}>
                  <Copy /> Make a copy
                </ContextMenuItem>
              </>
            )}
            <ContextMenuItem onSelect={() => actions.copyLink(note.path)}>
              <LinkSimple /> Copy link
            </ContextMenuItem>
            {editable && (
              <>
                <ContextMenuSeparator />
                <ContextMenuItem variant="destructive" onSelect={() => actions.requestDelete(node)}>
                  <Trash /> Delete
                </ContextMenuItem>
              </>
            )}
          </ContextMenuContent>
        </ContextMenu>
      </li>
    );
  }

  function renderSection(section: ShownSection): React.ReactNode {
    const open = isSearching || tree.sections.has(section.id);
    const children = section.children ?? [];
    // Only these two sections have a physical folder behind their root.
    const newFolderDir = section.id === "personal" ? "" : section.id === "private" ? PRIVATE_DIR : null;
    const SectionIcon = SECTION_ICONS[section.id];
    return (
      <li key={section.id} role="treeitem" aria-expanded={open} className="relative mt-1 first:mt-0">
        <div
          {...sectionDropHandlers(section.id)}
          className={cn(
            "group/row explorer-row relative flex cursor-default items-center rounded-md pr-1 text-[0.9375rem] font-medium text-foreground/90 select-none hover:bg-hover",
            dropTarget === sectionKey(section.id) && "drop-target",
          )}
          style={{ height: SECTION_H, paddingLeft: PAD }}
        >
          <button
            type="button"
            aria-expanded={open}
            aria-label={`${open ? "Collapse" : "Expand"} ${section.title}`}
            onClick={() => tree.toggleSection(section.id)}
            className="flex h-full min-w-0 flex-1 items-center rounded-md text-left outline-none hover:text-foreground focus-visible:underline"
          >
            <SectionIcon
              aria-hidden="true"
              weight={open ? "fill" : "duotone"}
              className="size-5 shrink-0 text-muted-foreground"
            />
            <span className="min-w-0 truncate pl-2">{section.title}</span>
          </button>
          <span className="shrink-0 pl-2 text-[0.8125rem] font-normal text-faint tabular-nums">
            {section.noteCount}
          </span>
          {editable && (
            <Button
              variant="ghost"
              size="icon-xs"
              aria-label={`New note in ${section.id === "ai" ? "Inbox" : section.title}`}
              onClick={() => actions.newNote(section.newNoteDir)}
              className="ml-1 size-7 shrink-0 rounded-md text-faint hover:bg-hover hover:text-foreground dark:hover:bg-hover"
            >
              <Plus className="size-[18px]" />
            </Button>
          )}
        </div>
        {open && (children.length > 0 || (newFolderDir !== null && creatingIn === newFolderDir)) && (
          <ul role="group" className="relative">
            {newFolderDir !== null && newFolderRow(newFolderDir, 0)}
            {children.map((c) => renderNode(c, 0))}
          </ul>
        )}
      </li>
    );
  }

  // A new folder in Personal notes is created at the vault root: `notes/` itself is never shown.
  const toolbarFolderDir = activePath && dirOf(activePath) !== PERSONAL_NOTES_DIR ? dirOf(activePath) : "";

  return (
    <aside aria-label="Workspace" className={cn("flex h-full min-h-0 flex-col", className)}>
      <div className="flex h-16 shrink-0 items-center justify-between gap-2 pr-2.5 pl-4">
        <button
          type="button"
          onClick={() => onSection("account")}
          className="flex min-w-0 items-center gap-2.5 rounded-md py-1 pr-2 text-left transition-colors hover:bg-hover"
        >
          <span className="flex size-8 shrink-0 items-center justify-center rounded-full bg-[#1b2636] text-[0.8125rem] font-medium text-[#f6f3ec] shadow-[inset_0_1px_0_rgb(255_255_255/0.2)] ring-2 ring-amber/35 dark:bg-[#222a39]">
            {(userName?.trim()[0] || userEmail?.trim()[0] || "M").toUpperCase()}
          </span>
          <div className="min-w-0">
            <p className="truncate text-[0.9375rem] font-medium leading-tight text-foreground">
              {userName?.trim() || userEmail?.split("@")[0] || "Workspace"}
            </p>
            <p className="tabular truncate text-[0.75rem] text-muted-foreground">
              {readOnly ? "Read-only" : stubMode ? "Staging" : `${notes.length} notes`}
            </p>
          </div>
        </button>
        <div className="flex items-center gap-0.5">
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
        <div className="flex items-center gap-1.5">
          <div className="relative min-w-0 flex-1">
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
              className="hairline-field h-9 rounded-lg border-0 bg-surface/80 pr-9 pl-9 text-[0.875rem] shadow-none placeholder:text-faint focus-visible:bg-background md:text-[0.875rem] dark:bg-white/[0.035] dark:focus-visible:bg-white/[0.06] [&::-webkit-search-cancel-button]:hidden"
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
                className="absolute top-1/2 right-1.5 size-6 -translate-y-1/2 rounded-full text-faint hover:bg-transparent hover:text-foreground"
              >
                <X className="size-4" />
              </Button>
            ) : (
              <span className="pointer-events-none absolute top-1/2 right-3 -translate-y-1/2 text-[0.75rem] text-faint">
                ⌘K
              </span>
            )}
          </div>
          <DropdownMenu>
            <Tooltip>
              <TooltipTrigger asChild>
                <DropdownMenuTrigger asChild>
                  <Button
                    variant="ghost"
                    size="icon-sm"
                    aria-label="View options"
                    className="hairline-field size-9 shrink-0 rounded-lg bg-surface/80 text-muted-foreground hover:bg-hover hover:text-foreground dark:bg-white/[0.035] dark:hover:bg-hover"
                  >
                    <SlidersHorizontal className="size-[18px]" />
                  </Button>
                </DropdownMenuTrigger>
              </TooltipTrigger>
              <TooltipContent side="bottom">View options</TooltipContent>
            </Tooltip>
            <DropdownMenuContent align="end" className="w-60">
              <DropdownMenuLabel className="text-xs font-normal text-faint">Sort by</DropdownMenuLabel>
              <DropdownMenuRadioGroup value={tree.sort} onValueChange={(v) => tree.setSort(v as SortMode)}>
                {(Object.keys(SORT_LABELS) as SortMode[]).map((m) => (
                  <DropdownMenuRadioItem key={m} value={m}>
                    {SORT_LABELS[m]}
                  </DropdownMenuRadioItem>
                ))}
              </DropdownMenuRadioGroup>
              <DropdownMenuSeparator />
              <DropdownMenuItem
                onSelect={() => (anyExpanded ? tree.collapseAll() : tree.expandAll(sectionFolders(sections)))}
              >
                {anyExpanded ? <ArrowsInLineVertical /> : <ArrowsOutLineVertical />}
                {anyExpanded ? "Collapse all" : "Expand all"}
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        </div>

        {/* Mobile-only section links (desktop uses the floating dark AppRail) */}
        <nav aria-label="Mobile sections" className="grid grid-cols-5 gap-1 pt-0.5 md:hidden">
          {(
            [
              ["graph", "Graph", Graph],
              ["episodes", "Episodes", ClockCountdown],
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


      <div className="scroll-thin flex min-h-0 flex-1 flex-col overflow-y-auto px-2 pt-2 pb-3">
        {visible.length === 0 ? (
          <p className="px-2.5 py-6 text-[0.875rem] text-muted-foreground">{isSearching ? "No matches" : "No notes yet"}</p>
        ) : (
          <ul role="tree" aria-label="Notes" className="flex flex-col">
            {visible.map((s) => renderSection(s))}
          </ul>
        )}
        {/* Empty area below the tree: right-click for New note / New folder, drop to file a note under Personal notes. */}
        <ContextMenu>
          <ContextMenuTrigger asChild disabled={!editable}>
            <div
              className={cn("min-h-16 flex-1 rounded-md", dropTarget === ROOT_KEY && "drop-target-root")}
              onDragOver={(e) => {
                if (!dragPath || !canDropOnSection(dragPath, "personal")) return;
                e.preventDefault();
                e.dataTransfer.dropEffect = "move";
                if (dropTarget !== ROOT_KEY) setDropTarget(ROOT_KEY);
              }}
              onDragLeave={() => setDropTarget(null)}
              onDrop={(e) => {
                e.preventDefault();
                const from = dragPath;
                setDragPath(null);
                setDropTarget(null);
                if (from && canDropOnSection(from, "personal")) actions.moveInto(from, PERSONAL_NOTES_DIR);
              }}
            />
          </ContextMenuTrigger>
          <ContextMenuContent>
            <ContextMenuItem onSelect={() => actions.newNote(PERSONAL_NOTES_DIR)}>
              <NotePencil /> New note
            </ContextMenuItem>
            <ContextMenuItem onSelect={() => newFolderIn("")}>
              <FolderPlus /> New folder
            </ContextMenuItem>
          </ContextMenuContent>
        </ContextMenu>
      </div>

      {editable && (
        <div className="flex shrink-0 items-center gap-1.5 border-t border-[var(--line)] px-3 py-2.5">
          <Button
            variant="default"
            onClick={onNewNote}
            className="h-9 flex-1 justify-center gap-2 rounded-lg text-[0.875rem] font-medium"
          >
            <NotePencil className="size-[18px]" />
            New note
          </Button>
          <Button
            variant="ghost"
            onClick={() => newFolderIn(toolbarFolderDir)}
            className="hairline-field h-9 gap-2 rounded-lg px-3 text-[0.875rem] font-medium text-muted-foreground hover:bg-hover hover:text-foreground"
          >
            <FolderPlus className="size-[18px]" />
            Folder
          </Button>
        </div>
      )}

      {setupProgress && onOpenOnboarding && (
        <div className="shrink-0 px-3 pb-3">
          <Button
            variant="ghost"
            onClick={onOpenOnboarding}
            className="h-auto w-full flex-col items-stretch gap-1.5 rounded-2xl border border-border bg-surface/80 px-3.5 py-3 text-left font-normal shadow-[0_1px_2px_rgb(27_38_54/0.03)] hover:bg-surface dark:bg-white/[0.03] dark:shadow-none dark:hover:bg-white/[0.06]"
          >
            <div className="flex items-center justify-between gap-2 text-[0.8125rem]">
              <span className="font-medium text-foreground">Finish setup</span>
              <span className="tabular text-faint">
                {setupProgress.done}/{setupProgress.total}
              </span>
            </div>
            <div aria-hidden="true" className="h-1 w-full overflow-hidden rounded-full bg-secondary">
              <div
                className="h-full origin-left rounded-full bg-amber transition-transform duration-300"
                style={{
                  transform: `scaleX(${Math.max(0.15, setupProgress.done / setupProgress.total)})`,
                }}
              />
            </div>
          </Button>
        </div>
      )}
    </aside>
  );
}

/** Inline rename field, as in Obsidian: Enter or blur saves, Escape cancels. */
function RenameInput({
  initial,
  placeholder,
  onDone,
}: {
  initial: string;
  placeholder?: string;
  onDone: (value: string | null) => void;
}) {
  const [value, setValue] = React.useState(initial);
  const done = React.useRef(false);
  const ref = React.useRef<HTMLInputElement>(null);
  const focused = React.useRef(false);
  // Opened from a context menu: focus after the menu has closed and released its focus trap.
  // Retry for a few ticks: menus and dialogs hand focus back asynchronously.
  React.useEffect(() => {
    let ticks = 0;
    let selected = false;
    const t = window.setInterval(() => {
      const el = ref.current;
      if (!el || done.current || ++ticks > 12) return window.clearInterval(t);
      if (document.activeElement !== el) el.focus();
      if (!selected && document.activeElement === el) {
        el.select();
        selected = true;
      }
    }, 25);
    return () => window.clearInterval(t);
  }, []);
  const finish = (v: string | null) => {
    if (done.current) return;
    done.current = true;
    onDone(v === null ? null : v.trim());
  };
  return (
    <input
      ref={ref}
      value={value}
      onChange={(e) => setValue(e.target.value)}
      onClick={(e) => e.stopPropagation()}
      onKeyDown={(e) => {
        e.stopPropagation();
        if (e.key === "Enter") finish(value);
        else if (e.key === "Escape") finish(null);
      }}
      onFocus={() => (focused.current = true)}
      onBlur={() => {
        // Only a real blur (after the field had focus) saves; the closing menu's blur is ignored.
        if (focused.current) finish(value);
      }}
      aria-label="Name"
      placeholder={placeholder}
      className="hairline-field mr-1 ml-0.5 h-[26px] min-w-0 flex-1 rounded-md bg-background px-1.5 text-base text-foreground outline-none md:text-[0.875rem]"
    />
  );
}
