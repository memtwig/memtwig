import type { NoteSummary } from "@/lib/api";
import { isPrivatePath } from "@/lib/note-tree";

/** Whether the AI may read a note: the server's flag when present, otherwise "not under private/". */
export function inAiContextOf(note: { path: string; in_ai_context?: boolean }): boolean {
  return note.in_ai_context ?? !isPrivatePath(note.path);
}

export const META_LINE_RE = /^(status|stato|updated|aggiornat[oa]|valid_from|valido\s+dal|owner|proprietario|tags?)\s*:/i;

/** Splits a note into the part before its first H1, the H1 text and the rest. */
export function splitTitle(raw: string): { before: string; title: string | null; after: string } {
  const text = raw.replace(/\r\n/g, "\n");
  const lines = text.split("\n");
  let i = 0;
  if (lines[0]?.trim() === "---") {
    for (let j = 1; j < lines.length; j++) {
      if (lines[j].trim() === "---") {
        i = j + 1;
        break;
      }
    }
  }
  for (; i < Math.min(lines.length, 40); i++) {
    const t = lines[i].trim();
    if (t === "" || META_LINE_RE.test(t)) continue;
    if (/^#\s+/.test(t)) {
      return {
        before: lines.slice(0, i).join("\n"),
        title: t.replace(/^#\s+/, "").trim(),
        after: lines.slice(i + 1).join("\n").replace(/^\n+/, ""),
      };
    }
    break;
  }
  return { before: "", title: null, after: text };
}

export function resolveNoteRef(ref: string, notes: NoteSummary[], fromPath?: string): string | null {
  let target = ref.trim();
  try {
    target = decodeURIComponent(target);
  } catch {
    /* keep raw */
  }
  target = target.replace(/^\.\//, "").replace(/#.*$/, "");
  if (!target) return null;
  const lower = target.toLowerCase();
  const noExt = lower.replace(/\.md$/, "");
  const byPath = new Map(notes.map((n) => [n.path.toLowerCase(), n.path]));
  if (byPath.has(noExt + ".md")) return byPath.get(noExt + ".md")!;
  if (fromPath && !lower.startsWith("/")) {
    const dir = fromPath.split("/").slice(0, -1);
    const parts = [...dir];
    for (const seg of noExt.split("/")) {
      if (seg === "..") parts.pop();
      else if (seg !== ".") parts.push(seg);
    }
    const rel = parts.join("/") + ".md";
    if (byPath.has(rel)) return byPath.get(rel)!;
  }
  const base = noExt.split("/").pop()!;
  const hit =
    notes.find((n) => n.path.toLowerCase().replace(/\.md$/, "").split("/").pop() === base) ??
    notes.find((n) => n.title.toLowerCase() === noExt);
  return hit ? hit.path : null;
}
