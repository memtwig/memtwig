import { describe, expect, it } from "vitest";
import {
  buildSections,
  canDropOnSection,
  canMoveInto,
  filterNodes,
  isAiFolderPath,
  isPrivatePath,
  movePathFor,
  sectionOfPath,
  type FolderNode,
  type TreeNode,
} from "@/lib/note-tree";
import { inAiContextOf } from "@/lib/notes";
import type { PortalNote } from "@/lib/portal-types";

function note(path: string, overrides: Partial<PortalNote> = {}): PortalNote {
  return {
    path,
    folder: "",
    title: path.replace(/\.md$/, ""),
    updatedLabel: "",
    updatedOrder: 0,
    source: "you",
    inAiContext: true,
    reads: [],
    links: [],
    content: "",
    ...overrides,
  };
}

const names = (nodes: TreeNode[] | null) => (nodes ?? []).map((n) => (n.kind === "folder" ? `dir:${n.path}` : n.path));

describe("private/ helpers", () => {
  it("recognises the private folder and everything under it", () => {
    expect(isPrivatePath("private")).toBe(true);
    expect(isPrivatePath("private/secret.md")).toBe(true);
    expect(isPrivatePath("private/tax/2025.md")).toBe(true);
    expect(isPrivatePath("Private/secret.md")).toBe(true);
    expect(isPrivatePath("/private/secret.md")).toBe(true);
  });

  it("does not treat other paths as private", () => {
    expect(isPrivatePath("notes/private.md")).toBe(false);
    expect(isPrivatePath("private-notes/a.md")).toBe(false);
    expect(isPrivatePath("work/private/a.md")).toBe(false);
    expect(isPrivatePath("")).toBe(false);
  });

  it("derives AI context from the server flag, then from the path", () => {
    expect(inAiContextOf({ path: "notes/a.md", in_ai_context: false })).toBe(false);
    expect(inAiContextOf({ path: "private/a.md", in_ai_context: true })).toBe(true);
    expect(inAiContextOf({ path: "private/a.md" })).toBe(false);
    expect(inAiContextOf({ path: "work/a.md" })).toBe(true);
  });

  it("moves a note into private with a free file name", () => {
    const existing = new Set(["private/secret.md", "work/secret.md"]);
    expect(movePathFor("work/secret.md", "private", existing)).toBe("private/secret-2.md");
    expect(movePathFor("private/secret.md", "private", existing)).toBe("private/secret.md");
  });
});

describe("sectionOfPath", () => {
  it("puts AI folders in AI notes", () => {
    for (const dir of ["persona", "projects", "decisions", "inbox", "imported"]) {
      expect(isAiFolderPath(dir)).toBe(true);
      expect(sectionOfPath(dir)).toBe("ai");
      expect(sectionOfPath(`${dir}/a.md`)).toBe("ai");
    }
    expect(isAiFolderPath("work/persona")).toBe(false);
    expect(isAiFolderPath("persona.md")).toBe(false);
  });

  it("puts private, user folders and root notes in their sections", () => {
    expect(sectionOfPath("private/a.md")).toBe("private");
    expect(sectionOfPath("notes/a.md")).toBe("personal");
    expect(sectionOfPath("work/a.md")).toBe("personal");
    expect(sectionOfPath("work/persona/a.md")).toBe("personal");
    expect(sectionOfPath("root.md")).toBe("personal");
  });
});

