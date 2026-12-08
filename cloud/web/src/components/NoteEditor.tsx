import * as React from "react";
import { EditorContent, Extension, useEditor, useEditorState, type Editor } from "@tiptap/react";
import { BubbleMenu } from "@tiptap/react/menus";
import StarterKit from "@tiptap/starter-kit";
import Placeholder from "@tiptap/extension-placeholder";
import TaskList from "@tiptap/extension-task-list";
import TaskItem from "@tiptap/extension-task-item";
import { Plugin, PluginKey } from "@tiptap/pm/state";
import { CheckSquare, Code, TextB, TextHTwo, TextItalic, TextStrikethrough } from "@phosphor-icons/react";
import { AgentSession } from "@/components/AgentSession";
import { Button } from "@/components/ui/button";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { MEETING_TEMPLATE_HTML } from "@/lib/portal-types";
import { cn } from "@/lib/utils";

export type NoteEditorHandle = {
  replaceContent: (html: string, highlight: string[]) => void;
  scrollToHeading: (text: string) => void;
  focusStart: () => void;
};

const AUTHORED = ["heading", "paragraph", "listItem", "taskItem", "blockquote"];
const skipAuthorReset = new PluginKey("skip-author-reset");

/**
 * Keeps `data-author="ai"` on blocks written by an agent. Typing inside one of
 * those blocks hands it over to you, so the gutter always tells the truth.
 */
const Authorship = Extension.create({
  name: "authorship",
  addGlobalAttributes() {
    return [
      {
        types: AUTHORED,
        attributes: {
          author: {
            default: null,
            keepOnSplit: false,
            parseHTML: (el) => el.getAttribute("data-author"),
            renderHTML: (attrs) => (attrs.author ? { "data-author": attrs.author } : {}),
          },
        },
      },
    ];
  },
  addProseMirrorPlugins() {
    return [
      new Plugin({
        key: new PluginKey("author-reset"),
        appendTransaction(transactions, _old, state) {
          const edits = transactions.filter((tr) => tr.docChanged && !tr.getMeta(skipAuthorReset) && !tr.getMeta("preventUpdate"));
          if (!edits.length) return null;
          const ranges: [number, number][] = [];
          for (const tr of edits) {
            tr.mapping.maps.forEach((map, i) => {
              map.forEach((_a, _b, start, end) => {
                const rest = tr.mapping.slice(i + 1);
                ranges.push([rest.map(start, -1), rest.map(end, 1)]);
              });
            });
          }
          const tr = state.tr;
          let changed = false;
          for (const [from, to] of ranges) {
            const a = Math.max(0, Math.min(from, state.doc.content.size));
            const b = Math.max(a, Math.min(to, state.doc.content.size));
            state.doc.nodesBetween(a, b, (node, pos) => {
              if (node.attrs.author && node.isTextblock) {
                tr.setNodeMarkup(pos, undefined, { ...node.attrs, author: null });
                changed = true;
              }
              if (node.attrs.author && (node.type.name === "listItem" || node.type.name === "taskItem")) {
                tr.setNodeMarkup(pos, undefined, { ...node.attrs, author: null });
                changed = true;
              }
            });
          }
          return changed ? tr.setMeta(skipAuthorReset, true) : null;
        },
      }),
    ];
  },
});

type SlashItem = { id: string; label: string; hint?: string; keys?: string; run: (e: Editor) => void };

const SLASH_ITEMS: SlashItem[] = [
  { id: "text", label: "Text", keys: "paragraph p", run: (e) => e.chain().focus().setParagraph().run() },
  { id: "h2", label: "Heading", hint: "##", keys: "h2 title", run: (e) => e.chain().focus().setHeading({ level: 2 }).run() },
  { id: "h3", label: "Subheading", hint: "###", keys: "h3", run: (e) => e.chain().focus().setHeading({ level: 3 }).run() },
  { id: "bullets", label: "Bulleted list", hint: "-", keys: "ul bullet", run: (e) => void (e.isActive("bulletList") || e.chain().focus().toggleBulletList().run()) },
  { id: "tasks", label: "Checklist", hint: "[ ]", keys: "todo task check action", run: (e) => void (e.isActive("taskList") || e.chain().focus().toggleTaskList().run()) },
  { id: "quote", label: "Quote", hint: ">", keys: "blockquote", run: (e) => void (e.isActive("blockquote") || e.chain().focus().toggleBlockquote().run()) },
  { id: "divider", label: "Divider", hint: "---", keys: "hr line separator", run: (e) => e.chain().focus().setHorizontalRule().run() },
  { id: "meeting", label: "Meeting template", keys: "attendees agenda", run: (e) => e.chain().focus().insertContent(MEETING_TEMPLATE_HTML).run() },
];

type SlashState = { open: boolean; query: string; index: number; top: number; left: number; above: boolean };
const CLOSED: SlashState = { open: false, query: "", index: 0, top: 0, left: 0, above: false };

