import type { AiProposal } from "@/lib/portal-types";

export type Chunk = {
  heading: string;
  lines: string[];
  ai: boolean;
  tokens: number;
};

function parse(html: string) {
  return new DOMParser().parseFromString(`<body>${html}</body>`, "text/html").body;
}

const clean = (s: string | null | undefined) => (s ?? "").replace(/\s+/g, " ").trim();

const esc = (s: string) => s.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;");

const escAttr = (s: string) => esc(s).replace(/"/g, "&quot;");

/** Wikilinks live in the editor as `<a href="wiki:<target>">` and round-trip to `[[target|label]]`. */
export const WIKI_PREFIX = "wiki:";
export const wikiHref = (target: string) => WIKI_PREFIX + encodeURIComponent(target);
export function wikiTargetFromHref(href: string): string {
  const raw = href.slice(WIKI_PREFIX.length);
  try {
    return decodeURIComponent(raw);
  } catch {
    return raw;
  }
}

/** `[YYYY-MM-DD · source] text` or `[YYYY-MM-DD HH:MM · source] text` (the memtwig dated-bullet convention). */
const DATED_RE = /^\[(\d{4}-\d{2}-\d{2}(?:\s+\d{2}:\d{2})?)\s*·\s*([^\]]+)\]\s*(.*)$/;

const SESSION_SELECTOR = "div[data-agent-session]";

const isSession = (el: Element | null | undefined): boolean => !!el && el.matches(SESSION_SELECTOR);

/** Plain (non-task) bullet lists and agent session cards serialize as adjacent `- ` lines. */
const isBulletBlock = (el: Element | null | undefined) =>
  !!el && (isSession(el) || (el.tagName === "UL" && el.getAttribute("data-type") !== "taskList"));

/** Sources that represent the human rather than an agent. */
export const isHumanSource = (source: string) => /^(you|user)$/i.test(source.trim());

/** Each list item (or other block) inside a session card, as plain inline Markdown. */
function sessionItems(card: Element, render: (el: Element) => string): string[] {
  const items: string[] = [];
  for (const child of Array.from(card.children)) {
    const tag = child.tagName;
    if (tag === "UL" || tag === "OL") {
      for (const li of Array.from(child.children)) {
        const text = clean(render(li));
        if (text) items.push(text);
      }
    } else {
      const text = clean(render(child));
      if (text) items.push(text);
    }
  }
  return items;
}

function blockLines(el: Element): { text: string; ai: boolean }[] {
  if (isSession(el)) {
    const ai = !isHumanSource(el.getAttribute("data-source") ?? "");
    return sessionItems(el, (child) => child.textContent ?? "").map((text) => ({
      text,
      ai,
    }));
  }
  const tag = el.tagName.toLowerCase();
  if (tag === "ul" || tag === "ol") {
    const task = el.getAttribute("data-type") === "taskList";
    return Array.from(el.children)
      .map((li) => {
        const text = clean(li.textContent);
        if (!text) return null;
        const prefix = task ? (li.getAttribute("data-checked") === "true" ? "[x] " : "[ ] ") : "";
        return {
          text: prefix + text,
          ai: li.getAttribute("data-author") === "ai",
        };
      })
      .filter((x): x is { text: string; ai: boolean } => x !== null);
  }
  const text = clean(el.textContent);
  return text ? [{ text, ai: el.getAttribute("data-author") === "ai" }] : [];
}

/** Splits a note into the sections agents retrieve as separate chunks. */
export function toChunks(title: string, html: string): Chunk[] {
  const body = parse(html);
  const chunks: Chunk[] = [];
  let current: Chunk = {
    heading: title || "Untitled",
    lines: [],
    ai: false,
    tokens: 0,
  };
  let aiLines = 0;
  const flush = () => {
    if (current.lines.length) {
      current.ai = aiLines > 0 && aiLines === current.lines.length;
      current.tokens = Math.max(1, Math.round((current.heading.length + current.lines.join(" ").length) / 4));
      chunks.push(current);
    }
  };
  for (const el of Array.from(body.children)) {
    if (el.tagName === "H2") {
      flush();
      current = {
        heading: clean(el.textContent) || "Untitled section",
        lines: [],
        ai: false,
        tokens: 0,
      };
      aiLines = 0;
      continue;
    }
    for (const line of blockLines(el)) {
      current.lines.push(line.text);
      if (line.ai) aiLines += 1;
    }
  }
  flush();
  return chunks;
}

