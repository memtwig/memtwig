// Plain-text previews from Markdown excerpts and search snippets.

const META_RE = /^(status|stato|updated|aggiornat[oa]|valid_from|owner|proprietario|tags?)\s*:\s*\S+\s*/i;

export type TitleLookup = (target: string) => string | undefined;

function wikiLabel(target: string, label?: string, lookup?: TitleLookup): string {
  if (label) return label;
  const hit = lookup?.(target);
  if (hit) return hit;
  const last = target.split("/").pop() ?? target;
  return last.replace(/\.md$/, "").replace(/[-_]+/g, " ");
}

export function plainPreview(raw: string, title?: string, lookup?: TitleLookup): string {
  let s = raw
    .replace(/<\/?(b|mark|em|strong)>/gi, "")
    .replace(/\[\[([^\]|#]+)(?:#[^\]|]*)?(?:\|([^\]]+))?\]\]/g, (_m, t: string, l?: string) => wikiLabel(t.trim(), l?.trim(), lookup))
    .replace(/!?\[([^\]]*)\]\([^)]*\)/g, "$1")
    .replace(/(^|\s)[-*+]\s+(\[[ xX]\]\s+)?/g, "$1")
    .replace(/(^|\s)\d+\.\s+/g, "$1")
    .replace(/(^|\s)#{1,6}\s+/g, "$1")
    .replace(/[*_`~>|]+/g, "")
    .replace(/-{3,}/g, " ")
    .replace(/\s+/g, " ")
    .trim();
  for (let i = 0; i < 4 && META_RE.test(s); i++) s = s.replace(META_RE, "");
  if (title && s.toLowerCase().startsWith(title.toLowerCase())) s = s.slice(title.length).trim();
  return s;
}
