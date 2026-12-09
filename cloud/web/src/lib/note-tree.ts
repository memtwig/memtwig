import * as React from "react";
import { slugify } from "@/lib/format";
import type { PortalNote } from "@/lib/portal-types";

/**
 * File explorer model, Obsidian style: the sidebar shows the vault's real folders and notes.
 * Folders and notes are separate things (a note `a/b.md` and a folder `a/b/` are siblings).
 */

export const PROFILE_PATH = "persona/profile.md";

export type FolderNode = { kind: "folder"; path: string; name: string; children: TreeNode[]; noteCount: number };
export type NoteNode = { kind: "note"; path: string; name: string; note: PortalNote };
export type TreeNode = FolderNode | NoteNode;

export type SortMode = "name-asc" | "name-desc" | "mtime-desc" | "mtime-asc";
export const SORT_LABELS: Record<SortMode, string> = {
  "name-asc": "Name (A to Z)",
  "name-desc": "Name (Z to A)",
  "mtime-desc": "Modified time (new to old)",
  "mtime-asc": "Modified time (old to new)",
};

/** Folder holding `path` ("" for the vault root). */
export const dirOf = (path: string) => (path.includes("/") ? path.slice(0, path.lastIndexOf("/")) : "");
export const baseName = (path: string) => path.slice(path.lastIndexOf("/") + 1);
export const joinPath = (dir: string, name: string) => (dir ? `${dir}/${name}` : name);

/** Every folder above `path`, outermost first: `a/b/c.md` -> ["a", "a/b"]. */
export function foldersAbove(path: string): string[] {
  const out: string[] = [];
  for (let d = dirOf(path); d; d = dirOf(d)) out.unshift(d);
  return out;
}

/** Human group used by the graph view ("Work", "Personal", ...). */
export function humanFolder(raw: string): string {
  const f = raw.trim().replace(/^\/+|\/+$/g, "");
  if (!f) return "Work";
  const top = f.split("/")[0].toLowerCase();
  if (["work", "projects", "meetings", "clients", "progetti", "clienti"].includes(top)) return "Work";
  if (["personal", "personale", "persona"].includes(top)) return "Personal";
  if (["memory", "decisions", "ai-memory"].includes(top)) return "AI memory";
  return top.charAt(0).toUpperCase() + top.slice(1);
}

const collator = new Intl.Collator(undefined, { numeric: true, sensitivity: "base" });

function sortChildren(nodes: TreeNode[], mode: SortMode) {
  nodes.sort((a, b) => {
    // Folders always first, like Obsidian.
    if (a.kind !== b.kind) return a.kind === "folder" ? -1 : 1;
    if (mode.startsWith("mtime") && a.kind === "note" && b.kind === "note") {
      const d = a.note.updatedOrder - b.note.updatedOrder;
      if (d !== 0) return mode === "mtime-desc" ? -d : d;
    }
    const c = collator.compare(a.name, b.name);
    return mode === "name-desc" ? -c : c;
  });
  for (const n of nodes) if (n.kind === "folder") sortChildren(n.children, mode);
}

/** Builds the vault tree from the notes plus the folder list (which includes empty folders). */
export function buildFileTree(notes: PortalNote[], folders: string[], mode: SortMode): FolderNode {
  const root: FolderNode = { kind: "folder", path: "", name: "", children: [], noteCount: 0 };
  const byPath = new Map<string, FolderNode>([["", root]]);
  const folderFor = (dir: string): FolderNode => {
    const hit = byPath.get(dir);
    if (hit) return hit;
    const node: FolderNode = { kind: "folder", path: dir, name: baseName(dir), children: [], noteCount: 0 };
    byPath.set(dir, node);
    folderFor(dirOf(dir)).children.push(node);
    return node;
  };
  for (const f of folders) folderFor(f);
  for (const note of notes) {
    const parent = folderFor(dirOf(note.path));
    parent.children.push({ kind: "note", path: note.path, name: note.title || "Untitled", note });
    for (let d: string | null = parent.path; d !== null; d = d ? dirOf(d) : null) byPath.get(d)!.noteCount++;
  }
  sortChildren(root.children, mode);
  return root;
}

/** Keeps only notes matching `query` and the folders leading to them. */
export function filterTree(node: FolderNode, query: string): FolderNode {
  const q = query.trim().toLowerCase();
  if (!q) return node;
  const walk = (f: FolderNode): FolderNode | null => {
    const children: TreeNode[] = [];
    for (const c of f.children) {
      if (c.kind === "folder") {
        const kept = c.name.toLowerCase().includes(q) ? c : walk(c);
        if (kept) children.push(kept);
      } else {
        const n = c.note;
        if (
          n.title.toLowerCase().includes(q) ||
          n.path.toLowerCase().includes(q) ||
          (n.excerpt ?? "").toLowerCase().includes(q) ||
          n.content.toLowerCase().includes(q)
        ) {
          children.push(c);
        }
      }
    }
    return children.length || f.path === "" ? { ...f, children } : null;
  };
  return walk(node) ?? { ...node, children: [] };
}

