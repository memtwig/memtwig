import * as React from "react";
import {
  ArrowsDownUp,
  ArrowsInLineVertical,
  ArrowsOutLineVertical,
  CaretRight,
  Copy,
  FolderPlus,
  FolderSimple,
  Graph,
  LinkSimple,
  MagnifyingGlass,
  NotePencil,
  PencilSimple,
  PlugsConnected,
  SidebarSimple,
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
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Input } from "@/components/ui/input";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import {
  allFolders,
  dirOf,
  filterTree,
  SORT_LABELS,
  type FolderNode,
  type SortMode,
  type TreeNode,
  type TreeState,
} from "@/lib/note-tree";
import type { PortalNote } from "@/lib/portal-types";
import type { Section } from "@/lib/router";
import { cn } from "@/lib/utils";

const ROW_H = 32;
const INDENT = 18;
const PAD = 8;
/** Width of the caret slot; notes reserve it too so names line up, like Obsidian. */
const SLOT = 18;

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

const canMoveInto = (path: string, dir: string) =>
  path.endsWith(".md") ? dirOf(path) !== dir : dir !== path && !dir.startsWith(`${path}/`) && dirOf(path) !== dir;

export function Sidebar({
  notes,
  root,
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
  root: FolderNode;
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
  const shown = React.useMemo(() => filterTree(root, query), [root, query]);
  const inContext = notes.filter((n) => n.inAiContext).length;
  const anyExpanded = tree.expanded.size > 0;

  const [renaming, setRenaming] = React.useState<string | null>(null);
  const [dragPath, setDragPath] = React.useState<string | null>(null);
  const [dropDir, setDropDir] = React.useState<string | null>(null);

  const editable = !readOnly;
  const isOpen = (f: FolderNode) => isSearching || tree.expanded.has(f.path);

  // New folder, as in Obsidian: a name field appears right away in the target folder;
  // the folder is created once, with that name, on Enter.
  const [creatingIn, setCreatingIn] = React.useState<string | null>(null);
  function newFolderIn(dir: string) {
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
          <CaretRight aria-hidden="true" weight="bold" className="shrink-0 text-faint" style={{ width: SLOT, height: 12 }} />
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

  function dragHandlers(node: TreeNode) {
    const targetDir = node.kind === "folder" ? node.path : dirOf(node.path);
    return {
      draggable: editable && !isSearching && renaming !== node.path,
      onDragStart: (e: React.DragEvent) => {
        e.dataTransfer.effectAllowed = "move";
        e.dataTransfer.setData("text/plain", node.path);
        setDragPath(node.path);
      },
      onDragEnd: () => {
        setDragPath(null);
        setDropDir(null);
      },
      onDragOver: (e: React.DragEvent) => {
        if (!dragPath || !canMoveInto(dragPath, targetDir)) return;
        e.preventDefault();
        e.stopPropagation();
        e.dataTransfer.dropEffect = "move";
        if (dropDir !== targetDir) setDropDir(targetDir);
      },
      onDrop: (e: React.DragEvent) => {
        e.preventDefault();
        e.stopPropagation();
        const from = dragPath;
        setDragPath(null);
        setDropDir(null);
        if (from && canMoveInto(from, targetDir)) actions.moveInto(from, targetDir);
      },
    };
  }

  function renderNode(node: TreeNode, depth: number): React.ReactNode {
    const left = PAD + depth * INDENT;
    if (node.kind === "folder") {
      const open = isOpen(node);
      return (
        <li
          key={node.path}
          role="treeitem"
          aria-expanded={open}
          className={cn("relative rounded-md", dropDir === node.path && "drop-target")}
        >
          <ContextMenu>
            <ContextMenuTrigger asChild disabled={renaming === node.path}>
              <div
                {...dragHandlers(node)}
                onClick={() => renaming !== node.path && tree.toggleFolder(node.path)}
                className={cn(
                  "explorer-row relative flex cursor-default items-center rounded-md pr-2 text-[0.875rem] data-[state=open]:bg-hover data-[state=open]:text-foreground text-foreground/80 select-none hover:bg-hover hover:text-foreground",
                  dragPath === node.path && "opacity-50",
                )}
                style={{ height: ROW_H, paddingLeft: left }}
              >
                <CaretRight
                  aria-hidden="true"
                  weight="bold"
                  className={cn(
                    "shrink-0 text-faint transition-transform duration-150 motion-reduce:transition-none",
                    open && "rotate-90",
                  )}
                  style={{ width: SLOT, height: 12 }}
                />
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
                    aria-label={`${open ? "Collapse" : "Expand"} ${node.name}`}
                    className="min-w-0 flex-1 truncate pl-1 text-left outline-none focus-visible:underline"
                  >
                    {node.name}
                  </button>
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
    return (
      <li key={node.path} role="treeitem" aria-selected={active}>
        <ContextMenu>
          <ContextMenuTrigger asChild disabled={renaming === node.path}>
            <div
              {...dragHandlers(node)}
              onClick={() => renaming !== node.path && onOpenNote(note.path)}
              className={cn(
                "explorer-row relative flex cursor-default items-center rounded-md pr-2 text-[0.875rem] data-[state=open]:bg-hover data-[state=open]:text-foreground select-none",
                active ? "nav-pill-active text-foreground" : "text-foreground/80 hover:bg-hover hover:text-foreground",
                dragPath === node.path && "opacity-50",
              )}
              style={{ height: ROW_H, paddingLeft: left + SLOT }}
            >
              {renaming === node.path ? (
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
                <ContextMenuItem onSelect={() => setRenaming(node.path)}>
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

  const toolIcon = "size-8 text-muted-foreground hover:bg-hover hover:text-foreground dark:hover:bg-hover";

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


      {/* Explorer toolbar, as in Obsidian: new note, new folder, sort, collapse/expand all. */}
      <div className="flex shrink-0 items-center gap-0.5 px-3 pt-2.5 pb-1">
        {editable && (
          <>
            <Tooltip>
              <TooltipTrigger asChild>
                <Button variant="ghost" size="icon-sm" aria-label="New note" onClick={onNewNote} className={toolIcon}>
                  <NotePencil className="size-[18px]" />
                </Button>
              </TooltipTrigger>
              <TooltipContent side="bottom">New note</TooltipContent>
            </Tooltip>
            <Tooltip>
              <TooltipTrigger asChild>
                <Button
                  variant="ghost"
                  size="icon-sm"
                  aria-label="New folder"
                  onClick={() => newFolderIn(activePath ? dirOf(activePath) : "")}
                  className={toolIcon}
                >
                  <FolderPlus className="size-[18px]" />
                </Button>
              </TooltipTrigger>
              <TooltipContent side="bottom">New folder</TooltipContent>
            </Tooltip>
          </>
        )}
        <DropdownMenu>
          <Tooltip>
            <TooltipTrigger asChild>
              <DropdownMenuTrigger asChild>
                <Button variant="ghost" size="icon-sm" aria-label="Change sort order" className={toolIcon}>
                  <ArrowsDownUp className="size-[18px]" />
                </Button>
              </DropdownMenuTrigger>
            </TooltipTrigger>
            <TooltipContent side="bottom">Change sort order</TooltipContent>
          </Tooltip>
          <DropdownMenuContent align="start" className="w-60">
            <DropdownMenuRadioGroup value={tree.sort} onValueChange={(v) => tree.setSort(v as SortMode)}>
              {(Object.keys(SORT_LABELS) as SortMode[]).map((m) => (
                <DropdownMenuRadioItem key={m} value={m}>
                  {SORT_LABELS[m]}
                </DropdownMenuRadioItem>
              ))}
            </DropdownMenuRadioGroup>
          </DropdownMenuContent>
        </DropdownMenu>
        <Tooltip>
          <TooltipTrigger asChild>
            <Button
              variant="ghost"
              size="icon-sm"
              aria-label={anyExpanded ? "Collapse all" : "Expand all"}
              onClick={() => (anyExpanded ? tree.collapseAll() : tree.expandAll(allFolders(root)))}
              className={toolIcon}
            >
              {anyExpanded ? (
                <ArrowsInLineVertical className="size-[18px]" />
              ) : (
                <ArrowsOutLineVertical className="size-[18px]" />
              )}
            </Button>
          </TooltipTrigger>
          <TooltipContent side="bottom">{anyExpanded ? "Collapse all" : "Expand all"}</TooltipContent>
        </Tooltip>
      </div>

      <div
        className={cn(
          "scroll-thin flex min-h-0 flex-1 flex-col overflow-y-auto px-2 pb-3",
          dropDir === "" && "drop-target-root",
        )}
        onDragOver={(e) => {
          if (!dragPath || !canMoveInto(dragPath, "")) return;
          e.preventDefault();
          if (dropDir !== "") setDropDir("");
        }}
        onDragLeave={(e) => {
          if (!e.currentTarget.contains(e.relatedTarget as Node | null)) setDropDir(null);
        }}
        onDrop={(e) => {
          e.preventDefault();
          const from = dragPath;
          setDragPath(null);
          setDropDir(null);
          if (from && canMoveInto(from, "")) actions.moveInto(from, "");
        }}
      >
        {shown.children.length === 0 && creatingIn !== "" ? (
          <p className="px-2.5 py-6 text-[0.875rem] text-muted-foreground">{isSearching ? "No matches" : "No notes yet"}</p>
        ) : (
          <ul role="tree" aria-label="Notes" className="flex flex-col">
            {newFolderRow("", 0)}
            {shown.children.map((c) => renderNode(c, 0))}
          </ul>
        )}
        {/* Empty area below the tree: right-click for New note / New folder at the vault root. */}
        <ContextMenu>
          <ContextMenuTrigger asChild disabled={!editable}>
            <div className="min-h-16 flex-1" />
          </ContextMenuTrigger>
          <ContextMenuContent>
            <ContextMenuItem onSelect={() => actions.newNote("")}>
              <NotePencil /> New note
            </ContextMenuItem>
            <ContextMenuItem onSelect={() => newFolderIn("")}>
              <FolderPlus /> New folder
            </ContextMenuItem>
          </ContextMenuContent>
        </ContextMenu>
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
      className="hairline-field mr-1 ml-0.5 h-[26px] min-w-0 flex-1 rounded-[5px] bg-background px-1.5 text-[0.875rem] text-foreground outline-none"
    />
  );
}
