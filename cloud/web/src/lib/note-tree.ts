import * as React from "react";
import { slugify } from "@/lib/format";
import type { PortalNote } from "@/lib/portal-types";

/**
 * File explorer model, Obsidian style: the sidebar shows the vault's real folders and notes.
 * Folders and notes are separate things (a note `a/b.md` and a folder `a/b/` are siblings).
 */

export const PROFILE_PATH = "persona/profile.md";

export type FolderNode = {
  kind: "folder";
  path: string;
  name: string;
  /** Display name when it differs from the real folder name (AI folders). */
  label?: string;
  children: TreeNode[];
  noteCount: number;
};
export type NoteNode = { kind: "note"; path: string; name: string; note: PortalNote };
export type TreeNode = FolderNode | NoteNode;

/** Physical folder holding notes the AI must never read. */
export const PRIVATE_DIR = "private";
/** Physical folder holding the user's own root-level notes; lifted into the "Personal notes" section. */
export const PERSONAL_NOTES_DIR = "notes";

/** AI/Curator-managed top-level folders, in the order the sidebar lists them. */
export const AI_FOLDERS: ReadonlyArray<{ path: string; label: string }> = [
  { path: "persona", label: "Profile & Persona" },
  { path: "projects", label: "Projects" },
  { path: "decisions", label: "Decisions" },
  { path: "inbox", label: "Inbox" },
  { path: "imported", label: "Imported" },
];
const AI_LABELS = new Map(AI_FOLDERS.map((f) => [f.path, f.label]));

export type SectionId = "personal" | "ai" | "private";

export type SectionNode = {
  id: SectionId;
  title: string;
  /** Folder a note dropped on the section lands in; undefined when the section is not a drop target. */
  dropDir?: string;
  /** Folder a note created from the section header lands in. */
  newNoteDir: string;
  children: TreeNode[];
  noteCount: number;
};

const normalise = (path: string) => path.trim().replace(/^\/+/, "");

/** True for the `private/` folder itself and everything under it. */
export function isPrivatePath(path: string): boolean {
  const p = normalise(path).toLowerCase();
  return p === PRIVATE_DIR || p.startsWith(`${PRIVATE_DIR}/`);
}

/** True for a top-level AI/Curator folder (`persona`, `projects`, ...). */
export function isAiFolderPath(path: string): boolean {
  const p = normalise(path).toLowerCase();
  return !p.includes("/") && AI_LABELS.has(p);
}

/** Folders that define a section: they stay where they are. */
export function isStructuralFolder(path: string): boolean {
  const p = normalise(path).toLowerCase();
  return p === PRIVATE_DIR || p === PERSONAL_NOTES_DIR || isAiFolderPath(path);
}

/** Sidebar section a note or folder belongs to. */
export function sectionOfPath(path: string): SectionId {
  if (isPrivatePath(path)) return "private";
  return AI_LABELS.has(normalise(path).split("/")[0].toLowerCase()) ? "ai" : "personal";
}

/** Folder a note or folder dropped on a section lands in; undefined when the section takes no drops. */
export function sectionDropDir(id: SectionId): string | undefined {
  if (id === "private") return PRIVATE_DIR;
  if (id === "personal") return PERSONAL_NOTES_DIR;
  return undefined;
}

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

function countTreeNotes(nodes: TreeNode[]): number {
  let total = 0;
  for (const n of nodes) total += n.kind === "folder" ? n.noteCount : 1;
  return total;
}

/**
 * The sidebar's three sections: the user's own notes, AI/Curator folders and `private/`.
 * `notes/` and `private/` are lifted into their section, so nothing nests under a redundant row.
 * Case-variant top-level folders (e.g. `private/` and `Private/`) merge cleanly without dropping notes.
 */
export function buildSections(notes: PortalNote[], folders: string[], mode: SortMode): SectionNode[] {
  const root = buildFileTree(notes, folders, mode);
  const personal: TreeNode[] = [];
  const aiRoots = new Map<string, FolderNode>();
  const privateChildren: TreeNode[] = [];
  let privateCount = 0;

  for (const child of root.children) {
    if (child.kind !== "folder") {
      personal.push(child);
    } else if (isPrivatePath(child.path)) {
      privateChildren.push(...child.children);
      privateCount += child.noteCount;
    } else if (AI_LABELS.has(child.path.toLowerCase())) {
      const key = child.path.toLowerCase();
      const prev = aiRoots.get(key);
      if (prev) {
        aiRoots.set(key, {
          ...prev,
          children: [...prev.children, ...child.children],
          noteCount: prev.noteCount + child.noteCount,
        });
      } else {
        aiRoots.set(key, child);
      }
    } else if (child.path.toLowerCase() === PERSONAL_NOTES_DIR) {
      personal.push(...child.children);
    } else {
      personal.push(child);
    }
  }
  sortChildren(personal, mode);
  sortChildren(privateChildren, mode);

  const aiChildren: FolderNode[] = [];
  let aiCount = 0;
  for (const f of AI_FOLDERS) {
    const node = aiRoots.get(f.path);
    if (!node) continue;
    sortChildren(node.children, mode);
    aiChildren.push({ ...node, label: f.label });
    aiCount += node.noteCount;
  }

  return [
    {
      id: "personal",
      title: "Personal notes",
      dropDir: PERSONAL_NOTES_DIR,
      newNoteDir: PERSONAL_NOTES_DIR,
      children: personal,
      noteCount: countTreeNotes(personal),
    },
    {
      id: "ai",
      title: "AI notes",
      newNoteDir: "inbox",
      children: aiChildren,
      noteCount: aiCount,
    },
    {
      id: "private",
      title: "Private",
      dropDir: PRIVATE_DIR,
      newNoteDir: PRIVATE_DIR,
      children: privateChildren,
      noteCount: privateCount,
    },
  ];
}