function inline(node: Node): string {
  if (node.nodeType === Node.TEXT_NODE) return node.textContent ?? "";
  if (!(node instanceof Element)) return "";
  const inner = Array.from(node.childNodes).map(inline).join("");
  switch (node.tagName) {
    case "STRONG":
    case "B":
      return `**${inner}**`;
    case "EM":
    case "I":
      return `_${inner}_`;
    case "S":
      return `~~${inner}~~`;
    case "CODE":
      return `\`${inner}\``;
    case "A": {
      const href = node.getAttribute("href");
      if (href?.startsWith(WIKI_PREFIX)) {
        const target = wikiTargetFromHref(href);
        return inner && inner !== target ? `[[${target}|${inner}]]` : `[[${target}]]`;
      }
      return href ? `[${inner}](${href})` : inner;
    }
    default:
      return inner;
  }
}

/** The exact Markdown saved to /api/v1/note and read by MCP clients. */
export function toMarkdown(title: string, html: string, metaHeader?: string): string {
  const body = parse(html);
  const out: string[] = [`# ${title || "Untitled"}`];
  if (metaHeader && metaHeader.trim()) {
    out.push(metaHeader.trim());
  }
  let prev: Element | null = null;
  for (const el of Array.from(body.children)) {
    const tag = el.tagName;
    const before: Element | null = prev;
    prev = el;
    if (isSession(el)) {
      const date = (el.getAttribute("data-date") ?? "").trim();
      const source = (el.getAttribute("data-source") ?? "").trim();
      const items = sessionItems(el, inline);
      if (!items.length) {
        prev = before;
        continue;
      }
      // A card split out of a contiguous bullet run stays tight against its neighbours, unless the
      // source Markdown had a blank line there (recorded as data-gap-before / data-gap-after).
      const tight =
        isBulletBlock(before) &&
        el.getAttribute("data-gap-before") !== "true" &&
        !(isSession(before) && before!.getAttribute("data-gap-after") === "true");
      if (!tight) out.push("");
      for (const text of items) out.push(date && source ? `- [${date} · ${source}] ${text}` : `- ${text}`);
      continue;
    }
    if (tag === "H2" || tag === "H3") {
      out.push("", `${tag === "H2" ? "##" : "###"} ${clean(inline(el))}`);
    } else if (tag === "PRE") {
      out.push("", "```", (el.textContent ?? "").replace(/\n$/, ""), "```");
    } else if (tag === "UL" || tag === "OL") {
      const task = el.getAttribute("data-type") === "taskList";
      const tight = tag === "UL" && !task && isSession(before) && before!.getAttribute("data-gap-after") !== "true";
      if (!tight) out.push("");
      Array.from(el.children).forEach((li, i) => {
        const text = clean(inline(li));
        if (!text) return;
        const mark = task ? (li.getAttribute("data-checked") === "true" ? "- [x] " : "- [ ] ") : tag === "OL" ? `${i + 1}. ` : "- ";
        out.push(mark + text);
      });
    } else if (tag === "BLOCKQUOTE") {
      out.push("", `> ${clean(inline(el))}`);
    } else if (tag === "HR") {
      out.push("", "---");
    } else {
      const text = clean(inline(el));
      if (text) out.push("", text);
    }
  }
  return out.join("\n").replace(/\n{3,}/g, "\n\n").trim() + "\n";
}

