import { ApiError, errorMessage, type EpisodeSpan } from "@/lib/api";

/** One episode (or summary) is one line capped at 280 UTF-8 bytes, like a tweet. */
export const MAX_EPISODE_BYTES = 280;

/** Timeline budgets offered in the UI: number of blocks the whole history is tiled into. */
export const EPISODE_BUDGETS = [12, 20, 32] as const;

const SCOPE_RE = /^[a-z0-9][a-z0-9_-]{0,63}$/;

/** Same normalisation as the server: every whitespace run collapses to one space. */
export function normalizeEpisodeText(text: string): string {
  return text.replace(/\s+/g, " ").trim();
}

export function episodeByteLength(text: string): number {
  return new TextEncoder().encode(text).length;
}

export function normalizeScope(scope: string): string {
  return scope.trim().toLowerCase();
}

/** A scope is a slug: lowercase letters, digits, dash and underscore, 1-64 chars. */
export function isValidScope(scope: string): boolean {
  return SCOPE_RE.test(normalizeScope(scope));
}

export function spanSize(span: { start: number; end: number }): number {
  return span.end - span.start;
}

export function spanKey(span: { start: number; end: number }): string {
  return `${span.start}-${span.end}`;
}

/**
 * Forgetting writes to the append-only log, so it must not be offered where it would only add a
 * no-op record: on a span that is already forgotten, and on a block with no summary yet (pending).
 */
export function isForgetable(span: EpisodeSpan): boolean {
  return !span.forgotten && (spanSize(span) <= 1 || !span.pending);
}

function sentence(text: string): string {
  const s = text.trim();
  return s.charAt(0).toUpperCase() + s.slice(1);
}

/**
 * Copy for a failed episode call. The episodic endpoints answer 400 with the server's own sentence
 * ("invalid budget", "start and end are required", a write rejected by the secret scanner), so show
 * that; error codes are snake_case without spaces, and they, like every other status, go through
 * the shared copy in errorMessage(). A 413 is spelled out here: the shared copy for quota_exceeded
 * talks about imports, which an episode write is not.
 */
export function episodeError(err: unknown): string {
  if (!(err instanceof ApiError)) return errorMessage(err);
  const code = err.code;
  if (err.status === 400) {
    if (code.startsWith("episodic:")) return sentence(code.slice("episodic:".length));
    if (code.includes(" ")) return sentence(code);
  }
  if (err.status === 413) {
    return code === "quota_exceeded"
      ? "Storage is full. Delete notes or upgrade to save this change."
      : "That's too large to save. Shorten it and try again.";
  }
  return errorMessage(err);
}

/** `#12` for a leaf, `#0..15 (×16)` for a dyadic node. */
export function episodeRangeLabel(span: { start: number; end: number }): string {
  return spanSize(span) <= 1 ? `#${span.start}` : `#${span.start}..${span.end - 1} (×${spanSize(span)})`;
}

export type TimelineRow = { span: EpisodeSpan; depth: number };

/**
 * Flattens the zoom tree for rendering: every open dyadic node is followed by its two
 * children, indented one level deeper. `children` holds the fetched halves, `open` the
 * expanded keys.
 */
export function flattenTimeline(
  spans: EpisodeSpan[],
  depth: number,
  children: Record<string, EpisodeSpan[]>,
  open: Set<string>,
): TimelineRow[] {
  const out: TimelineRow[] = [];
  for (const span of spans) {
    out.push({ span, depth });
    const kids = children[spanKey(span)];
    if (spanSize(span) > 1 && open.has(spanKey(span)) && kids) {
      out.push(...flattenTimeline(kids, depth + 1, children, open));
    }
  }
  return out;
}
