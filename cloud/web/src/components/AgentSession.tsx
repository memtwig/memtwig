import { Node, NodeViewContent, NodeViewWrapper, ReactNodeViewRenderer, mergeAttributes, type ReactNodeViewProps } from "@tiptap/react";
import { TextSelection } from "@tiptap/pm/state";
import { AgentAvatar, YouAvatar } from "@/components/AgentAvatar";
import { formatDay } from "@/lib/format";
import type { AgentId } from "@/lib/portal-types";

type SessionIdentity =
  | { kind: "agent"; agent: AgentId | "cursor"; name: string }
  | { kind: "you"; name: string }
  | { kind: "other"; name: string; initial: string };

const KNOWN: Record<string, { agent: AgentId | "cursor"; name: string }> = {
  claude: { agent: "claude", name: "Claude" },
  "claude-code": { agent: "claude-code", name: "Claude Code" },
  chatgpt: { agent: "chatgpt", name: "ChatGPT" },
  openai: { agent: "chatgpt", name: "ChatGPT" },
  gpt: { agent: "chatgpt", name: "ChatGPT" },
  gemini: { agent: "gemini", name: "Gemini" },
  cursor: { agent: "cursor", name: "Cursor" },
};

/** Maps a free-form `[date · source]` source to an avatar and a clean display name. */
export function resolveSessionSource(raw: string): SessionIdentity {
  const source = raw.trim();
  const key = source.toLowerCase().replace(/[\s_]+/g, "-");
  if (key === "you" || key === "user") return { kind: "you", name: "You" };
  const known = KNOWN[key];
  if (known) return { kind: "agent", ...known };
  const name = source === source.toLowerCase() ? source.charAt(0).toUpperCase() + source.slice(1) : source;
  const initial = (/[\p{L}\p{N}]/u.exec(source)?.[0] ?? "?").toUpperCase();
  return { kind: "other", name: name || "Unknown", initial };
}

/** "2026-10-07" -> "Oct 7, 2026"; "2026-12-02 14:03" -> "Dec 2, 14:03". */
function sessionDateLabel(date: string): string {
  const time = /\s(\d{2}:\d{2})$/.exec(date.trim())?.[1];
  const day = formatDay(date);
  return time ? `${day}, ${time}` : day;
}

function SessionAvatar({ identity }: { identity: SessionIdentity }) {
  if (identity.kind === "agent") return <AgentAvatar agent={identity.agent} size="sm" />;
  if (identity.kind === "you") return <YouAvatar size="sm" />;
  return (
    <span
      aria-hidden="true"
      className="inline-flex size-5 shrink-0 items-center justify-center rounded-full bg-secondary text-[0.625rem] font-medium text-muted-foreground ring-1 ring-border ring-inset"
    >
      {identity.initial}
    </span>
  );
}

function AgentSessionView({ node }: ReactNodeViewProps) {
  const source = String(node.attrs.source ?? "");
  const date = String(node.attrs.date ?? "");
  const identity = resolveSessionSource(source);
  const label = sessionDateLabel(date);
  return (
    <NodeViewWrapper as="section" className="agent-session" aria-label={`${identity.name}${label ? `, ${label}` : ""}`}>
      <header contentEditable={false} className="agent-session__header select-none">
        <span className="flex min-w-0 items-center gap-2">
          <SessionAvatar identity={identity} />
          <span className="truncate text-[0.8125rem] font-medium text-foreground/90">{identity.name}</span>
        </span>
        {label && (
          <time dateTime={date.replace(/\s+/, "T")} className="agent-session__date tabular">
            {label}
          </time>
        )}
      </header>
      <NodeViewContent className="agent-session__body" />
    </NodeViewWrapper>
  );
}

/**
 * A run of `- [date · source]` bullets rendered as one glass card. The source/date live on the node,
 * so the inner list holds only the bullet text and toMarkdown re-prefixes every item losslessly.
 */
export const AgentSession = Node.create({
  name: "agentSession",
  group: "block",
  content: "block+",
  defining: true,

  addAttributes() {
    const gap = (attr: string, data: string) => ({
      default: false,
      parseHTML: (el: HTMLElement) => el.getAttribute(data) === "true",
      renderHTML: (attrs: Record<string, unknown>) => (attrs[attr] ? { [data]: "true" } : {}),
    });
    return {
      source: { default: "", parseHTML: (el) => el.getAttribute("data-source") ?? "", renderHTML: () => ({}) },
      date: { default: "", parseHTML: (el) => el.getAttribute("data-date") ?? "", renderHTML: () => ({}) },
      gapBefore: gap("gapBefore", "data-gap-before"),
      gapAfter: gap("gapAfter", "data-gap-after"),
    };
  },

  parseHTML() {
    return [{ tag: "div[data-agent-session]" }];
  },

  renderHTML({ node, HTMLAttributes }) {
    return [
      "div",
      mergeAttributes(HTMLAttributes, {
        "data-agent-session": "true",
        "data-source": node.attrs.source,
        "data-date": node.attrs.date,
      }),
      0,
    ];
  },

  addNodeView() {
    return ReactNodeViewRenderer(AgentSessionView);
  },

  addKeyboardShortcuts() {
    const sessionDepth = (depth: number, at: (d: number) => { type: { name: string } }) => {
      for (let d = depth; d > 0; d--) if (at(d).type.name === this.name) return d;
      return -1;
    };
    return {
      // Backspace at the start of a card with no text left removes the card instead of leaving an empty shell.
      Backspace: ({ editor }) => {
        const { selection, schema } = editor.state;
        if (!selection.empty) return false;
        const { $from } = selection;
        const d = sessionDepth($from.depth, (n) => $from.node(n));
        if (d < 0 || $from.parentOffset !== 0) return false;
        const card = $from.node(d);
        if (card.textContent.length > 0) return false;
        return editor
          .chain()
          .command(({ tr }) => {
            const pos = $from.before(d);
            tr.replaceWith(pos, pos + card.nodeSize, schema.nodes.paragraph.create());
            tr.setSelection(TextSelection.near(tr.doc.resolve(pos + 1)));
            return true;
          })
          .run();
      },
      // Enter on an empty trailing paragraph inside a card exits below the card.
      Enter: ({ editor }) => {
        const { selection, schema } = editor.state;
        if (!selection.empty) return false;
        const { $from } = selection;
        const d = $from.depth - 1;
        if (d < 1 || $from.node(d).type.name !== this.name) return false;
        const card = $from.node(d);
        const para = $from.parent;
        if (para.type.name !== "paragraph" || para.content.size > 0) return false;
        if ($from.index(d) !== card.childCount - 1 || card.childCount < 2) return false;
        return editor
          .chain()
          .command(({ tr }) => {
            const cardPos = $from.before(d);
            const paraPos = $from.before();
            tr.delete(paraPos, paraPos + para.nodeSize);
            const after = tr.mapping.map(cardPos + card.nodeSize);
            tr.insert(after, schema.nodes.paragraph.create());
            tr.setSelection(TextSelection.near(tr.doc.resolve(after + 1)));
            return true;
          })
          .run();
      },
    };
  },
});
