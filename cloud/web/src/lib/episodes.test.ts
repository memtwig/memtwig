import { describe, expect, it } from "vitest";
import {
  episodeByteLength,
  episodeError,
  episodeRangeLabel,
  flattenTimeline,
  isForgetable,
  isValidScope,
  normalizeEpisodeText,
  normalizeScope,
  spanKey,
} from "@/lib/episodes";
import { ApiError, type EpisodeSpan } from "@/lib/api";

const leaf = (start: number): EpisodeSpan => ({ start, end: start + 1 });

describe("episode text", () => {
  it("collapses every whitespace run like the server", () => {
    expect(normalizeEpisodeText("  shipped\n\tthe   thing  ")).toBe("shipped the thing");
    expect(normalizeEpisodeText(" \n ")).toBe("");
  });

  it("counts UTF-8 bytes, not characters", () => {
    expect(episodeByteLength("")).toBe(0);
    expect(episodeByteLength("abc")).toBe(3);
    expect(episodeByteLength("è")).toBe(2);
    expect(episodeByteLength("🙂")).toBe(4);
  });
});

describe("scopes", () => {
  it("lowercases and trims", () => {
    expect(normalizeScope("  Work-1 ")).toBe("work-1");
  });

  it("accepts slugs and rejects everything else", () => {
    expect(isValidScope("default")).toBe(true);
    expect(isValidScope("Work-1")).toBe(true);
    expect(isValidScope("a_b")).toBe(true);
    expect(isValidScope("")).toBe(false);
    expect(isValidScope("   ")).toBe(false);
    expect(isValidScope("has space")).toBe(false);
    expect(isValidScope("-leading")).toBe(false);
    expect(isValidScope("a".repeat(65))).toBe(false);
    expect(isValidScope("a".repeat(64))).toBe(true);
  });
});

describe("timeline", () => {
  it("labels a leaf by index and a dyadic node by range and size", () => {
    expect(episodeRangeLabel({ start: 7, end: 8 })).toBe("#7");
    expect(episodeRangeLabel({ start: 0, end: 16 })).toBe("#0..15 (×16)");
  });

  it("keys spans by interval", () => {
    expect(spanKey({ start: 4, end: 8 })).toBe("4-8");
  });

  it("nests the two halves of every open node, recursively", () => {
    const spans: EpisodeSpan[] = [{ start: 0, end: 4 }, leaf(4)];
    const children: Record<string, EpisodeSpan[]> = {
      "0-4": [{ start: 0, end: 2 }, { start: 2, end: 4 }],
      "0-2": [leaf(0), leaf(1)],
    };
    const rows = flattenTimeline(spans, 0, children, new Set(["0-4", "0-2"])).map(
      (r) => `${r.span.start}-${r.span.end}@${r.depth}`,
    );
    expect(rows).toEqual(["0-4@0", "0-2@1", "0-1@2", "1-2@2", "2-4@1", "4-5@0"]);
  });

  it("keeps collapsed and not-yet-fetched nodes flat", () => {
    const spans: EpisodeSpan[] = [{ start: 0, end: 2 }, leaf(2)];
    const children: Record<string, EpisodeSpan[]> = { "0-2": [leaf(0), leaf(1)] };
    expect(flattenTimeline(spans, 0, children, new Set()).map((r) => r.depth)).toEqual([0, 0]);
    expect(flattenTimeline(spans, 0, {}, new Set(["0-2"])).map((r) => r.depth)).toEqual([0, 0]);
  });
});

describe("forget", () => {
  it("is offered on a live episode and on a finished summary", () => {
    expect(isForgetable(leaf(3))).toBe(true);
    expect(isForgetable({ start: 0, end: 4, summary: "four episodes" })).toBe(true);
  });

  it("is withheld where it would only append a no-op record", () => {
    expect(isForgetable({ start: 3, end: 4, forgotten: true })).toBe(false);
    expect(isForgetable({ start: 0, end: 4, pending: true })).toBe(false);
    expect(isForgetable({ start: 0, end: 4, summary: "stale", forgotten: true })).toBe(false);
  });
});

describe("episode errors", () => {
  it("shows the server's own validation sentence, with or without the episodic prefix", () => {
    expect(episodeError(new ApiError(400, "episodic: text is 281 bytes, maximum is 280 bytes"))).toBe(
      "Text is 281 bytes, maximum is 280 bytes",
    );
    expect(episodeError(new ApiError(400, "episodic:invalid scope \"x\""))).toBe('Invalid scope "x"');
    expect(episodeError(new ApiError(400, "invalid budget"))).toBe("Invalid budget");
    expect(episodeError(new ApiError(400, "start and end are required"))).toBe("Start and end are required");
    expect(
      episodeError(new ApiError(400, "write rejected: content contains potential secret(s): secret_assignment (line 1).")),
    ).toBe("Write rejected: content contains potential secret(s): secret_assignment (line 1).");
  });

  it("keeps the shared copy for codes and for other statuses", () => {
    expect(episodeError(new ApiError(400, "invalid_json"))).toBe("Something went wrong. Try again.");
    expect(episodeError(new ApiError(403, "write_permission_required"))).toBe(
      "Your workspace is read-only. Notes can be read and exported, not changed.",
    );
    expect(episodeError(new ApiError(0, "network_error"))).toBe(
      "Can't reach Memtwig Cloud. Check your connection and try again.",
    );
    expect(episodeError(new Error("boom"))).toBe("Something went wrong. Try again.");
  });

  it("spells out a 413 instead of reusing the import copy", () => {
    expect(episodeError(new ApiError(413, "payload_too_large"))).toBe(
      "That's too large to save. Shorten it and try again.",
    );
    expect(episodeError(new ApiError(413, "quota_exceeded"))).toBe(
      "Storage is full. Delete notes or upgrade to save this change.",
    );
  });
});

describe("router sections", () => {
  it("routes /episodes to the episodes section", async () => {
    // router.ts reads `window` at import time and vitest runs in node: stub what it touches.
    const g = globalThis as unknown as { window?: unknown };
    g.window = { addEventListener: () => {}, location: { pathname: "/episodes", search: "" } };
    const { SECTIONS, currentPath, sectionOf } = await import("@/lib/router");
    expect(SECTIONS).toContain("episodes");
    expect(currentPath()).toBe("episodes");
    expect(sectionOf("/episodes")).toBe("episodes");
    expect(sectionOf("/notes")).toBe("notes");
    expect(sectionOf("/billing")).toBe("account");
    expect(sectionOf("/unknown")).toBe("notes");
    delete g.window;
  });
});