function inlineMdToHtml(s: string): string {
  let out = esc(s);
  out = out.replace(/`([^`]+)`/g, "<code>$1</code>");
  out = out.replace(/\*\*([^*]+)\*\*/g, "<strong>$1</strong>");
  out = out.replace(/(^|[\s(])_([^_]+)_(?=[\s).,!?:;]|$)/g, "$1<em>$2</em>");
  out = out.replace(/~~([^~]+)~~/g, "<s>$1</s>");
  out = out.replace(/\[([^\]]+)\]\((https?:\/\/[^)\s]+)\)/g, '<a href="$2">$1</a>');
  out = out.replace(/\[([^\]]+)\]\(([^)\s:]+\.md(?:#[^)\s]*)?)\)/g, '<a href="$2">$1</a>');
  out = out.replace(/\[\[([^\]|\n]+?)(?:\|([^\]\n]+))?\]\]/g, (_m, target: string, label?: string) => {
    const t = target.trim();
    return `<a href="${escAttr(wikiHref(t))}">${(label ?? t).trim()}</a>`;
  });
  return out;
}

const META_LINE_RE = /^(stato|status|valido dal|valid from|aggiornato|updated|proprietario|owner|tags?)\s*:/i;

/** Splits a stored Markdown note into title, optional metadata header lines, and Tiptap-ready HTML. */
export function parseStoredMarkdown(raw: string, fallbackTitle: string): {
  title: string;
  metaHeader: string;
  html: string;
} {
  const lines = raw.replace(/\r\n/g, "\n").split("\n");
  let idx = 0;

  // Skip leading blank lines
  while (idx < lines.length && lines[idx].trim() === "") idx++;

  // Optional YAML frontmatter
  let frontmatter = "";
  if (idx < lines.length && lines[idx].trim() === "---") {
    const end = lines.indexOf("---", idx + 1);
    if (end > idx) {
      frontmatter = lines.slice(idx, end + 1).join("\n");
      idx = end + 1;
      while (idx < lines.length && lines[idx].trim() === "") idx++;
    }
  }

  let title = fallbackTitle;
  if (idx < lines.length && lines[idx].startsWith("# ")) {
    title = lines[idx].slice(2).trim() || fallbackTitle;
    idx++;
  }

  const metaLines: string[] = [];
  if (frontmatter) metaLines.push(frontmatter);
  while (idx < lines.length) {
    const trimmed = lines[idx].trim();
    if (trimmed === "") {
      idx++;
      if (metaLines.length > 0) break;
      continue;
    }
    if (META_LINE_RE.test(trimmed)) {
      metaLines.push(lines[idx]);
      idx++;
    } else {
      break;
    }
  }

  const html = markdownBodyToHtml(lines.slice(idx).join("\n"));
  return { title, metaHeader: metaLines.join("\n"), html };
}

/** Lightweight Markdown -> Tiptap HTML converter for note bodies. */
export function markdownBodyToHtml(md: string): string {
  const lines = md.replace(/\r\n/g, "\n").split("\n");
  const out: string[] = [];
  let i = 0;
  // Output indexes of the most recent plain-bullet/card block and card, to detect blank-line gaps.
  let lastBullet = -2;
  let lastCard = -2;

  while (i < lines.length) {
    const line = lines[i];
    const trimmed = line.trim();
    if (!trimmed) {
      i++;
      continue;
    }

    if (trimmed.startsWith("```")) {
      const codeLines: string[] = [];
      i++;
      while (i < lines.length && !lines[i].trim().startsWith("```")) {
        codeLines.push(lines[i]);
        i++;
      }
      if (i < lines.length) i++;
      out.push(`<pre><code>${esc(codeLines.join("\n"))}</code></pre>`);
      continue;
    }

    if (/^---+$/.test(trimmed) || /^\*\*\*+$/.test(trimmed)) {
      out.push("<hr>");
      i++;
      continue;
    }

    const hMatch = /^(#{1,3})\s+(.*)$/.exec(trimmed);
    if (hMatch) {
      const level = hMatch[1].length === 1 ? 2 : hMatch[1].length;
      out.push(`<h${level}>${inlineMdToHtml(hMatch[2].trim())}</h${level}>`);
      i++;
      continue;
    }

    if (trimmed.startsWith("> ")) {
      const qLines: string[] = [];
      while (i < lines.length && lines[i].trim().startsWith("> ")) {
        qLines.push(lines[i].trim().slice(2));
        i++;
      }
      out.push(`<blockquote><p>${inlineMdToHtml(qLines.join(" "))}</p></blockquote>`);
      continue;
    }

    if (/^[-*]\s+\[[ xX]\]\s+/.test(trimmed)) {
      const items: string[] = [];
      while (i < lines.length && /^[-*]\s+\[[ xX]\]\s+/.test(lines[i].trim())) {
        const m = /^[-*]\s+\[([ xX])\]\s+(.*)$/.exec(lines[i].trim())!;
        const checked = m[1].toLowerCase() === "x" ? "true" : "false";
        items.push(`<li data-type="taskItem" data-checked="${checked}"><p>${inlineMdToHtml(m[2])}</p></li>`);
        i++;
      }
      out.push(`<ul data-type="taskList">${items.join("")}</ul>`);
      continue;
    }

    if (/^[-*]\s+/.test(trimmed)) {
      // Split the run into segments: consecutive bullets sharing the same `[date · source]` become one
      // agent session card; unattributed bullets stay a regular list between cards.
      type Segment = {
        key: string | null;
        date: string;
        source: string;
        items: string[];
      };
      const segments: Segment[] = [];
      while (i < lines.length && /^[-*]\s+/.test(lines[i].trim()) && !/^[-*]\s+\[[ xX]\]\s+/.test(lines[i].trim())) {
        const text = lines[i].trim().replace(/^[-*]\s+/, "");
        const dated = DATED_RE.exec(text);
        const key = dated ? `${dated[1]}\u0000${dated[2].trim()}` : null;
        const item = `<li><p>${inlineMdToHtml(dated ? dated[3] : text)}</p></li>`;
        const last = segments[segments.length - 1];
        if (last && last.key === key) last.items.push(item);
        else
          segments.push({
            key,
            date: dated?.[1] ?? "",
            source: dated?.[2].trim() ?? "",
            items: [item],
          });
        i++;
      }
      // A blank line between this run and a previous bullet block is remembered on the card so
      // toMarkdown can restore it exactly.
      const gap = lastBullet === out.length - 1;
      segments.forEach((seg, n) => {
        if (seg.key === null) {
          if (n === 0 && gap && lastCard === out.length - 1) out[lastCard] = out[lastCard].replace("<div ", '<div data-gap-after="true" ');
          out.push(`<ul>${seg.items.join("")}</ul>`);
          return;
        }
        const gapBefore = n === 0 && gap ? ' data-gap-before="true"' : "";
        out.push(
          `<div data-agent-session="true" data-source="${escAttr(seg.source)}" data-date="${escAttr(seg.date)}"${gapBefore}><ul>${seg.items.join("")}</ul></div>`,
        );
        lastCard = out.length - 1;
      });
      lastBullet = out.length - 1;
      continue;
    }

    if (/^\d+\.\s+/.test(trimmed)) {
      const items: string[] = [];
      while (i < lines.length && /^\d+\.\s+/.test(lines[i].trim())) {
        items.push(`<li><p>${inlineMdToHtml(lines[i].trim().replace(/^\d+\.\s+/, ""))}</p></li>`);
        i++;
      }
      out.push(`<ol>${items.join("")}</ol>`);
      continue;
    }

    const para: string[] = [];
    while (
      i < lines.length &&
      lines[i].trim() !== "" &&
      !/^(#{1,3}\s+|[-*]\s+|\d+\.\s+|>\s+|```|---+$)/.test(lines[i].trim())
    ) {
      para.push(lines[i].trim());
      i++;
    }
    out.push(`<p>${inlineMdToHtml(para.join(" "))}</p>`);
  }

  return out.join("");
}