describe("buildSections", () => {
  const notes = [
    note("notes/my-note.md"),
    note("notes/zeta.md"),
    note("work/plan.md"),
    note("work/q3/roadmap.md"),
    note("root.md"),
    note("persona/profile.md"),
    note("projects/memtwig.md"),
    note("decisions/adr-1.md"),
    note("inbox/idea.md"),
    note("imported/chatgpt/a.md"),
    note("private/secret.md"),
    note("private/tax/2025.md"),
  ];
  const sections = buildSections(notes, ["work", "work/q3", "inbox"], "name-asc");
  const [personal, ai, priv] = sections;

  it("returns the three sections in order", () => {
    expect(sections.map((s) => s.id)).toEqual(["personal", "ai", "private"]);
    expect(sections.map((s) => s.title)).toEqual(["Personal notes", "AI notes", "Private"]);
  });

  it("lifts notes/ into Personal notes without a redundant folder row", () => {
    expect(names(personal.children)).toEqual([
      "dir:work",
      "notes/my-note.md",
      "notes/zeta.md",
      "root.md",
    ]);
  });

  it("keeps user folders and their counts under Personal notes", () => {
    const work = personal.children.find((n): n is FolderNode => n.kind === "folder" && n.path === "work");
    expect(work?.noteCount).toBe(2);
    expect(names(work?.children ?? [])).toEqual(["dir:work/q3", "work/plan.md"]);
  });

  it("orders AI folders logically, with labels and real paths", () => {
    expect(ai.children.map((n) => (n.kind === "folder" ? [n.path, n.label, n.noteCount] : n.path))).toEqual([
      ["persona", "Profile & Persona", 1],
      ["projects", "Projects", 1],
      ["decisions", "Decisions", 1],
      ["inbox", "Inbox", 1],
      ["imported", "Imported", 1],
    ]);
  });

  it("flattens private/ and keeps its subfolders", () => {
    expect(names(priv.children)).toEqual(["dir:private/tax", "private/secret.md"]);
    expect(priv.noteCount).toBe(2);
  });

  it("counts notes per section", () => {
    expect(personal.noteCount).toBe(5);
    expect(ai.noteCount).toBe(5);
    expect(priv.noteCount).toBe(2);
  });

  it("keeps empty folders listed by the server", () => {
    const withEmpty = buildSections([note("notes/a.md")], ["work", "inbox"], "name-asc");
    expect(names(withEmpty[0].children)).toEqual(["dir:work", "notes/a.md"]);
    expect(names(withEmpty[1].children)).toEqual(["dir:inbox"]);
    expect(withEmpty[2].children).toEqual([]);
    expect(withEmpty[2].noteCount).toBe(0);
  });

  it("points new notes and drops at the physical folders", () => {
    expect(sections.map((s) => s.newNoteDir)).toEqual(["notes", "inbox", "private"]);
    expect(sections.map((s) => s.dropDir)).toEqual(["notes", undefined, "private"]);
  });

  it("merges case-variant private and AI folders without dropping notes or skewing counts", () => {
    const mixed = buildSections(
      [
        note("notes/mine.md"),
        note("private/a.md"),
        note("Private/b.md"),
        note("projects/one.md"),
        note("Projects/two.md"),
      ],
      ["private", "Private", "projects", "Projects"],
      "name-asc",
    );
    expect(mixed[0].noteCount).toBe(1);
    expect(mixed[1].noteCount).toBe(2);
    expect(mixed[2].noteCount).toBe(2);
    expect(names(mixed[2].children)).toEqual(["private/a.md", "Private/b.md"]);
  });

  it("keeps folders first when sorting by name", () => {
    const desc = buildSections([note("notes/a.md"), note("notes/z.md")], ["work"], "name-desc");
    expect(names(desc[0].children)).toEqual(["dir:work", "notes/z.md", "notes/a.md"]);
  });
});

describe("filterNodes", () => {
  const nodes = buildSections(
    [note("notes/alpha.md", { title: "Alpha", content: "launch plan" }), note("work/beta.md", { title: "Beta" }), note("persona/profile.md", { title: "Profile" })],
    ["work"],
    "name-asc",
  )[0].children;

  it("keeps matching notes and the folders leading to them", () => {
    expect(names(filterNodes(nodes, "beta"))).toEqual(["dir:work"]);
    expect(names(filterNodes(nodes, "launch"))).toEqual(["notes/alpha.md"]);
  });

  it("returns null when nothing matches and everything for an empty query", () => {
    expect(filterNodes(nodes, "nothing")).toBeNull();
    expect(filterNodes(nodes, "  ")).toBe(nodes);
  });
});

describe("drop rules", () => {
  it("lets notes move into a different folder only", () => {
    expect(canMoveInto("work/a.md", "private")).toBe(true);
    expect(canMoveInto("private/a.md", "private")).toBe(false);
    expect(canMoveInto("private/a.md", "notes")).toBe(true);
  });

  it("keeps folders out of themselves and their subfolders, and blocks moving structural folders", () => {
    expect(canMoveInto("work", "private")).toBe(true);
    expect(canMoveInto("work", "work")).toBe(false);
    expect(canMoveInto("work", "work/q3")).toBe(false);
    expect(canMoveInto("projects", "work")).toBe(false);
    expect(canMoveInto("persona", "private")).toBe(false);
    expect(canMoveInto("private", "work")).toBe(false);
  });

  it("accepts notes on Personal notes and Private, never on AI notes", () => {
    expect(canDropOnSection("work/a.md", "private")).toBe(true);
    expect(canDropOnSection("private/a.md", "private")).toBe(false);
    expect(canDropOnSection("private/a.md", "personal")).toBe(true);
    expect(canDropOnSection("notes/a.md", "personal")).toBe(false);
    expect(canDropOnSection("work/a.md", "ai")).toBe(false);
  });

  it("keeps section-defining folders where they are", () => {
    expect(canDropOnSection("work", "private")).toBe(true);
    for (const folder of ["notes", "private", "persona", "projects", "decisions", "inbox", "imported"]) {
      expect(canDropOnSection(folder, "private")).toBe(false);
      expect(canDropOnSection(folder, "personal")).toBe(false);
    }
  });
});
