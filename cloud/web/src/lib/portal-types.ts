export type AgentId = "claude" | "chatgpt" | "gemini" | "claude-code";
export type NoteSource = "you" | AgentId;

export const AGENTS: Record<AgentId, { name: string; initial: string }> = {
  claude: { name: "Claude", initial: "C" },
  chatgpt: { name: "ChatGPT", initial: "G" },
  gemini: { name: "Gemini", initial: "G" },
  "claude-code": { name: "Claude Code", initial: "K" },
};

export type AiProposal = {
  id: string;
  agent: AgentId;
  origin: string;
  createdAt: string;
  section: string;
  replace: { from: string; to: string }[];
  add: string[];
};

export type ReadEvent = { agent: AgentId; when: string; query?: string };

export type PortalNote = {
  path: string;
  folder: string;
  parentPath?: string;
  title: string;
  updatedLabel: string;
  updatedOrder: number;
  source: NoteSource;
  origin?: string;
  /** False for notes under `private/`; missing on older servers. */
  in_ai_context?: boolean;
  inAiContext: boolean;
  reads: ReadEvent[];
  links: string[];
  proposal?: AiProposal;
  /** HTML representation for Tiptap editor (populated on note load or creation). */
  content: string;
  /** True once full content has been fetched from /api/v1/note. */
  loaded?: boolean;
  /** Preserved metadata header lines (e.g. stato:, valido dal:, Aggiornato:) placed after # Title. */
  metaHeader?: string;
  /** Excerpt from /api/v1/notes summary for search before full content load. */
  excerpt?: string;
};

export const MEETING_TEMPLATE_HTML =
  `<h2>Attendees</h2><p></p><h2>Notes</h2><ul><li><p></p></li></ul><h2>Action items</h2><ul data-type="taskList"><li data-type="taskItem" data-checked="false"><p></p></li></ul>`;
