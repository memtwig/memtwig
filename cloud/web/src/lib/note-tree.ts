import * as React from "react";
import { slugify } from "@/lib/format";
import type { PortalNote } from "@/lib/portal-types";

/**
 * The sidebar tree mirrors the vault's folders: `a/b.md` is the parent of every note in `a/b/*.md`.
 * A folder `a/b/` without an `a/b.md` note becomes a virtual folder node.
 */

export const PROFILE_PATH = "persona/profile.md";
export const SPACE_ORDER = ["Work", "Personal", "AI memory"];

export type TreeNode = {
  /** Stable id: the note path (`a/b.md`) or, for a virtual folder, the folder key (`a/b/`). */
  id: string;
  /** Directory that holds this node's children, without trailing slash (`a/b`). */
  dir: string;
  note: PortalNote | null;
  label: string;
  children: TreeNode[];
  /** Notes in the subtree below this node (its own note excluded). */
  descendants: number;
};

export type TreeSpace = { name: string; roots: TreeNode[]; total: number };

export const stemOf = (path: string) => path.replace(/\.md$/, "");
export const dirnameOf = (path: string) => {
  const i = path.lastIndexOf("/");
  return i < 0 ? "" : path.slice(0, i);
};
export const folderKey = (dir: string) => `${dir}/`;
export const isFolderKey = (id: string) => id.endsWith("/");

export function humanizeSegment(seg: string): string {
  const s = seg.replace(/[-_]+/g, " ").trim();
  return s ? s.charAt(0).toUpperCase() + s.slice(1) : seg;
}

/** Maps a vault folder to its sidebar space (Work, Personal, AI memory, or the capitalised top folder). */
export function humanFolder(raw: string): string {
  const f = raw.trim().replace(/^\/+|\/+$/g, "");
  if (!f) return "Work";
  const top = f.split("/")[0].toLowerCase();
  if (["work", "projects", "meetings", "clients", "progetti", "clienti"].includes(top)) return "Work";
  if (top === "personal" || top === "personale" || top === "persona") return "Personal";
  if (top === "memory" || top === "decisions" || top === "ai-memory") return "AI memory";
  return top.charAt(0).toUpperCase() + top.slice(1);
}

/** Parent id of a note: `a/b.md` when that note exists, else the folder key `a/b/`, else undefined (vault root). */
export function parentIdFor(path: string, existing: ReadonlySet<string>): string | undefined {
  const dir = dirnameOf(path);
  if (!dir) return undefined;
  return existing.has(`${dir}.md`) ? `${dir}.md` : folderKey(dir);
}

const collator = new Intl.Collator(undefined, { sensitivity: "base", numeric: true });

function sortNodes(nodes: TreeNode[]) {
  nodes.sort(
    (a, b) =>
      Number(b.id === PROFILE_PATH) - Number(a.id === PROFILE_PATH) ||
      Number(b.children.length > 0) - Number(a.children.length > 0) ||
      collator.compare(a.label, b.label) ||
      a.id.localeCompare(b.id),
  );
  for (const n of nodes) sortNodes(n.children);
}

function countDescendants(node: TreeNode): number {
  let total = 0;
  for (const c of node.children) total += (c.note ? 1 : 0) + countDescendants(c);
  node.descendants = total;
  return total;
}

const spaceRank = (name: string) => {
  const i = SPACE_ORDER.indexOf(name);
  return i === -1 ? SPACE_ORDER.length : i;
};