export function NoteEditor({
  content,
  onChange,
  editable = true,
  ref,
}: {
  content: string;
  onChange: (html: string) => void;
  editable?: boolean;
  ref?: React.Ref<NoteEditorHandle>;
}) {
  const wrapRef = React.useRef<HTMLDivElement>(null);
  const [slash, setSlash] = React.useState<SlashState>(CLOSED);
  const slashRef = React.useRef(slash);
  slashRef.current = slash;
  const onChangeRef = React.useRef(onChange);
  onChangeRef.current = onChange;

  const filtered = React.useMemo(
    () => {
      const q = slash.query.trim().toLowerCase();
      return SLASH_ITEMS.filter((i) => `${i.label} ${i.keys ?? ""}`.toLowerCase().includes(q));
    },
    [slash.query],
  );
  const filteredRef = React.useRef(filtered);
  filteredRef.current = filtered;

  const runSlash = React.useCallback((ed: Editor, item: SlashItem) => {
    const { $from } = ed.state.selection;
    const before = $from.parent.textBetween(0, $from.parentOffset, undefined, "￼");
    const m = /\/[\w ]*$/.exec(before);
    if (m) ed.chain().focus().deleteRange({ from: $from.pos - m[0].length, to: $from.pos }).run();
    item.run(ed);
    setSlash(CLOSED);
  }, []);

  const editor = useEditor({
    immediatelyRender: true,
    editable,
    extensions: [
      StarterKit.configure({
        heading: { levels: [2, 3] },
        link: { openOnClick: false, autolink: true },
      }),
      TaskList,
      TaskItem.configure({ nested: true }),
      AgentSession,
      Authorship,
      Placeholder.configure({
        showOnlyCurrent: true,
        includeChildren: true,
        placeholder: ({ node }) => {
          if (node.type.name === "heading") return "Heading";
          return "Type / for blocks";
        },
      }),
    ],
    content,
    editorProps: {
      attributes: { "aria-label": "Note body", spellcheck: "true" },
      scrollMargin: { top: 120, bottom: 160, left: 0, right: 0 },
      scrollThreshold: { top: 120, bottom: 160, left: 0, right: 0 },
      handleKeyDown: (view, event) => {
        const s = slashRef.current;
        if (!s.open) return false;
        const items = filteredRef.current;
        if (event.key === "ArrowDown") {
          setSlash((p) => ({ ...p, index: (p.index + 1) % Math.max(items.length, 1) }));
          return true;
        }
        if (event.key === "ArrowUp") {
          setSlash((p) => ({ ...p, index: (p.index - 1 + items.length) % Math.max(items.length, 1) }));
          return true;
        }
        if (event.key === "Enter" && items[s.index]) {
          const ed = (view.dom as HTMLElement & { editor?: Editor }).editor;
          if (ed) runSlash(ed, items[s.index]);
          return true;
        }
        if (event.key === "Escape") {
          setSlash(CLOSED);
          return true;
        }
        return false;
      },
    },
    onUpdate: ({ editor: ed }) => {
      onChangeRef.current(ed.getHTML());
      updateSlash(ed);
    },
    onSelectionUpdate: ({ editor: ed }) => {
      if (slashRef.current.open) updateSlash(ed);
    },
    onBlur: () => {
      window.setTimeout(() => setSlash(CLOSED), 120);
    },
  });

  function updateSlash(ed: Editor) {
    const { $from, empty } = ed.state.selection;
    if (!empty) return setSlash(CLOSED);
    const before = $from.parent.textBetween(0, $from.parentOffset, undefined, "￼");
    const m = /(?:^|\s)\/([\w ]{0,20})$/.exec(before);
    if (!m || ed.isActive("codeBlock")) {
      if (slashRef.current.open) setSlash(CLOSED);
      return;
    }
    const wrap = wrapRef.current;
    if (!wrap) return;
    const caret = ed.view.coordsAtPos($from.pos);
    const box = wrap.getBoundingClientRect();
    const left = Math.min(Math.max(0, caret.left - box.left - 8), Math.max(0, box.width - 248));
    const above = window.innerHeight - caret.bottom < 330;
    setSlash((p) => ({
      open: true,
      query: m[1],
      index: p.open && p.query === m[1] ? p.index : 0,
      top: above ? caret.top - box.top - 8 : caret.bottom - box.top + 8,
      left,
      above,
    }));
  }

  React.useImperativeHandle(
    ref,
    () => ({
      replaceContent(html, highlight) {
        if (!editor) return;
        editor.commands.setContent(html, { emitUpdate: false });
        onChangeRef.current(editor.getHTML());
        const wanted = new Set(highlight.map((t) => t.trim()));
        requestAnimationFrame(() => {
          const els = Array.from(editor.view.dom.querySelectorAll<HTMLElement>('[data-author="ai"]')).filter((el) =>
            wanted.has((el.textContent ?? "").trim()),
          );
          els.forEach((el) => {
            el.classList.add("ai-fresh");
            window.setTimeout(() => el.classList.remove("ai-fresh"), 2600);
          });
          els[0]?.scrollIntoView({ behavior: "smooth", block: "center" });
        });
      },
      scrollToHeading(text) {
        if (!editor) return;
        const el = Array.from(editor.view.dom.querySelectorAll<HTMLElement>("h2")).find(
          (h) => (h.textContent ?? "").trim() === text,
        );
        if (el) {
          el.scrollIntoView({ behavior: "smooth", block: "start" });
          const pos = editor.view.posAtDOM(el, 0);
          editor.chain().focus().setTextSelection(pos).run();
        } else {
          editor.commands.focus("start");
        }
      },
      focusStart() {
        editor?.commands.focus("start");
      },
    }),
    [editor],
  );

  // Expose the editor on its DOM node so the key handler can reach commands.
  React.useEffect(() => {
    if (!editor) return;
    (editor.view.dom as HTMLElement & { editor?: Editor }).editor = editor;
  }, [editor]);

  return (
    <div ref={wrapRef} className="note-editor relative">
      {editor && <SelectionMenu editor={editor} />}
      <EditorContent editor={editor} />
      {slash.open && filtered.length > 0 && (
        <div
          role="listbox"
          aria-label="Blocks"
          className={cn(
            "glass-strong absolute z-30 w-60 rounded-lg p-1 animate-in fade-in-0 zoom-in-[0.98] duration-150",
            slash.above ? "origin-bottom-left -translate-y-full" : "origin-top-left",
          )}
          style={{ top: slash.top, left: slash.left }}
        >
          {filtered.map((item, i) => (
            <Button
              key={item.id}
              type="button"
              role="option"
              aria-selected={i === slash.index}
              variant="ghost"
              onMouseDown={(e) => {
                e.preventDefault();
                if (editor) runSlash(editor, item);
              }}
              onMouseEnter={() => setSlash((p) => ({ ...p, index: i }))}
              className={cn(
                "h-8 w-full justify-between rounded-md px-2.5 text-sm font-normal text-foreground hover:bg-transparent dark:hover:bg-transparent",
                i === slash.index && "bg-selected hover:bg-selected dark:hover:bg-selected",
              )}
            >
              <span>{item.label}</span>
              {item.hint && <span className="text-xs text-faint">{item.hint}</span>}
            </Button>
          ))}
        </div>
      )}
    </div>
  );
}

