import * as React from "react";
import { toast } from "sonner";
import { DotsThree, List, Moon, NotePencil, SidebarSimple, Sun } from "@phosphor-icons/react";
import { api, errorMessage, type Graph, type NoteSummary } from "@/lib/api";
import { formatDay } from "@/lib/format";
import { applyProposal, parseStoredMarkdown, toMarkdown } from "@/lib/note-utils";
import { AGENTS, MEETING_TEMPLATE_HTML, type PortalNote } from "@/lib/portal-types";
import { navigate, useLocation, type Section } from "@/lib/router";
import { useTheme } from "@/lib/theme";
import { cn } from "@/lib/utils";
import { useWorkspace } from "@/lib/workspace";
import { AppRail } from "@/components/AppRail";
import { ContextPanel, type SyncState } from "@/components/ContextPanel";
import { NotePage } from "@/components/NotePage";
import type { NoteEditorHandle } from "@/components/NoteEditor";
import {
  countCompletedSetupSteps,
  INITIAL_ONBOARDING_STATE,
  OnboardingView,
  type OnboardingState,
} from "@/components/OnboardingView";
import { Sidebar } from "@/components/Sidebar";
import { ConnectView, CuratorView } from "@/components/WorkspaceViews";
import { AccountPage } from "@/views/AccountPage";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Sheet, SheetContent, SheetDescription, SheetTitle } from "@/components/ui/sheet";
import { Skeleton } from "@/components/ui/skeleton";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";

const GraphView = React.lazy(() => import("@/components/GraphView").then((m) => ({ default: m.GraphView })));

const isWide = () => window.matchMedia("(min-width: 1280px)").matches;
const isDesktop = () => window.matchMedia("(min-width: 768px)").matches;

function humanFolder(raw: string): string {
  const f = raw.trim().replace(/^\/+|\/+$/g, "");
  if (!f) return "Work";
  const top = f.split("/")[0].toLowerCase();
  if (top === "work" || top === "projects" || top === "meetings" || top === "clients" || top === "progetti" || top === "clienti") {
    return "Work";
  }
  if (top === "personal" || top === "personale" || top === "persona") return "Personal";
  if (top === "memory" || top === "decisions" || top === "ai-memory") return "AI memory";
  return top.charAt(0).toUpperCase() + top.slice(1);
}

const PROFILE_PATH = "persona/profile.md";

function buildProfileSeed(name: string, focus: string): string {
  const day = todayStamp();
  const who = name.trim() || "Me";
  const lines = [
    `# Profile`,
    `stato: attivo`,
    `valido dal: ${day}`,
    `Aggiornato: ${day}`,
    ``,
    `## About`,
    `- Name: ${who}`,
  ];
  if (focus) lines.push(`- Current focus: ${focus.replace(/\s+/g, " ")}`);
  lines.push(``, `<!-- memtwig:auto:start -->`, `<!-- memtwig:auto:end -->`, ``);
  return lines.join("\n");
}

function slugFolder(folder: string): string {
  const lower = folder.trim().toLowerCase();
  if (lower === "ai memory") return "memory";
  return lower.replace(/[^a-z0-9-]+/g, "-") || "work";
}

function todayStamp(): string {
  return new Date().toISOString().slice(0, 10);
}

type LoadedNoteData = {
  title: string;
  content: string;
  metaHeader: string;
  loaded: boolean;
  inAiContext?: boolean;
};

type ShellUI = { setImmersive: (v: boolean) => void };
const ShellCtx = React.createContext<ShellUI>({ setImmersive: () => {} });
export const useShellUI = () => React.useContext(ShellCtx);