export function allFolders(node: FolderNode, out: string[] = []): string[] {
  for (const c of node.children) {
    if (c.kind === "folder") {
      out.push(c.path);
      allFolders(c, out);
    }
  }
  return out;
}

function taken(path: string, existing: ReadonlySet<string>) {
  return existing.has(path);
}

/** `<dir>/<slug>.md`, suffixed `-2`, `-3`… until it is free. */
export function uniqueNotePath(dir: string, title: string, existing: ReadonlySet<string>): string {
  const slug = slugify(title) || "untitled";
  let p = joinPath(dir, `${slug}.md`);
  for (let i = 2; taken(p, existing); i++) p = joinPath(dir, `${slug}-${i}.md`);
  return p;
}

/** Folder path for a new folder named `name` inside `dir`, suffixed until it is free. */
export function uniqueFolderPath(dir: string, name: string, folders: ReadonlySet<string>): string {
  const clean = cleanFolderName(name) || "untitled";
  let p = joinPath(dir, clean);
  for (let i = 2; folders.has(p); i++) p = joinPath(dir, `${clean} ${i}`);
  return p;
}

/** Folder names keep the user's spelling; only path-breaking characters go. */
export function cleanFolderName(name: string): string {
  return name.replace(/[/\\]/g, " ").replace(/^\.+/, "").replace(/\s+/g, " ").trim();
}

/** File path a note gets when its title changes: same folder, slug of the title. */
export function renamePathFor(path: string, title: string, existing: ReadonlySet<string>): string {
  const slug = slugify(title) || "untitled";
  if (joinPath(dirOf(path), `${slug}.md`) === path) return path;
  const others = new Set([...existing].filter((p) => p !== path));
  return uniqueNotePath(dirOf(path), title, others);
}

/** File path a note gets when moved into folder `dir`, keeping its file name. */
export function movePathFor(path: string, dir: string, existing: ReadonlySet<string>): string {
  if (dirOf(path) === dir) return path;
  const stem = baseName(path).replace(/\.md$/i, "");
  let p = joinPath(dir, `${stem}.md`);
  for (let i = 2; taken(p, existing); i++) p = joinPath(dir, `${stem}-${i}.md`);
  return p;
}

const EXPANDED_KEY = "memtwig-explorer:expanded";
const SORT_KEY = "memtwig-explorer:sort";

function readJSON<T>(key: string): T | null {
  try {
    const raw = localStorage.getItem(key);
    return raw ? (JSON.parse(raw) as T) : null;
  } catch {
    return null;
  }
}
function writeJSON(key: string, value: unknown) {
  try {
    localStorage.setItem(key, JSON.stringify(value));
  } catch {
    /* storage unavailable: state just won't persist */
  }
}

export type TreeState = {
  expanded: Set<string>;
  sort: SortMode;
  setSort: (m: SortMode) => void;
  toggleFolder: (path: string) => void;
  expandFolders: (paths: string[]) => void;
  collapseAll: () => void;
  expandAll: (paths: string[]) => void;
  /** Re-keys expanded folders after a folder move. */
  renameFolderState: (from: string, to: string) => void;
};

/** Expanded folders and sort order, persisted in localStorage. */
export function useTreeState(): TreeState {
  const [expanded, setExpanded] = React.useState<Set<string>>(() => new Set(readJSON<string[]>(EXPANDED_KEY) ?? []));
  const [sort, setSortState] = React.useState<SortMode>(() => readJSON<SortMode>(SORT_KEY) ?? "name-asc");
  React.useEffect(() => writeJSON(EXPANDED_KEY, [...expanded]), [expanded]);
  React.useEffect(() => writeJSON(SORT_KEY, sort), [sort]);

  const toggleFolder = React.useCallback((path: string) => {
    setExpanded((prev) => {
      const next = new Set(prev);
      if (next.has(path)) next.delete(path);
      else next.add(path);
      return next;
    });
  }, []);
  const expandFolders = React.useCallback((paths: string[]) => {
    setExpanded((prev) => {
      if (paths.every((p) => prev.has(p))) return prev;
      const next = new Set(prev);
      for (const p of paths) next.add(p);
      return next;
    });
  }, []);
  const collapseAll = React.useCallback(() => setExpanded(new Set()), []);
  const expandAll = React.useCallback((paths: string[]) => setExpanded(new Set(paths)), []);
  const renameFolderState = React.useCallback((from: string, to: string) => {
    setExpanded((prev) => {
      const next = new Set<string>();
      for (const p of prev) next.add(p === from || p.startsWith(`${from}/`) ? to + p.slice(from.length) : p);
      return next;
    });
  }, []);
  return { expanded, sort, setSort: setSortState, toggleFolder, expandFolders, collapseAll, expandAll, renameFolderState };
}
