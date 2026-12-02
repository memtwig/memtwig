import * as React from "react";
import ReactMarkdown, { defaultUrlTransform, type Components } from "react-markdown";
import remarkGfm from "remark-gfm";
import type { NoteSummary } from "@/lib/api";
import { META_LINE_RE, resolveNoteRef, splitTitle } from "@/lib/notes";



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
