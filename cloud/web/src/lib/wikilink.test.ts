import { describe, expect, it } from "vitest";
import { markdownBodyToHtml, toMarkdown, wikiHref, wikiTargetFromHref } from "./note-utils";

describe("wikilinks", () => {
  it("parses [[target]] and [[target|label]] into wiki: links", () => {
    const html = markdownBodyToHtml("See [[projects/memtwig]] and [[work/acme|Acme]].");
    expect(html).toContain(`<a href="${wikiHref("projects/memtwig")}">projects/memtwig</a>`);
    expect(html).toContain(`<a href="${wikiHref("work/acme")}">Acme</a>`);
  });

  it("decodes targets with spaces", () => {
    expect(wikiTargetFromHref(wikiHref("notes/Idee varie"))).toBe("notes/Idee varie");
  });

  it.skipIf(typeof DOMParser === "undefined")("round-trips back to Markdown", () => {
    const md = toMarkdown("T", markdownBodyToHtml("See [[projects/memtwig]] and [[work/acme|Acme]]."));
    expect(md).toContain("[[projects/memtwig]]");
    expect(md).toContain("[[work/acme|Acme]]");
  });
});