export function wordCount(html: string) {
  const text = clean(parse(html).textContent);
  return text ? text.split(" ").length : 0;
}

/**
 * Applies an AI proposal to the note HTML: replacements swap lines in place,
 * additions land at the end of the target section. Every touched block is marked
 * data-author="ai" so the editor shows who wrote it.
 */
export function applyProposal(html: string, proposal: AiProposal): { html: string; touched: string[] } {
  const body = parse(html);
  const doc = body.ownerDocument;
  const touched: string[] = [];

  for (const { from, to } of proposal.replace) {
    const target = Array.from(body.querySelectorAll("li, p")).find(
      (el) => clean(el.textContent) === clean(from) && !(el.tagName === "P" && el.parentElement?.tagName === "LI"),
    );
    if (!target) continue;
    if (target.tagName === "LI") {
      target.innerHTML = `<p>${esc(to)}</p>`;
    } else {
      target.textContent = to;
    }
    target.setAttribute("data-author", "ai");
    touched.push(to);
  }

  if (proposal.add.length) {
    const heading = Array.from(body.querySelectorAll("h2")).find(
      (h) => clean(h.textContent).toLowerCase() === proposal.section.toLowerCase(),
    );
    const items = proposal.add.map((t) => `<li data-author="ai"><p>${esc(t)}</p></li>`).join("");
    if (heading) {
      let last: Element = heading;
      let list: Element | null = null;
      let next = heading.nextElementSibling;
      while (next && next.tagName !== "H2") {
        if (next.tagName === "UL" && next.getAttribute("data-type") !== "taskList") list = next;
        last = next;
        next = next.nextElementSibling;
      }
      if (list) {
        list.insertAdjacentHTML("beforeend", items);
      } else {
        const ul = doc.createElement("ul");
        ul.innerHTML = items;
        last.after(ul);
      }
    } else {
      const block = `<h2 data-author="ai">${esc(proposal.section)}</h2><ul>${items}</ul>`;
      const actions = Array.from(body.querySelectorAll("h2")).find((h) => /action items/i.test(clean(h.textContent)));
      if (actions) actions.insertAdjacentHTML("beforebegin", block);
      else body.insertAdjacentHTML("beforeend", block);
      touched.push(proposal.section);
    }
    touched.push(...proposal.add);
  }

  return { html: body.innerHTML, touched };
}

/** Replaces the note's `# Title` line in raw Markdown (after optional frontmatter), or inserts one. */
export function replaceMarkdownTitle(raw: string, title: string): string {
  const lines = raw.replace(/\r\n/g, "\n").split("\n");
  let idx = 0;
  while (idx < lines.length && lines[idx].trim() === "") idx++;
  if (idx < lines.length && lines[idx].trim() === "---") {
    const end = lines.indexOf("---", idx + 1);
    if (end > idx) {
      idx = end + 1;
      while (idx < lines.length && lines[idx].trim() === "") idx++;
    }
  }
  const heading = `# ${title.replace(/\n/g, " ").trim()}`;
  if (idx < lines.length && lines[idx].startsWith("# ")) lines[idx] = heading;
  else lines.splice(idx, 0, heading, "");
  return lines.join("\n");
}