export function Shell() {
  const { me, readOnly, notes: notesState, reloadNotes } = useWorkspace();
  const loc = useLocation();
  const section: Section = loc.section;
  const { theme, toggle: toggleTheme } = useTheme();
  const [immersive, setImmersive] = React.useState(false);
  const ui = React.useMemo(() => ({ setImmersive }), []);

  const onboardingKey = `memtwig-onboarding-done:${me.tenant.id}`;
  const initialDone = React.useMemo(() => {
    try {
      return localStorage.getItem(onboardingKey) === "1";
    } catch {
      return false;
    }
  }, [onboardingKey]);

  const [onboardingOpen, setOnboardingOpen] = React.useState<boolean>(
    () => loc.params.get("view") === "onboarding",
  );
  const [onboarding, setOnboarding] = React.useState<OnboardingState>(() => ({
    ...INITIAL_ONBOARDING_STATE,
    name: me.user.display_name?.trim() || me.user.email.split("@")[0] || "You",
    focus: "",
    connected: Boolean(
      me.tenant.trial_ends_at ||
        me.tenant.trial_started_at ||
        (me.tenant.plan && me.tenant.plan !== "trial"),
    ),
    completed: initialDone,
  }));

  const [loadedMap, setLoadedMap] = React.useState<Record<string, LoadedNoteData>>({});
  const [loadingPath, setLoadingPath] = React.useState<string | null>(null);
  const [graphData, setGraphData] = React.useState<Graph | null>(null);
  const [activePath, setActivePath] = React.useState<string | null>(() => loc.params.get("note"));
  const [query, setQuery] = React.useState("");
  const [searchOpen, setSearchOpen] = React.useState(false);
  const [sync, setSync] = React.useState<Record<string, SyncState>>({});
  const [sidebarOpen, setSidebarOpen] = React.useState(true);
  const [railOpen, setRailOpen] = React.useState(false);
  const [navSheet, setNavSheet] = React.useState(false);
  const [contextSheet, setContextSheet] = React.useState(false);
  const [confirmDelete, setConfirmDelete] = React.useState(false);
  const [scrolled, setScrolled] = React.useState(false);
  const [lifted, setLifted] = React.useState(false);

  const editorRef = React.useRef<NoteEditorHandle | null>(null);
  const titleRef = React.useRef<HTMLTextAreaElement>(null);
  const searchRef = React.useRef<HTMLInputElement>(null);
  const scrollerRef = React.useRef<HTMLDivElement>(null);
  const saveTimers = React.useRef<Record<string, number>>({});
  const focusTitleNext = React.useRef(false);
  const autoOpenedOnboarding = React.useRef(false);

  // Sync URL ?note= param into activePath
  React.useEffect(() => {
    const paramNote = loc.params.get("note");
    if (paramNote && paramNote !== activePath) {
      setActivePath(paramNote);
    }
  }, [loc.params, activePath]);

  // Fetch graph edges once notes are ready (used for linked notes & graph view)
  React.useEffect(() => {
    if (notesState.status !== "ready") return;
    let cancelled = false;
    void api
      .graph()
      .then((g) => {
        if (!cancelled) setGraphData(g);
      })
      .catch(() => {});
    return () => {
      cancelled = true;
    };
  }, [notesState.status, notesState.status === "ready" ? notesState.notes.length : 0]);

  const linksByPath = React.useMemo(() => {
    const map = new Map<string, string[]>();
    if (!graphData) return map;
    for (const e of graphData.edges ?? []) {
      const list = map.get(e.source) ?? [];
      if (!list.includes(e.target)) list.push(e.target);
      map.set(e.source, list);
    }
    return map;
  }, [graphData]);

  const rawSummaries: NoteSummary[] = notesState.status === "ready" ? notesState.notes : [];

  const portalNotes: PortalNote[] = React.useMemo(() => {
    return rawSummaries.map((s) => {
      const cached = loadedMap[s.path];
      const ts = s.updated ? Date.parse(s.updated) : 0;
      const folder = humanFolder(s.folder || s.path.split("/").slice(0, -1).join("/"));
      return {
        path: s.path,
        folder,
        title: cached ? cached.title : s.title || s.path.replace(/\.md$/, ""),
        updatedLabel: s.updated ? formatDay(s.updated) : "",
        updatedOrder: Number.isFinite(ts) ? ts : 0,
        source: folder === "AI memory" ? "claude" : "you",
        inAiContext: cached?.inAiContext ?? s.status !== "chiuso",
        reads: [],
        links: linksByPath.get(s.path) ?? [],
        content: cached ? cached.content : "",
        loaded: cached?.loaded ?? false,
        metaHeader: cached?.metaHeader ?? "",
        excerpt: s.excerpt,
      };
    });
  }, [rawSummaries, loadedMap, linksByPath]);

  // Pick first note when vault loads and nothing is selected
  React.useEffect(() => {
    if (notesState.status !== "ready") return;
    if (portalNotes.length === 0) {
      if (!onboarding.completed && !readOnly && !autoOpenedOnboarding.current) {
        autoOpenedOnboarding.current = true;
        setOnboardingOpen(true);
      }
      return;
    }
    if (!activePath || !portalNotes.some((n) => n.path === activePath)) {
      setActivePath(portalNotes[0].path);
    }
  }, [notesState.status, portalNotes, activePath, onboarding.completed, readOnly]);

  const note = portalNotes.find((n) => n.path === activePath) ?? portalNotes[0] ?? null;

  // Lazy-load full Markdown content for the active note
  React.useEffect(() => {
    if (!note || note.loaded || section !== "notes") return;
    let cancelled = false;
    setLoadingPath(note.path);
    void api
      .note(note.path)
      .then((full) => {
        if (cancelled) return;
        const parsed = parseStoredMarkdown(full.content, full.title || note.title);
        setLoadedMap((prev) => ({
          ...prev,
          [note.path]: {
            title: parsed.title,
            content: parsed.html,
            metaHeader: parsed.metaHeader,
            loaded: true,
            inAiContext: prev[note.path]?.inAiContext,
          },
        }));
      })
      .catch((err) => {
        if (!cancelled) toast.error(errorMessage(err));
      })
      .finally(() => {
        if (!cancelled) setLoadingPath((cur) => (cur === note.path ? null : cur));
      });
    return () => {
      cancelled = true;
    };
  }, [note?.path, note?.loaded, section]);

  const scheduleSave = React.useCallback(
    (path: string, title: string, html: string, metaHeader: string) => {
      if (readOnly) return;
      setSync((s) => (s[path] === "saving" ? s : { ...s, [path]: "saving" }));
      window.clearTimeout(saveTimers.current[path]);
      saveTimers.current[path] = window.setTimeout(() => {
        const md = toMarkdown(title, html, metaHeader);
        void api
          .saveNote(path, md)
          .then(() => {
            setSync((s) => ({ ...s, [path]: "synced" }));
          })
          .catch((err) => {
            setSync((s) => ({ ...s, [path]: "synced" }));
            toast.error(errorMessage(err));
          });
      }, 700);
    },
    [readOnly],
  );

  const handleTitle = React.useCallback(
    (nextTitle: string) => {
      if (!note || readOnly) return;
      const path = note.path;
      const html = note.content;
      const metaHeader = note.metaHeader ?? "";
      setLoadedMap((prev) => ({
        ...prev,
        [path]: {
          title: nextTitle,
          content: html,
          metaHeader,
          loaded: true,
          inAiContext: prev[path]?.inAiContext,
        },
      }));
      scheduleSave(path, nextTitle, html, metaHeader);
    },
    [note, readOnly, scheduleSave],
  );

  const handleContent = React.useCallback(
    (html: string) => {
      if (!note || readOnly) return;
      const path = note.path;
      const title = note.title;
      const metaHeader = note.metaHeader ?? "";
      setLoadedMap((prev) => ({
        ...prev,
        [path]: {
          title,
          content: html,
          metaHeader,
          loaded: true,
          inAiContext: prev[path]?.inAiContext,
        },
      }));
      scheduleSave(path, title, html, metaHeader);
    },
    [note, readOnly, scheduleSave],
  );

  const setSection = React.useCallback((s: Section) => {
    navigate(`/${s}`);
    setNavSheet(false);
    scrollerRef.current?.scrollTo({ top: 0 });
  }, []);

  const openNote = React.useCallback((path: string) => {
    setActivePath(path);
    navigate(`/notes?note=${encodeURIComponent(path)}`);
    setNavSheet(false);
    scrollerRef.current?.scrollTo({ top: 0 });
  }, []);

  const newNote = React.useCallback(
    async (template: "blank" | "meeting", opts?: { parentPath?: string; folder?: string }) => {
      if (readOnly) {
        toast.error("Workspace is read-only");
        return;
      }
      const id = Math.random().toString(36).slice(2, 7);
      const meeting = template === "meeting";
      const folder = opts?.folder ?? "Work";
      const dir = meeting ? "meetings" : slugFolder(folder);
      const path = `${dir}/${todayStamp()}-${id}.md`;
      const html = meeting ? MEETING_TEMPLATE_HTML : "";
      const title = meeting ? "Meeting notes" : "Untitled";
      const md = toMarkdown(title, html);
      try {
        await api.saveNote(path, md);
        setLoadedMap((prev) => ({
          ...prev,
          [path]: { title: meeting ? "Meeting notes" : "", content: html, metaHeader: "", loaded: true, inAiContext: true },
        }));
        await reloadNotes();
        focusTitleNext.current = true;
        openNote(path);
      } catch (err) {
        toast.error(errorMessage(err));
      }
    },
    [readOnly, reloadNotes, openNote],
  );

  React.useEffect(() => {
    if (focusTitleNext.current && section === "notes") {
      focusTitleNext.current = false;
      requestAnimationFrame(() => titleRef.current?.focus());
    }
  }, [activePath, section]);

  async function deleteNote() {
    if (!note || readOnly) return;
    const removedPath = note.path;
    try {
      await api.deleteNote(removedPath);
      setLoadedMap((prev) => {
        const copy = { ...prev };
        delete copy[removedPath];
        return copy;
      });
      setConfirmDelete(false);
      toast("Note deleted");
      await reloadNotes();
    } catch (err) {
      toast.error(errorMessage(err));
    }
  }

  function acceptProposal() {
    if (!note?.proposal || readOnly) return;
    const { html, touched } = applyProposal(note.content, note.proposal);
    editorRef.current?.replaceContent(html, touched);
    handleContent(html);
    toast.success(`Changes from ${AGENTS[note.proposal.agent].name} applied`);
  }

  function toggleContext(path: string) {
    const target = portalNotes.find((x) => x.path === path);
    if (!target) return;
    const next = !target.inAiContext;
    setLoadedMap((prev) => ({
      ...prev,
      [path]: {
        title: prev[path]?.title ?? target.title,
        content: prev[path]?.content ?? target.content,
        metaHeader: prev[path]?.metaHeader ?? target.metaHeader ?? "",
        loaded: prev[path]?.loaded ?? Boolean(target.loaded),
        inAiContext: next,
      },
    }));
    toast(next ? "Included in AI context" : "Hidden from AI context");
  }

  function toggleRail() {
    if (isWide()) setRailOpen((v) => !v);
    else setContextSheet(true);
  }

  function focusSearch() {
    setSearchOpen(true);
    if (isDesktop()) {
      setSidebarOpen(true);
      requestAnimationFrame(() => searchRef.current?.focus());
    } else {
      setNavSheet(true);
      requestAnimationFrame(() => searchRef.current?.focus());
    }
  }

  const shortcuts = React.useRef({ newNote, focusSearch, toggleRail });
  shortcuts.current = { newNote, focusSearch, toggleRail };
  React.useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (!(e.metaKey || e.ctrlKey)) return;
      const k = e.key.toLowerCase();
      if (k === "k") {
        e.preventDefault();
        shortcuts.current.focusSearch();
      } else if (k === "n" && !e.altKey && !e.shiftKey) {
        e.preventDefault();
        void shortcuts.current.newNote("blank");
      } else if (k === "\\") {
        e.preventDefault();
        setSidebarOpen((v) => !v);
      } else if (k === ".") {
        e.preventDefault();
        shortcuts.current.toggleRail();
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);

  React.useEffect(() => {
    const el = scrollerRef.current;
    if (!el) return;
    const onScroll = () => {
      setScrolled(el.scrollTop > 230);
      setLifted(el.scrollTop > 12);
    };
    onScroll();
    el.addEventListener("scroll", onScroll, { passive: true });
    return () => el.removeEventListener("scroll", onScroll);
  }, [section]);

  React.useEffect(() => () => Object.values(saveTimers.current).forEach((t) => window.clearTimeout(t)), []);

  function markOnboardingDone() {
    try {
      localStorage.setItem(onboardingKey, "1");
    } catch {
      /* ignore */
    }
    setOnboarding((prev) => ({ ...prev, completed: true }));
    setOnboardingOpen(false);
  }

  async function completeOnboarding() {
    const focusPath = "work/current-focus.md";
    if (!readOnly) {
      const focusText = onboarding.focus.trim();
      if (focusText) {
        const md = `# Current focus\nstato: attivo\nvalido dal: ${todayStamp()}\nAggiornato: ${todayStamp()}\n\n${focusText}\n`;
        try {
          await api.saveNote(focusPath, md);
        } catch (err) {
          toast.error(errorMessage(err));
        }
      }
      // Seed the canonical profile so MCP clients get it immediately and the nightly curator
      // only ever rewrites the auto block. Never clobber an existing/imported profile.
      const profileExists = rawSummaries.some((n) => n.path === PROFILE_PATH);
      if (!profileExists) {
        try {
          await api.saveNote(PROFILE_PATH, buildProfileSeed(onboarding.name, focusText));
        } catch {
          /* non-fatal: the curator will create it later */
        }
      }
      for (let i = 0; i < onboarding.importedFiles.length; i++) {
        const file = onboarding.importedFiles[i];
        const safeName = file.name.toLowerCase().replace(/[^a-z0-9-]+/g, "-").replace(/^-|-$/g, "") || `import-${i + 1}`;
        const p = `work/${safeName}.md`;
        const content = file.content.trim().startsWith("#") ? file.content : `# ${file.name}\n\n${file.content}\n`;
        try {
          await api.saveNote(p, content);
        } catch {
          /* continue remaining files */
        }
      }
      await reloadNotes();
    }
    markOnboardingDone();
    if (onboarding.focus.trim()) {
      openNote(focusPath);
    } else {
      setSection("notes");
    }
    toast.success("Workspace ready");
  }

  const setupDoneCount = countCompletedSetupSteps(onboarding);
  const setupProgress = onboarding.completed ? null : { done: setupDoneCount, total: 3 };
  const pendingCount = portalNotes.filter((n) => n.proposal).length;
  const userName = me.user.display_name?.trim() || me.user.email.split("@")[0] || "Workspace";
  const userInitial = userName.slice(0, 1).toUpperCase();

  const sidebarProps = {
    notes: portalNotes,
    activePath: note?.path ?? null,
    section,
    query,
    searchOpen,
    pendingCount,
    connectedCount: 0,
    userName,
    userEmail: me.user.email,
    readOnly,
    stubMode: me.stub_mode,
    setupProgress,
    onOpenOnboarding: () => {
      setNavSheet(false);
      setOnboardingOpen(true);
    },
    onSearchOpenChange: (open: boolean) => {
      setSearchOpen(open);
      if (open) requestAnimationFrame(() => searchRef.current?.focus());
    },
    onQuery: setQuery,
    onOpenNote: openNote,
    onSection: setSection,
    onNewNote: (t: "blank" | "meeting", opts?: { parentPath?: string; folder?: string }) => {
      void newNote(t, opts);
      setNavSheet(false);
    },
  };

  const showNote = section === "notes" && Boolean(note);
  const contextPanel = showNote && note ? (
    <ContextPanel
      note={note}
      notes={portalNotes}
      sync={sync[note.path] ?? "synced"}
      onToggleContext={() => toggleContext(note.path)}
      onJumpToHeading={(h) => {
        setContextSheet(false);
        editorRef.current?.scrollToHeading(h);
      }}
      onOpenNote={(p) => {
        setContextSheet(false);
        openNote(p);
      }}
    />
  ) : null;

  const iconBtn =
    "size-8 rounded-md text-muted-foreground hover:bg-hover hover:text-foreground dark:hover:bg-hover";

  if (onboardingOpen) {
    return (
      <ShellCtx.Provider value={ui}>
        <OnboardingView
          state={onboarding}
          theme={theme}
          mcpUrl={me.mcp_url || `${window.location.origin}/mcp`}
          onChange={(patch) => setOnboarding((prev) => ({ ...prev, ...patch }))}
          onToggleTheme={toggleTheme}
          onSkip={markOnboardingDone}
          onComplete={() => void completeOnboarding()}
          onImported={() => void reloadNotes()}
        />
      </ShellCtx.Provider>
    );
  }

  return (
    <ShellCtx.Provider value={ui}>
      <div className="shell-surface relative flex h-dvh overflow-hidden text-foreground">
        {!immersive && (
          <AppRail
            section={section}
            theme={theme}
            pendingCount={pendingCount}
            readOnly={readOnly}
            onSection={setSection}
            onNewNote={() => void newNote("blank")}
            onToggleTheme={toggleTheme}
            onOpenOnboarding={() => setOnboardingOpen(true)}
          />
        )}

        <div className="relative flex min-w-0 flex-1 overflow-hidden md:p-2.5 md:pl-2">
          <div className="relative flex min-h-0 min-w-0 flex-1 overflow-hidden md:rounded-[16px] md:border md:border-black/[0.08] md:bg-white/45 md:shadow-[0_14px_40px_-16px_rgb(15_23_42/0.16),inset_0_1px_0_rgb(255_255_255/0.8)] md:backdrop-blur-xl dark:md:border-white/[0.08] dark:md:bg-white/[0.025] dark:md:shadow-[0_20px_50px_-16px_rgb(0_0_0/0.7)]">
            <div
              className={cn(
                "relative z-10 hidden shrink-0 overflow-hidden transition-[width] duration-300 ease-[cubic-bezier(0.2,0,0,1)] motion-reduce:transition-none md:block",
                sidebarOpen ? "w-[252px]" : "w-0",
              )}
            >
              <Sidebar
                {...sidebarProps}
                searchRef={searchRef}
                onCollapse={() => setSidebarOpen(false)}
                className="w-[252px]"
              />
            </div>

            <main
              className={cn(
                "relative z-0 flex min-w-0 flex-1 gap-2 md:py-2 md:pr-2",
                !sidebarOpen && "md:pl-2",
              )}
            >
              <div className="relative flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden bg-background md:rounded-[12px] md:border md:border-border">
                <div aria-hidden="true" className="ambient pointer-events-none absolute inset-0" />
                <header className="pointer-events-none absolute inset-x-0 top-0 z-20 flex items-center justify-between gap-3 px-3 pt-3 pb-6 md:px-4">
                  <div
                    aria-hidden="true"
                    className={cn(
                      "top-fade absolute inset-0 -z-10 transition-opacity duration-300",
                      lifted && section !== "graph" ? "opacity-100" : "opacity-0",
                    )}
                  />
                  <div className="pointer-events-auto flex min-w-0 items-center gap-1">
                    <Button
                      variant="ghost"
                      size="icon-sm"
                      aria-label="Open menu"
                      onClick={() => setNavSheet(true)}
                      className={cn(iconBtn, "glass md:hidden")}
                    >
                      <List className="size-[18px]" />
                    </Button>
                    {!sidebarOpen && (
                      <Tooltip>
                        <TooltipTrigger asChild>
                          <Button
                            variant="ghost"
                            size="icon-sm"
                            aria-label="Show sidebar"
                            onClick={() => setSidebarOpen(true)}
                            className={cn(iconBtn, "glass hidden md:inline-flex")}
                          >
                            <SidebarSimple className="size-[18px]" />
                          </Button>
                        </TooltipTrigger>
                        <TooltipContent side="bottom">
                          Show sidebar <span className="opacity-60">⌘\</span>
                        </TooltipContent>
                      </Tooltip>
                    )}
                    {showNote && note && (
                      <nav
                        aria-label="Breadcrumb"
                        className="ml-1.5 hidden min-w-0 items-center gap-1 text-[0.8125rem] text-muted-foreground md:flex"
                      >
                        <span className="shrink-0 text-faint">{note.folder}</span>
                        {scrolled && (
                          <>
                            <span aria-hidden="true" className="text-faint/60">
                              /
                            </span>
                            <span className="truncate text-foreground/85">{note.title || "Untitled"}</span>
                          </>
                        )}
                      </nav>
                    )}
                  </div>

                  {(showNote || section !== "graph") && (
                    <div
                      className={cn(
                        "glass pointer-events-auto flex items-center gap-0.5 rounded-lg p-1",
                        !showNote && "md:hidden",
                      )}
                    >
                      {showNote && note && (
                        <Tooltip>
                          <TooltipTrigger asChild>
                            <Button
                              variant="ghost"
                              size="sm"
                              onClick={toggleRail}
                              aria-pressed={railOpen}
                              className="h-8 rounded-md px-2.5 text-[0.8125rem] font-normal text-foreground/85 hover:bg-hover hover:text-foreground dark:hover:bg-hover"
                            >
                              {!note.inAiContext
                                ? "Context off"
                                : sync[note.path] === "saving"
                                  ? "Saving"
                                  : "Context"}
                            </Button>
                          </TooltipTrigger>
                          <TooltipContent side="bottom">
                            AI context <span className="opacity-60">⌘.</span>
                          </TooltipContent>
                        </Tooltip>
                      )}
                      <Tooltip>
                        <TooltipTrigger asChild>
                          <Button
                            variant="ghost"
                            size="icon-sm"
                            aria-label={theme === "dark" ? "Light theme" : "Dark theme"}
                            onClick={toggleTheme}
                            className={cn(iconBtn, "md:hidden")}
                          >
                            {theme === "dark" ? <Sun className="size-[18px]" /> : <Moon className="size-[18px]" />}
                          </Button>
                        </TooltipTrigger>
                        <TooltipContent side="bottom">{theme === "dark" ? "Light theme" : "Dark theme"}</TooltipContent>
                      </Tooltip>
                      {showNote && note && (
                        <DropdownMenu>
                          <DropdownMenuTrigger asChild>
                            <Button variant="ghost" size="icon-sm" aria-label="Note actions" className={iconBtn}>
                              <DotsThree className="size-5" weight="bold" />
                            </Button>
                          </DropdownMenuTrigger>
                          <DropdownMenuContent align="end" sideOffset={8} className="w-52">
                            <DropdownMenuItem onSelect={() => toggleContext(note.path)}>
                              {note.inAiContext ? "Hide from AI context" : "Include in AI context"}
                            </DropdownMenuItem>
                            <DropdownMenuItem
                              onSelect={() => {
                                navigator.clipboard
                                  ?.writeText(toMarkdown(note.title, note.content, note.metaHeader))
                                  .catch(() => {});
                                toast.success("Markdown copied");
                              }}
                            >
                              Copy as Markdown
                            </DropdownMenuItem>
                            <DropdownMenuItem
                              onSelect={() => {
                                navigator.clipboard?.writeText(`memtwig://${note.path}`).catch(() => {});
                                toast.success("Link copied");
                              }}
                            >
                              Copy link
                            </DropdownMenuItem>
                            {!readOnly && (
                              <>
                                <DropdownMenuSeparator />
                                <DropdownMenuItem variant="destructive" onSelect={() => setConfirmDelete(true)}>
                                  Delete
                                </DropdownMenuItem>
                              </>
                            )}
                          </DropdownMenuContent>
                        </DropdownMenu>
                      )}
                    </div>
                  )}
                </header>

                {section === "graph" ? (
                  <div className="relative min-h-0 flex-1 overflow-hidden">
                    {portalNotes.length === 0 ? (
                      <div className="grid h-full place-items-center px-6 text-center">
                        <div className="space-y-3">
                          <p className="text-sm text-muted-foreground">No notes in your graph yet.</p>
                          {!readOnly && (
                            <Button variant="outline" onClick={() => void newNote("blank")}>
                              Create first note
                            </Button>
                          )}
                        </div>
                      </div>
                    ) : (
                      <React.Suspense
                        fallback={
                          <div className="flex h-full flex-col p-6 pt-20">
                            <Skeleton className="h-full rounded-xl bg-secondary" />
                          </div>
                        }
                      >
                        <GraphView notes={portalNotes} onOpenNote={openNote} />
                      </React.Suspense>
                    )}
                  </div>
                ) : (
                  <div ref={scrollerRef} className="scroll-thin relative min-h-0 flex-1 overflow-y-auto">
                    {section === "notes" && notesState.status === "loading" && (
                      <div className="mx-auto w-full max-w-[720px] space-y-4 px-6 pt-28 md:px-12">
                        <Skeleton className="h-12 w-2/3 bg-secondary" />
                        <Skeleton className="h-4 w-1/3 bg-secondary" />
                        <Skeleton className="mt-8 h-40 w-full bg-secondary" />
                      </div>
                    )}
                    {section === "notes" && notesState.status === "ready" && !note && (
                      <div className="grid min-h-[65vh] place-items-center px-6 text-center">
                        <div className="max-w-sm space-y-4">
                          <p className="text-lg font-medium text-foreground">Your workspace is empty</p>
                          <p className="text-sm text-muted-foreground">
                            Start with a note or run the setup guide to connect Claude, ChatGPT, or Gemini.
                          </p>
                          <div className="flex flex-wrap items-center justify-center gap-2 pt-1">
                            {!readOnly && (
                              <Button onClick={() => void newNote("blank")} className="gap-1.5">
                                <NotePencil className="size-4" />
                                New note
                              </Button>
                            )}
                            <Button variant="outline" onClick={() => setOnboardingOpen(true)}>
                              Setup guide
                            </Button>
                          </div>
                        </div>
                      </div>
                    )}
                    {showNote && note && (
                      <NotePage
                        key={note.path}
                        note={note}
                        childNotes={[]}
                        sync={sync[note.path] ?? "synced"}
                        readOnly={readOnly}
                        loading={loadingPath === note.path}
                        userInitial={userInitial}
                        editorRef={editorRef}
                        titleRef={titleRef}
                        onTitle={handleTitle}
                        onContent={handleContent}
                        onAccept={acceptProposal}
                        onDismiss={() => {}}
                        onOpenNote={openNote}
                        onAddSubpage={() => void newNote("blank", { folder: note.folder })}
                      />
                    )}
                    {section === "curator" && <CuratorView notes={portalNotes} onOpenNote={openNote} />}
                    {section === "connect" && (
                      <ConnectView notes={portalNotes} onOpenOnboarding={() => setOnboardingOpen(true)} />
                    )}
                    {section === "account" && (
                      <div className="pt-10 md:pt-12">
                        <AccountPage />
                      </div>
                    )}
                  </div>
                )}
              </div>

              {showNote && (
                <div
                  className={cn(
                    "relative z-10 hidden shrink-0 overflow-hidden transition-[width] duration-300 ease-[cubic-bezier(0.2,0,0,1)] motion-reduce:transition-none xl:block",
                    railOpen ? "w-[316px]" : "w-0",
                  )}
                >
                  <aside aria-label="AI context" className="h-full w-[316px]">
                    <div className="glass-strong scroll-thin h-full overflow-y-auto rounded-[12px] px-5 pt-5 pb-6">
                      {contextPanel}
                    </div>
                  </aside>
                </div>
              )}
            </main>
          </div>
        </div>

        <Sheet open={navSheet} onOpenChange={setNavSheet}>
          <SheetContent side="left" showClose={false} className="sidebar-surface gap-0 p-0" aria-describedby={undefined}>
            <SheetTitle className="sr-only">Workspace</SheetTitle>
            <Sidebar {...sidebarProps} className="w-full" />
          </SheetContent>
        </Sheet>

        <Sheet open={contextSheet} onOpenChange={setContextSheet}>
          <SheetContent side="right" className="scroll-thin overflow-y-auto px-5 pt-14 pb-8">
            <SheetTitle className="sr-only">AI context</SheetTitle>
            <SheetDescription className="sr-only">{note?.title}</SheetDescription>
            {contextPanel}
          </SheetContent>
        </Sheet>

        <AlertDialog open={confirmDelete} onOpenChange={setConfirmDelete}>
          <AlertDialogContent className="sm:max-w-sm">
            <AlertDialogHeader>
              <AlertDialogTitle className="font-medium">Delete “{note?.title || "Untitled"}”?</AlertDialogTitle>
              <AlertDialogDescription>{note?.path}</AlertDialogDescription>
            </AlertDialogHeader>
            <AlertDialogFooter>
              <AlertDialogCancel>Cancel</AlertDialogCancel>
              <AlertDialogAction variant="destructive" onClick={() => void deleteNote()}>
                Delete
              </AlertDialogAction>
            </AlertDialogFooter>
          </AlertDialogContent>
        </AlertDialog>
      </div>
    </ShellCtx.Provider>
  );
}