/** Nodes matching `query` and the folders leading to them; null when nothing matches. */
export function filterNodes(nodes: TreeNode[], query: string): TreeNode[] | null {
  const q = query.trim().toLowerCase();
  if (!q) return nodes;
  const matches = (n: PortalNote) =>
    n.title.toLowerCase().includes(q) ||
    n.path.toLowerCase().includes(q) ||
    (n.excerpt ?? "").toLowerCase().includes(q) ||
    n.content.toLowerCase().includes(q);
  const walk = (f: FolderNode): FolderNode | null => {
    const children = f.children.map(keep).filter((c): c is TreeNode => c !== null);
    return children.length ? { ...f, children } : null;
  };
  // A folder whose own name matches stays whole; otherwise only the branch leading to a match.
  function keep(c: TreeNode): TreeNode | null {
    if (c.kind === "folder") return (c.label ?? c.name).toLowerCase().includes(q) ? c : walk(c);
    return matches(c.note) ? c : null;
  }
  const out = nodes.map(keep).filter((c): c is TreeNode => c !== null);
  return out.length ? out : null;
}

/** True when a note (`.md`) or folder can be moved into folder `dir`. */
export function canMoveInto(path: string, dir: string): boolean {
  if (path.endsWith(".md")) return dirOf(path) !== dir;
  if (isStructuralFolder(path)) return false;
  return dir !== path && !dir.startsWith(`${path}/`) && dirOf(path) !== dir;
}

/** True when a note or folder can be dropped on a section header. */
export function canDropOnSection(path: string, id: SectionId): boolean {
  const dir = sectionDropDir(id);
  if (dir === undefined) return false;
  if (path.endsWith(".md")) return dirOf(path) !== dir;
  return !isStructuralFolder(path) && dirOf(path) !== dir;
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
const SECTIONS_KEY = "memtwig-explorer:sections";
const ALL_SECTIONS: SectionId[] = ["personal", "ai", "private"];
/** Personal and AI notes start open; Private stays closed until a private note is opened. */
const DEFAULT_SECTIONS: SectionId[] = ["personal", "ai"];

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
  sections: Set<SectionId>;
  sort: SortMode;
  setSort: (m: SortMode) => void;
  toggleFolder: (path: string) => void;
  expandFolders: (paths: string[]) => void;
  toggleSection: (id: SectionId) => void;
  expandSection: (id: SectionId) => void;
  collapseAll: () => void;
  expandAll: (paths: string[]) => void;
  /** Re-keys expanded folders after a folder move. */
  renameFolderState: (from: string, to: string) => void;
};

/** Expanded folders, open sections and sort order, persisted in localStorage. */
export function useTreeState(): TreeState {
  const [expanded, setExpanded] = React.useState<Set<string>>(() => new Set(readJSON<string[]>(EXPANDED_KEY) ?? []));
  const [sections, setSections] = React.useState<Set<SectionId>>(
    () => new Set(readJSON<SectionId[]>(SECTIONS_KEY) ?? DEFAULT_SECTIONS),
  );
  const [sort, setSortState] = React.useState<SortMode>(() => readJSON<SortMode>(SORT_KEY) ?? "name-asc");
  React.useEffect(() => writeJSON(EXPANDED_KEY, [...expanded]), [expanded]);
  React.useEffect(() => writeJSON(SECTIONS_KEY, [...sections]), [sections]);
  React.useEffect(() => writeJSON(SORT_KEY, sort), [sort]);

  const toggleFolder = React.useCallback((path: string) => {
    setExpanded((prev) => {
      const next = new Set(prev);
      if (next.has(path)) next.delete(path);
      else next.add(path);
      return next;
    });
  }, []);
  const toggleSection = React.useCallback((id: SectionId) => {
    setSections((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  }, []);
  const expandSection = React.useCallback((id: SectionId) => {
    setSections((prev) => (prev.has(id) ? prev : new Set(prev).add(id)));
  }, []);
  const expandFolders = React.useCallback((paths: string[]) => {
    setExpanded((prev) => {
      if (paths.every((p) => prev.has(p))) return prev;
      const next = new Set(prev);
      for (const p of paths) next.add(p);
      return next;
    });
  }, []);
  const collapseAll = React.useCallback(() => {
    setExpanded(new Set());
    setSections(new Set());
  }, []);
  const expandAll = React.useCallback((paths: string[]) => {
    setExpanded(new Set(paths));
    setSections(new Set(ALL_SECTIONS));
  }, []);
  const renameFolderState = React.useCallback((from: string, to: string) => {
    setExpanded((prev) => {
      const next = new Set<string>();
      for (const p of prev) next.add(p === from || p.startsWith(`${from}/`) ? to + p.slice(from.length) : p);
      return next;
    });
  }, []);
  return {
    expanded,
    sections,
    sort,
    setSort: setSortState,
    toggleFolder,
    expandFolders,
    toggleSection,
    expandSection,
    collapseAll,
    expandAll,
    renameFolderState,
  };
}