export function buildNoteTree(notes: PortalNote[]): TreeSpace[] {
  const byStem = new Map<string, TreeNode>();
  const ensure = (stem: string): TreeNode => {
    let node = byStem.get(stem);
    if (!node) {
      node = {
        id: folderKey(stem),
        dir: stem,
        note: null,
        label: humanizeSegment(stem.slice(stem.lastIndexOf("/") + 1)),
        children: [],
        descendants: 0,
      };
      byStem.set(stem, node);
    }
    return node;
  };

  for (const note of notes) {
    const stem = stemOf(note.path);
    const node = ensure(stem);
    node.note = note;
    node.id = note.path;
    node.label = note.title || "Untitled";
    for (let d = dirnameOf(stem); d; d = dirnameOf(d)) ensure(d);
  }

  const roots: TreeNode[] = [];
  for (const [stem, node] of byStem) {
    const dir = dirnameOf(stem);
    if (dir) byStem.get(dir)!.children.push(node);
    else roots.push(node);
  }

  // The canonical profile stays pinned at the top of its space, outside its folder.
  const profile = byStem.get(stemOf(PROFILE_PATH));
  if (profile?.note) {
    const parentStem = dirnameOf(stemOf(PROFILE_PATH));
    const parent = byStem.get(parentStem);
    if (parent) {
      parent.children = parent.children.filter((c) => c !== profile);
      if (!parent.note && parent.children.length === 0) {
        const i = roots.indexOf(parent);
        if (i !== -1) roots.splice(i, 1);
      }
    }
    roots.push(profile);
  }

  const spaces = new Map<string, TreeNode[]>();
  for (const root of roots) {
    const name = root.note ? root.note.folder : humanFolder(root.dir);
    const list = spaces.get(name) ?? [];
    list.push(root);
    spaces.set(name, list);
  }

  const out: TreeSpace[] = [];
  for (const [name, list] of spaces) {
    // A space backed by a single folder (e.g. Infra = infra/) skips the redundant folder level.
    const others = list.filter((n) => n.id !== PROFILE_PATH);
    let rootsOut = list;
    if (others.length === 1 && !others[0].note) {
      rootsOut = [...list.filter((n) => n.id === PROFILE_PATH), ...others[0].children];
    }
    let total = 0;
    for (const r of rootsOut) total += (r.note ? 1 : 0) + countDescendants(r);
    sortNodes(rootsOut);
    out.push({ name, roots: rootsOut, total });
  }
  return out.sort((a, b) => spaceRank(a.name) - spaceRank(b.name) || collator.compare(a.name, b.name));
}

/** Keeps nodes that match, plus every ancestor of a match. */
export function filterTree(spaces: TreeSpace[], matches: (node: TreeNode) => boolean): TreeSpace[] {
  const prune = (nodes: TreeNode[]): TreeNode[] =>
    nodes.flatMap((n) => {
      const children = prune(n.children);
      return matches(n) || children.length > 0 ? [{ ...n, children }] : [];
    });
  return spaces.map((s) => ({ ...s, roots: prune(s.roots) })).filter((s) => s.roots.length > 0);
}

export function indexTree(spaces: TreeSpace[]): Map<string, TreeNode> {
  const map = new Map<string, TreeNode>();
  const walk = (nodes: TreeNode[]) => {
    for (const n of nodes) {
      map.set(n.id, n);
      walk(n.children);
    }
  };
  for (const s of spaces) walk(s.roots);
  return map;
}

/** Ids of every ancestor node of `path` (closest last), using existing notes or folder keys. */
export function ancestorIds(path: string, existing: ReadonlySet<string>): string[] {
  const ids: string[] = [];
  for (let d = dirnameOf(stemOf(path)); d; d = dirnameOf(d)) {
    ids.unshift(existing.has(`${d}.md`) ? `${d}.md` : folderKey(d));
  }
  return ids;
}

/** First note (depth-first, in display order) inside a node, used when opening a virtual folder. */
export function firstNoteIn(node: TreeNode): PortalNote | null {
  for (const c of node.children) {
    if (c.note) return c.note;
    const inner = firstNoteIn(c);
    if (inner) return inner;
  }
  return null;
}

/** `<dir>/<slug>.md`, suffixed `-2`, `-3`… until it doesn't collide with an existing note or folder. */
export function childPathFor(dir: string, title: string, existing: ReadonlySet<string>): string {
  const base = slugify(title) || "untitled";
  const prefix = dir ? `${dir}/` : "";
  const taken = (stem: string) =>
    existing.has(`${stem}.md`) || [...existing].some((p) => p.startsWith(`${stem}/`));
  let stem = `${prefix}${base}`;
  for (let i = 2; taken(stem); i++) stem = `${prefix}${base}-${i}`;
  return `${stem}.md`;
}

