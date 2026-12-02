import * as React from "react";
import ReactMarkdown, { defaultUrlTransform, type Components } from "react-markdown";
import remarkGfm from "remark-gfm";
import type { NoteSummary } from "@/lib/api";

const META_LINE_RE = /^(status|stato|updated|aggiornat[oa]|valid_from|valido\s+dal|owner|proprietario|tags?)\s*:/i;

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

/** Reader body: drops frontmatter, leading meta lines and the H1 (rendered as the page title). */
function readerBody(raw: string): string {
  const { before, title, after } = splitTitle(raw);
  if (title !== null) return after;
  // No H1: still hide frontmatter and leading meta lines.
  const lines = (before + after).split("\n");
  let i = 0;
  if (lines[0]?.trim() === "---") {
    const end = lines.findIndex((l, idx) => idx > 0 && l.trim() === "---");
    if (end > 0) i = end + 1;
  }
  while (i < lines.length && (lines[i].trim() === "" || META_LINE_RE.test(lines[i].trim()))) i++;
  return lines.slice(i).join("\n");
}

const WIKILINK_RE = /\[\[([^\]|#]+)(?:#[^\]|]*)?(?:\|([^\]]+))?\]\]/g;

function withWikilinks(md: string): string {
  return md.replace(WIKILINK_RE, (_m, target: string, label?: string) => {
    const t = target.trim();
    return `[${(label ?? t).replace(/[[\]]/g, "")}](wikilink:${encodeURIComponent(t)})`;
  });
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

export function Markdown({
  raw,
  notes,
  fromPath,
  onOpenNote,
}: {
  raw: string;
  notes: NoteSummary[];
  fromPath: string;
  onOpenNote: (path: string) => void;
}) {
  const body = React.useMemo(() => withWikilinks(readerBody(raw)), [raw]);

  const components = React.useMemo<Components>(
    () => ({
      a({ href, children }) {
        const url = href ?? "";
        const isExternal = /^(https?:|mailto:)/i.test(url);
        if (isExternal) {
          return (
            <a href={url} target="_blank" rel="noopener noreferrer">
              {children}
            </a>
          );
        }
        const isWiki = url.startsWith("wikilink:");
        const ref = isWiki ? url.slice("wikilink:".length) : url;
        const resolved = resolveNoteRef(ref, notes, fromPath);
        // A bare [[path]] reads better as the target note's title.
        let label: React.ReactNode = children;
        if (isWiki && resolved) {
          const text = React.Children.toArray(children).join("");
          let decoded = ref;
          try {
            decoded = decodeURIComponent(ref);
          } catch {
            /* keep raw */
          }
          const hit = notes.find((n) => n.path === resolved);
          if (hit?.title && text.trim() === decoded.trim()) label = hit.title;
        }
        if (!resolved) {
          return <span className="text-subtle underline decoration-dotted underline-offset-4">{children}</span>;
        }
        return (
          <a
            href={`/notes?note=${encodeURIComponent(resolved)}`}
            onClick={(e) => {
              e.preventDefault();
              onOpenNote(resolved);
            }}
          >
            {label}
          </a>
        );
      },
      img({ alt }) {
        // CSP allows only same-origin and data: images; remote images are shown as their alt text.
        return <span className="text-subtle">[{alt || "image"}]</span>;
      },
    }),
    [notes, fromPath, onOpenNote],
  );

  return (
    <div className="prose-note">
      <ReactMarkdown
        remarkPlugins={[remarkGfm]}
        components={components}
        urlTransform={(url) => (url.startsWith("wikilink:") ? url : defaultUrlTransform(url))}
      >
        {body}
      </ReactMarkdown>
    </div>
  );
}