function SelectionMenu({ editor }: { editor: Editor }) {
  const state = useEditorState({
    editor,
    selector: ({ editor: e }) => ({
      bold: e.isActive("bold"),
      italic: e.isActive("italic"),
      strike: e.isActive("strike"),
      code: e.isActive("code"),
      heading: e.isActive("heading", { level: 2 }),
      tasks: e.isActive("taskList"),
    }),
  });

  const items = [
    { id: "bold", label: "Bold", keys: "⌘B", icon: TextB, active: state.bold, run: () => editor.chain().focus().toggleBold().run() },
    { id: "italic", label: "Italic", keys: "⌘I", icon: TextItalic, active: state.italic, run: () => editor.chain().focus().toggleItalic().run() },
    { id: "strike", label: "Strikethrough", keys: "⌘⇧S", icon: TextStrikethrough, active: state.strike, run: () => editor.chain().focus().toggleStrike().run() },
    { id: "code", label: "Inline code", keys: "⌘E", icon: Code, active: state.code, run: () => editor.chain().focus().toggleCode().run() },
    { id: "heading", label: "Heading", keys: "##", icon: TextHTwo, active: state.heading, run: () => editor.chain().focus().toggleHeading({ level: 2 }).run() },
    { id: "tasks", label: "Checklist", keys: "[ ]", icon: CheckSquare, active: state.tasks, run: () => editor.chain().focus().toggleTaskList().run() },
  ];

  return (
    <BubbleMenu
      editor={editor}
      options={{ placement: "top", offset: 10 }}
      shouldShow={({ editor: e, state: s }) => !s.selection.empty && e.isEditable && !e.isActive("codeBlock")}
      className="glass-strong z-40 flex items-center gap-0.5 rounded-lg p-1"
    >
      {items.map((item, i) => (
        <React.Fragment key={item.id}>
          {i === 4 && <span aria-hidden="true" className="mx-0.5 h-4 w-px bg-border" />}
          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                type="button"
                variant="ghost"
                size="icon-sm"
                aria-label={item.label}
                aria-pressed={item.active}
                onMouseDown={(e) => e.preventDefault()}
                onClick={item.run}
                className={cn(
                  "size-8 rounded-md text-muted-foreground hover:text-foreground active:scale-[0.96]",
                  item.active && "bg-selected text-foreground",
                )}
              >
                <item.icon className="size-4" weight={item.active ? "bold" : "regular"} />
              </Button>
            </TooltipTrigger>
            <TooltipContent side="bottom" sideOffset={8}>
              {item.label} <span className="opacity-60">{item.keys}</span>
            </TooltipContent>
          </Tooltip>
        </React.Fragment>
      ))}
    </BubbleMenu>
  );
}