/** `existing` without `path` and the notes inside its own sub-notes folder. */
function withoutSubtree(path: string, existing: ReadonlySet<string>): Set<string> {
  const own = `${stemOf(path)}/`;
  return new Set([...existing].filter((p) => p !== path && !p.startsWith(own)));
}

/** File path a note gets when its title changes: same folder, slug of the title. */
export function renamePathFor(path: string, title: string, existing: ReadonlySet<string>): string {
  const dir = path.includes("/") ? path.slice(0, path.lastIndexOf("/")) : "";
  const slug = slugify(title) || "untitled";
  if (`${dir ? `${dir}/` : ""}${slug}.md` === path) return path;
  return childPathFor(dir, title, withoutSubtree(path, existing));
}

/** File path a note gets when it is dropped into folder `dir`, keeping its file name. */
export function movePathFor(path: string, dir: string, existing: ReadonlySet<string>): string {
  const name = path.slice(path.lastIndexOf("/") + 1).replace(/\.md$/i, "");
  const target = `${dir ? `${dir}/` : ""}${name}.md`;
  if (target === path) return path;
  const others = withoutSubtree(path, existing);
  const taken = (stem: string) => others.has(`${stem}.md`) || [...others].some((p) => p.startsWith(`${stem}/`));
  let stem = `${dir ? `${dir}/` : ""}${name}`;
  for (let i = 2; taken(stem); i++) stem = `${dir ? `${dir}/` : ""}${name}-${i}`;
  return `${stem}.md`;
}

const EXPANDED_KEY = "memtwig-sidebar:expanded";
const COLLAPSED_SPACES_KEY = "memtwig-sidebar:collapsed-spaces";

function readSet(key: string): Set<string> | null {
  try {
    const raw = localStorage.getItem(key);
    if (!raw) return null;
    const parsed: unknown = JSON.parse(raw);
    return Array.isArray(parsed) ? new Set(parsed.filter((x): x is string => typeof x === "string")) : null;
  } catch {
    return null;
  }
}

function writeSet(key: string, value: Set<string>) {
  try {
    localStorage.setItem(key, JSON.stringify([...value]));
  } catch {
    /* storage unavailable: state stays in memory */
  }
}

export type TreeState = {
  expanded: Set<string>;
  collapsedSpaces: Set<string>;
  /** True when nothing was stored yet, so the sidebar can pick sensible defaults. */
  fresh: boolean;
  toggleNode: (id: string) => void;
  expandNodes: (ids: string[]) => void;
  toggleSpace: (name: string) => void;
};

/** Expanded nodes and collapsed spaces, persisted in localStorage and shared by every Sidebar instance. */
export function useTreeState(): TreeState {
  const [stored] = React.useState(() => readSet(EXPANDED_KEY));
  const [expanded, setExpanded] = React.useState<Set<string>>(() => stored ?? new Set());
  const [collapsedSpaces, setCollapsedSpaces] = React.useState<Set<string>>(
    () => readSet(COLLAPSED_SPACES_KEY) ?? new Set(),
  );

  React.useEffect(() => writeSet(EXPANDED_KEY, expanded), [expanded]);
  React.useEffect(() => writeSet(COLLAPSED_SPACES_KEY, collapsedSpaces), [collapsedSpaces]);

  const toggleNode = React.useCallback((id: string) => {
    setExpanded((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  }, []);

  const expandNodes = React.useCallback((ids: string[]) => {
    setExpanded((prev) => {
      if (ids.every((id) => prev.has(id))) return prev;
      const next = new Set(prev);
      for (const id of ids) next.add(id);
      return next;
    });
  }, []);

  const toggleSpace = React.useCallback((name: string) => {
    setCollapsedSpaces((prev) => {
      const next = new Set(prev);
      if (next.has(name)) next.delete(name);
      else next.add(name);
      return next;
    });
  }, []);

  return { expanded, collapsedSpaces, fresh: stored === null, toggleNode, expandNodes, toggleSpace };
}
