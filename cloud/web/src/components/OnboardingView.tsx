import * as React from "react";
import { toast } from "sonner";
import {
  ArrowUpRight,
  Check,
  CircleNotch,
  Copy,
  FileText,
  Moon,
  Sparkle,
  Sun,
  UploadSimple,
  X,
} from "@phosphor-icons/react";
import { BrandMark } from "@/components/BrandMark";
import { ServiceIcon } from "@/components/ServiceIcons";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import type { AgentId } from "@/lib/portal-types";
import {
  api,
  errorMessage,
  type BootstrapPasteResult,
  type MagicPrompt,
  type NoteSummary,
  type PasteSource,
} from "@/lib/api";
import {
  APP_INSTRUCTIONS,
  CHAT_DEFAULT_MEMORY_PROMPT,
  DEFAULT_MEMORY_TEST_SUFFIX,
  INSTRUCTIONS_SETTINGS_URLS,
} from "@/lib/app-instructions";
import { importStatusLabel, isArchiveOrJson, useImportJob } from "@/lib/useImport";
import { cn } from "@/lib/utils";

export type OnboardingClient = "claude" | "chatgpt" | "gemini" | "cursor" | "claude-code";

export type OnboardingState = {
  step: 0 | 1 | 2;
  name: string;
  focus: string;
  importedFiles: { name: string; content: string }[];
  client: OnboardingClient;
  connected: boolean;
  verified: boolean;
  proposalAccepted: boolean;
  completed: boolean;
};

export const INITIAL_ONBOARDING_STATE: OnboardingState = {
  step: 0,
  name: "",
  focus: "",
  importedFiles: [],
  client: "claude",
  connected: false,
  verified: false,
  proposalAccepted: false,
  completed: false,
};

const MCP_URL = "https://app.memtwig.com/mcp";

const STEPS: Array<{ index: 0 | 1 | 2; label: string; shortLabel: string }> = [
  { index: 0, label: "Set up your context", shortLabel: "Context" },
  { index: 1, label: "Connect your chat", shortLabel: "Connect" },
  { index: 2, label: "Test live memory", shortLabel: "Verify" },
];

const EXAMPLES = [
  "Planning a product launch for Q1, tracking decisions, open questions, and weekly priorities in one place.",
  "Managing several client projects, capturing meeting notes, scope changes, and next steps without repeating context in every chat.",
  "Researching a new topic, saving key takeaways from articles and papers, and drafting essays with my AI assistants.",
];

function buildClients(mcpUrl: string): Array<{
  id: OnboardingClient;
  label: string;
  agentId: AgentId;
  value: string;
  where: string;
  copyLabel: string;
  openUrl?: string;
  openLabel?: string;
  /** Where the paste-ready APP_INSTRUCTIONS go so the assistant uses memtwig without @-mentions. */
  instructionsWhere: string;
  /** Settings page opened by "Copy & open settings" (documented URLs only, see app-instructions.ts). */
  instructionsUrl?: string;
  /** One-time approval guidance to avoid repeated Allow prompts per host app. */
  permissionsTip?: string;
}> {
  return [
    {
      id: "claude",
      label: "Claude",
      agentId: "claude",
      value: mcpUrl,
      where: "Customize → Connectors → Add custom connector",
      instructionsWhere: "Settings → Your Claude → Instructions",
      instructionsUrl: INSTRUCTIONS_SETTINGS_URLS.claude,
      permissionsTip:
        "Skip approval popups once: right after adding Memtwig in Customize → Connectors, open Memtwig → Tool permissions and set Read-only tools and Save to Memory to Always allow (keep Remove from Memory on Ask).",
      copyLabel: "Copy URL",
      openUrl: "https://claude.ai/customize/connectors",
      openLabel: "Open Claude Connectors",
    },
    {
      id: "chatgpt",
      label: "ChatGPT",
      agentId: "chatgpt",
      value: mcpUrl,
      where: "Apps → Create custom connector (or Settings → Apps & Connectors)",
      instructionsWhere: "Settings → Personalization → Custom instructions",
      instructionsUrl: INSTRUCTIONS_SETTINGS_URLS.chatgpt,
      permissionsTip:
        "Read-only memory lookups run without prompts. When ChatGPT asks to confirm Save to Memory, check “Remember for this conversation”.",
      copyLabel: "Copy URL",
      openUrl: "https://chatgpt.com/apps",
      openLabel: "Open ChatGPT Apps",
    },
    {
      id: "gemini",
      label: "Gemini",
      agentId: "gemini",
      value: mcpUrl,
      where: "Connected apps → Add MCP server",
      instructionsWhere: "Settings → Personal context → Your instructions for Gemini",
      instructionsUrl: INSTRUCTIONS_SETTINGS_URLS.gemini,
      permissionsTip:
        "On the first memory call, pick “Always allow” when Gemini asks for permission so future lookups stay silent.",
      copyLabel: "Copy URL",
      openUrl: "https://gemini.google.com/apps",
      openLabel: "Open Gemini Apps",
    },
    {
      id: "cursor",
      label: "Cursor",
      agentId: "claude-code",
      value: `{"mcpServers":{"memtwig":{"url":"${mcpUrl}"}}}`,
      where: "Settings → MCP → Add new global server",
      instructionsWhere: "Settings → Rules → User Rules",
      copyLabel: "Copy JSON",
    },
    {
      id: "claude-code",
      label: "Claude Code",
      agentId: "claude-code",
      value: `claude mcp add --transport http memtwig ${mcpUrl}`,
      where: "Run in terminal, then authorize via /mcp",
      instructionsWhere: "Add it to ~/.claude/CLAUDE.md",
      copyLabel: "Copy command",
    },
  ];
}

export function countCompletedSetupSteps(state: OnboardingState): number {
  let n = 0;
  if (state.focus.trim().length > 0 || state.importedFiles.length > 0) n += 1;
  if (state.connected) n += 1;
  if (state.verified) n += 1;
  return n;
}

export function OnboardingView({
  state,
  theme,
  mcpUrl = MCP_URL,
  onChange,
  onToggleTheme,
  onSkip,
  onComplete,
  onImported,
}: {
  state: OnboardingState;
  theme: "light" | "dark";
  mcpUrl?: string;
  onChange: (patch: Partial<OnboardingState>) => void;
  onToggleTheme: () => void;
  onSkip: () => void;
  onComplete: () => void;
  /** Called after a .zip/.json import finishes so the workspace can reload its notes. */
  onImported?: () => void;
}) {
  const CLIENTS = React.useMemo(() => buildClients(mcpUrl), [mcpUrl]);
  const [copiedKey, setCopiedKey] = React.useState<string | null>(null);
  const [exampleIndex, setExampleIndex] = React.useState(0);
  const [syncedNote, setSyncedNote] = React.useState<{ title: string; path: string } | null>(null);
  const [verifyPhase, setVerifyPhase] = React.useState<"idle" | "done">(
    state.verified ? "done" : "idle",
  );
  const fileInputRef = React.useRef<HTMLInputElement>(null);
  const [dragging, setDragging] = React.useState(false);
  const [seedMode, setSeedMode] = React.useState<"paste" | "import">("paste");
  const [pasteSource, setPasteSource] = React.useState<PasteSource>("chatgpt");
  const [pasteText, setPasteText] = React.useState("");
  const [extractPrompt, setExtractPrompt] = React.useState<string | null>(null);
  const [pasting, setPasting] = React.useState(false);
  const [pasteResult, setPasteResult] = React.useState<BootstrapPasteResult | null>(null);
  const [magic, setMagic] = React.useState<MagicPrompt | null>(null);
  const [includeDefaultRule, setIncludeDefaultRule] = React.useState(true);

  const refreshMagic = React.useCallback(async () => {
    try {
      setMagic(await api.magicPrompt());
    } catch {
      /* best effort: falls back to the sample prompt */
    }
  }, []);

  const importJob = useImportJob(
    (job) => {
      if (job.status === "completed") {
        toast.success(`${job.notes_imported} ${job.notes_imported === 1 ? "note" : "notes"} imported`);
        onImported?.();
        void refreshMagic();
      } else {
        toast.error(job.error_message || "Import failed");
      }
    },
    () => {
      toast.success("Your Second Brain is ready to test");
      onImported?.();
      void refreshMagic();
    },
  );

  React.useEffect(() => {
    const lang = navigator.language?.toLowerCase().startsWith("it") ? "it" : "en";
    let alive = true;
    api
      .bootstrapPrompt(lang)
      .then((res) => alive && setExtractPrompt(res.prompt))
      .catch(() => alive && setExtractPrompt(null));
    void refreshMagic();
    return () => {
      alive = false;
    };
  }, [refreshMagic]);

  const buildSecondBrain = async () => {
    if (pasting || pasteText.trim().length < 20) return;
    setPasting(true);
    try {
      const res = await api.bootstrapPaste(pasteText, pasteSource);
      setPasteResult(res);
      const total = res.notes_created + res.notes_updated;
      toast.success(`Second Brain ready · ${total} ${total === 1 ? "note" : "notes"}`);
      onChange({ focus: state.focus || res.top_project || "" });
      onImported?.();
      void refreshMagic();
    } catch (err) {
      toast.error(errorMessage(err));
    } finally {
      setPasting(false);
    }
  };
  const timersRef = React.useRef<number[]>([]);

  React.useEffect(() => {
    return () => {
      timersRef.current.forEach((t) => window.clearTimeout(t));
    };
  }, []);

  React.useEffect(() => {
    if (state.verified && verifyPhase !== "done") setVerifyPhase("done");
  }, [state.verified, verifyPhase]);

  const activeClientId = state.client;
  const stepNow = state.step;
  const connectedNow = state.connected;
  const verifiedNow = state.verified;
  const onChangeRef = React.useRef(onChange);
  const onImportedRef = React.useRef(onImported);
  onChangeRef.current = onChange;
  onImportedRef.current = onImported;

  // Step 2: poll tenant until the first MCP link starts the trial.
  React.useEffect(() => {
    if (stepNow !== 1 || connectedNow) return;
    let cancelled = false;
    const tick = async () => {
      try {
        const me = await api.me();
        const linked = Boolean(
          me.tenant.trial_ends_at ||
            me.tenant.trial_started_at ||
            (me.tenant.plan && me.tenant.plan !== "trial"),
        );
        if (cancelled || !linked) return;
        const label = CLIENTS.find((c) => c.id === activeClientId)?.label ?? "Chat";
        onChangeRef.current({ connected: true });
        toast.success(`${label} connected · 14-day trial active`);
      } catch {
        /* transient; retry on next tick */
      }
    };
    void tick();
    const id = window.setInterval(() => void tick(), 3000);
    return () => {
      cancelled = true;
      window.clearInterval(id);
    };
  }, [stepNow, connectedNow, activeClientId, CLIENTS]);

  // Step 3: baseline notes, then poll for a new or changed note.
  React.useEffect(() => {
    if (stepNow !== 2 || verifiedNow) return;
    let cancelled = false;
    let baseline: Map<string, string> | null = null;
    const key = (n: { updated: string; size_bytes: number }) => `${n.updated}|${n.size_bytes}`;
    const tick = async () => {
      try {
        const res = await api.notes();
        if (cancelled) return;
        const list: NoteSummary[] = res.notes ?? [];
        if (!baseline) {
          baseline = new Map(list.map((n) => [n.path, key(n)]));
          return;
        }
        const changed = list.find((n) => baseline!.get(n.path) !== key(n));
        if (!changed) return;
        setSyncedNote({ title: changed.title || changed.path, path: changed.path });
        setVerifyPhase("done");
        onChangeRef.current({ connected: true, verified: true });
        onImportedRef.current?.();
      } catch {
        /* transient; retry on next tick */
      }
    };
    void tick();
    const id = window.setInterval(() => void tick(), 3000);
    return () => {
      cancelled = true;
      window.clearInterval(id);
    };
  }, [stepNow, verifiedNow]);

  const activeClient = CLIENTS.find((c) => c.id === state.client) ?? CLIENTS[0];
  const isConsumerChat =
    activeClient.id === "claude" || activeClient.id === "chatgpt" || activeClient.id === "gemini";
  const samplePrompt =
    pasteResult?.magic_prompt ||
    (magic?.top_project ? magic.prompt : "") ||
    "What am I focused on right now? Also save a note that my chat is connected.";
  const promptLang = magic?.lang === "it" ? "it" : "en";
  const effectiveSamplePrompt =
    includeDefaultRule && isConsumerChat
      ? `${samplePrompt}${DEFAULT_MEMORY_TEST_SUFFIX[promptLang]}`
      : samplePrompt;
  const liveConnected = state.connected || Boolean(magic?.connected);

  const copyText = async (text: string, key: string, message: string) => {
    try {
      await navigator.clipboard?.writeText(text);
    } catch {
      // ignore in headless/non-https
    }
    setCopiedKey(key);
    toast.success(message);
    const t = window.setTimeout(() => setCopiedKey((cur) => (cur === key ? null : cur)), 1800);
    timersRef.current.push(t);
  };

  const handleFiles = async (fileList: FileList | null) => {
    if (!fileList || fileList.length === 0) return;
    const all = Array.from(fileList);
    const archive = all.find(isArchiveOrJson);
    if (archive && !importJob.busy) void importJob.start(archive);
    const picked = all.filter((f) => !isArchiveOrJson(f)).slice(0, 6);
    if (picked.length === 0) return;
    const parsed = await Promise.all(
      picked.map(async (f) => ({
        name: f.name.replace(/\.md$/i, ""),
        content: (await f.text()).slice(0, 2000),
      })),
    );
    onChange({ importedFiles: [...state.importedFiles, ...parsed].slice(0, 6) });
    toast.success(`${parsed.length} ${parsed.length === 1 ? "note" : "notes"} imported`);
  };

  const cycleExample = () => {
    const next = (exampleIndex + 1) % EXAMPLES.length;
    setExampleIndex(next);
    onChange({ focus: EXAMPLES[next] });
  };

  const isStepDone = (idx: 0 | 1 | 2) => {
    if (idx === 0) return state.step > 0 && state.focus.trim().length > 0;
    if (idx === 1) return state.connected;
    return state.verified;
  };

  // Shared surface tokens faithful to ref 2 in both dark (#050507) and light (#ffffff)
  const fieldClass =
    "rounded-lg border border-black/[0.08] bg-[#f4f4f3] text-base text-foreground shadow-none placeholder:text-muted-foreground/70 focus-visible:border-black/25 focus-visible:ring-0 md:text-sm dark:border-white/[0.08] dark:bg-[#16161a] dark:placeholder:text-white/35 dark:focus-visible:border-white/25";
  const tileBtnClass =
    "h-11 rounded-lg border border-black/[0.1] bg-transparent text-[0.875rem] font-normal text-foreground hover:bg-black/[0.03] dark:border-white/[0.12] dark:bg-transparent dark:text-white/90 dark:hover:bg-white/[0.05]";
  const primaryCtaClass =
    "h-11 w-full rounded-lg bg-[#111114] text-[0.9375rem] font-medium text-white shadow-none hover:bg-[#222228] dark:bg-white dark:text-[#09090b] dark:hover:bg-white/90";

  return (
    <div className="relative flex h-dvh w-full flex-col overflow-hidden bg-white text-foreground lg:grid lg:grid-cols-2 dark:bg-[#050507]">
      {/* LEFT ATMOSPHERIC PANEL (Desktop: full-height inset rounded card; Mobile: compact top glow header) */}
      <div className="shrink-0 p-3 pb-0 lg:h-full lg:p-4">
        <aside
          aria-label="Onboarding steps"
          className="onboarding-glow-panel relative flex flex-col justify-between overflow-hidden rounded-[20px] px-5 pt-4 pb-5 text-white lg:h-full lg:justify-end lg:px-10 lg:pb-14"
        >
          <div aria-hidden="true" className="onboarding-orb onboarding-orb-c" />
          <div aria-hidden="true" className="onboarding-orb onboarding-orb-a" />
          <div aria-hidden="true" className="onboarding-orb onboarding-orb-b" />
          <div aria-hidden="true" className="onboarding-orb onboarding-orb-d" />
          <div aria-hidden="true" className="onboarding-glow-noise pointer-events-none absolute inset-0 opacity-75" />

          {/* Mobile compact header inside the radiant card */}
          <div className="relative z-10 flex items-center justify-between lg:hidden">
            <div className="flex items-center gap-2">
              <BrandMark className="size-6" />
              <span className="text-[0.9375rem] font-medium tracking-tight text-white">Memtwig</span>
            </div>
            <div className="flex items-center gap-1">
              <Button
                type="button"
                variant="ghost"
                size="icon-sm"
                aria-label={theme === "dark" ? "Light theme" : "Dark theme"}
                onClick={onToggleTheme}
                className="size-8 rounded-md text-white/80 hover:bg-white/10 hover:text-white"
              >
                {theme === "dark" ? <Sun className="size-[18px]" /> : <Moon className="size-[18px]" />}
              </Button>
              <Button
                type="button"
                variant="ghost"
                size="sm"
                onClick={onSkip}
                className="h-8 rounded-md px-2.5 text-xs font-normal text-white/80 hover:bg-white/10 hover:text-white"
              >
                Skip
              </Button>
            </div>
          </div>

          {/* Mobile horizontal step pills faithful to ref 2 white-active / glass-inactive contrast */}
          <nav aria-label="Setup progress" className="relative z-10 mt-5 grid grid-cols-3 gap-2 lg:hidden">
            {STEPS.map((s) => {
              const active = state.step === s.index;
              const done = isStepDone(s.index);
              return (
                <Button
                  key={s.index}
                  type="button"
                  variant="ghost"
                  aria-current={active ? "step" : undefined}
                  onClick={() => onChange({ step: s.index })}
                  className={cn(
                    "h-10 justify-start gap-2 rounded-lg px-2.5 text-xs font-medium transition-all",
                    active
                      ? "bg-white text-[#0b0b0e] hover:bg-white/95"
                      : "border border-white/10 bg-white/[0.1] text-white/80 hover:bg-white/[0.16] hover:text-white",
                  )}
                >
                  <span
                    className={cn(
                      "tabular inline-flex size-5 shrink-0 items-center justify-center rounded-full text-[0.6875rem] font-medium",
                      active ? "bg-[#0b0b0e] text-white" : "bg-white/[0.16] text-white",
                    )}
                  >
                    {done && !active ? <Check className="size-3" weight="bold" /> : s.index + 1}
                  </span>
                  <span className="truncate">{s.shortLabel}</span>
                </Button>
              );
            })}
          </nav>

          {/* Desktop radiant showcase + centered brand + 3 vertical step cards (faithful to ref 2) */}
          <div className="relative z-10 mx-auto hidden w-full max-w-[332px] flex-col items-center text-center lg:flex">
            <div className="flex items-center gap-2.5">
              <BrandMark className="size-6" />
              <span className="text-[1rem] font-medium tracking-tight text-white">Memtwig</span>
            </div>

            <h2 className="mt-5 text-[2rem] leading-[1.15] font-medium tracking-[-0.025em] text-white">
              Get Started with Us
            </h2>
            <p className="mt-2.5 max-w-[270px] text-[0.9375rem] leading-relaxed text-white/70">
              Complete these three quick steps to link your shared AI memory.
            </p>

            <nav aria-label="Setup steps" className="mt-8 flex w-full flex-col gap-3">
              {STEPS.map((s) => {
                const active = state.step === s.index;
                const done = isStepDone(s.index);
                return (
                  <Button
                    key={s.index}
                    type="button"
                    variant="ghost"
                    aria-current={active ? "step" : undefined}
                    onClick={() => onChange({ step: s.index })}
                    className={cn(
                      "h-[54px] w-full justify-start gap-3.5 rounded-[12px] px-4 text-[0.9375rem] font-normal transition-all duration-200",
                      active
                        ? "bg-white font-medium text-[#0c0c0f] shadow-[0_12px_32px_-8px_rgba(0,0,0,0.45)] hover:bg-white/95"
                        : "border border-white/[0.08] bg-white/[0.08] text-white/75 backdrop-blur-md hover:bg-white/[0.13] hover:text-white",
                    )}
                  >
                    <span
                      className={cn(
                        "tabular inline-flex size-6 shrink-0 items-center justify-center rounded-full text-xs font-medium",
                        active
                          ? "bg-[#0c0c0f] text-white"
                          : done
                            ? "bg-[#2fae5d]/25 text-[#7be3a0]"
                            : "bg-white/[0.14] text-white/80",
                      )}
                    >
                      {done && !active ? <Check className="size-3.5" weight="bold" /> : s.index + 1}
                    </span>
                    <span className="truncate">{s.label}</span>
                  </Button>
                );
              })}
            </nav>
          </div>
        </aside>
      </div>

      {/* RIGHT ACTION COLUMN */}
      <main className="scroll-thin relative flex min-h-0 flex-1 flex-col overflow-y-auto px-5 pt-6 pb-8 sm:px-8 lg:px-12 lg:py-8">
        {/* Desktop quiet top-right utilities */}
        <div className="hidden items-center justify-end gap-1 lg:flex">
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            aria-label={theme === "dark" ? "Light theme" : "Dark theme"}
            onClick={onToggleTheme}
            className="size-8 rounded-md text-muted-foreground hover:bg-hover hover:text-foreground dark:hover:bg-hover"
          >
            {theme === "dark" ? <Sun className="size-[18px]" /> : <Moon className="size-[18px]" />}
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="sm"
            onClick={onSkip}
            className="h-8 rounded-md px-2.5 text-[0.8125rem] font-normal text-muted-foreground hover:bg-hover hover:text-foreground dark:hover:bg-hover"
          >
            Skip
          </Button>
        </div>

        {/* Centered action canvas */}
        <div className="mx-auto flex w-full max-w-[420px] flex-1 flex-col justify-start lg:justify-center">
          <div key={state.step} className="stage-enter w-full">
            {/* STEP 1: CONTEXT */}
            {state.step === 0 && (
              <div className="space-y-6">
                <div className="text-center">
                  <h1 className="text-[1.625rem] leading-[1.2] font-medium tracking-[-0.022em] text-foreground sm:text-[1.75rem]">
                    Set Up Your Context
                  </h1>
                  <p className="mt-2 text-[0.875rem] text-muted-foreground">
                    Your connected chat reads this first on every new session.
                  </p>
                </div>

                {/* Seed path: 30-second paste-in (default) or ZIP/notes import */}
                <div
                  role="tablist"
                  aria-label="How to seed your memory"
                  className="grid grid-cols-2 gap-1 rounded-lg border border-black/[0.08] bg-[#f4f4f3] p-1 dark:border-white/[0.08] dark:bg-[#16161a]"
                >
                  {(
                    [
                      { id: "paste", label: "30-Second Paste-In" },
                      { id: "import", label: "Upload ZIP / notes" },
                    ] as const
                  ).map((m) => (
                    <Button
                      key={m.id}
                      type="button"
                      variant="ghost"
                      role="tab"
                      aria-selected={seedMode === m.id}
                      onClick={() => setSeedMode(m.id)}
                      className={cn(
                        "h-8 rounded-md text-[0.8125rem] font-normal",
                        seedMode === m.id
                          ? "bg-white font-medium text-foreground shadow-[0_1px_2px_rgba(0,0,0,0.06)] hover:bg-white dark:bg-[#0e0e11] dark:hover:bg-[#0e0e11]"
                          : "text-muted-foreground hover:bg-transparent hover:text-foreground",
                      )}
                    >
                      {m.label}
                    </Button>
                  ))}
                </div>

                {seedMode === "paste" && (
                  <div className="stage-enter space-y-4">
                    <div className="space-y-2">
                      <div className="flex items-center justify-between">
                        <span className="text-[0.8125rem] font-medium text-foreground/90">
                          1 · Ask your current assistant
                        </span>
                        <Button
                          type="button"
                          variant="ghost"
                          size="sm"
                          disabled={!extractPrompt}
                          onClick={() => extractPrompt && void copyText(extractPrompt, "extract", "Prompt copied")}
                          className="h-7 gap-1.5 rounded-md px-2 text-xs font-normal text-muted-foreground hover:text-foreground"
                        >
                          {copiedKey === "extract" ? <Check className="size-3.5 text-brand" /> : <Copy className="size-3.5" />}
                          <span>{copiedKey === "extract" ? "Copied" : "Copy prompt"}</span>
                        </Button>
                      </div>
                      <p className="line-clamp-2 rounded-lg border border-black/[0.08] bg-[#f4f4f3] px-3.5 py-2.5 text-xs leading-relaxed text-muted-foreground dark:border-white/[0.08] dark:bg-[#16161a]">
                        {extractPrompt ?? "Loading prompt…"}
                      </p>
                      <p className="text-xs text-muted-foreground">
                        Paste it into ChatGPT, Claude or Gemini. No export email needed.
                      </p>
                    </div>

                    <div className="space-y-2">
                      <div className="flex items-center justify-between gap-2">
                        <label htmlFor="onb-paste" className="text-[0.8125rem] font-medium text-foreground/90">
                          2 · Paste the answer
                        </label>
                        <div className="flex items-center gap-0.5" role="radiogroup" aria-label="Answer source">
                          {(["chatgpt", "claude", "gemini"] as const).map((src) => (
                            <Button
                              key={src}
                              type="button"
                              variant="ghost"
                              size="sm"
                              role="radio"
                              aria-checked={pasteSource === src}
                              onClick={() => setPasteSource(src)}
                              className={cn(
                                "h-6 rounded-[4px] px-2 text-[0.6875rem] font-normal capitalize",
                                pasteSource === src
                                  ? "bg-black/[0.06] text-foreground dark:bg-white/[0.1]"
                                  : "text-muted-foreground hover:text-foreground",
                              )}
                            >
                              {src === "chatgpt" ? "ChatGPT" : src}
                            </Button>
                          ))}
                        </div>
                      </div>
                      <Textarea
                        id="onb-paste"
                        rows={6}
                        value={pasteText}
                        maxLength={64 * 1024}
                        onChange={(e) => setPasteText(e.target.value)}
                        placeholder="## About me&#10;## Active projects&#10;## Preferences…"
                        className={cn(fieldClass, "min-h-[140px] resize-none px-3.5 py-3 font-mono text-[0.8125rem] leading-relaxed")}
                      />
                      <p className="text-xs text-muted-foreground">
                        Secrets and &lt;private&gt; blocks are stripped before anything is saved.
                      </p>
                    </div>

                    <Button
                      type="button"
                      disabled={pasting || pasteText.trim().length < 20}
                      onClick={() => void buildSecondBrain()}
                      className={cn(primaryCtaClass, "gap-2")}
                    >
                      {pasting ? <CircleNotch className="size-4 animate-spin" /> : <Sparkle className="size-4" />}
                      {pasting ? "Building…" : "Build my Second Brain"}
                    </Button>

                    {pasteResult && (
                      <div
                        role="status"
                        aria-live="polite"
                        className="stage-enter space-y-3 rounded-lg border border-[#14783a]/35 bg-[#14783a]/[0.06] p-4 dark:border-[#58cc7d]/35 dark:bg-[#58cc7d]/[0.08]"
                      >
                        <div className="flex items-center gap-2 text-[0.8125rem] font-medium text-foreground">
                          <Check className="size-4 text-[#14783a] dark:text-[#6ad690]" weight="bold" />
                          <span>
                            {pasteResult.profile_locked
                              ? "Profile is locked, kept as is"
                              : pasteResult.profile_updated
                                ? "Profile created"
                                : "Profile unchanged"}
                            {pasteResult.preferences > 0 && ` · ${pasteResult.preferences} preferences`}
                            {pasteResult.redactions > 0 && ` · ${pasteResult.redactions} secrets removed`}
                          </span>
                        </div>
                        {pasteResult.projects.length > 0 && (
                          <div className="flex flex-wrap gap-1.5">
                            {pasteResult.projects.map((p) => (
                              <span
                                key={p.path}
                                className="inline-flex items-center gap-1.5 rounded-[4px] border border-border bg-white px-2 py-0.5 text-xs text-foreground dark:bg-[#0e0e11]"
                              >
                                <FileText className="size-3.5 text-muted-foreground" />
                                <span className="max-w-[160px] truncate">{p.name}</span>
                              </span>
                            ))}
                          </div>
                        )}
                        <MagicPromptCard
                          prompt={pasteResult.magic_prompt}
                          copied={copiedKey === "magic"}
                          onCopy={() => void copyText(pasteResult.magic_prompt, "magic", "Magic test prompt copied")}
                        />
                      </div>
                    )}
                  </div>
                )}

                {seedMode === "import" && (
                <>
                {/* Two quick action buttons mirroring ref 2 top row */}
                <div
                  className={cn(
                    "grid grid-cols-2 gap-3 rounded-xl transition-shadow",
                    dragging && "ring-1 ring-foreground/30 ring-offset-4 ring-offset-background",
                  )}
                  onDragOver={(e) => {
                    if (!e.dataTransfer.types.includes("Files")) return;
                    e.preventDefault();
                    setDragging(true);
                  }}
                  onDragLeave={(e) => {
                    if (!e.currentTarget.contains(e.relatedTarget as Node | null)) setDragging(false);
                  }}
                  onDrop={(e) => {
                    e.preventDefault();
                    setDragging(false);
                    void handleFiles(e.dataTransfer.files);
                  }}
                >
                  <input
                    ref={fileInputRef}
                    type="file"
                    accept=".md,.markdown,.txt,.zip,.json"
                    multiple
                    className="hidden"
                    onChange={(e) => {
                      void handleFiles(e.target.files);
                      e.target.value = "";
                    }}
                  />
                  <Button
                    type="button"
                    variant="ghost"
                    onClick={() => fileInputRef.current?.click()}
                    className={cn(tileBtnClass, "gap-2")}
                  >
                    <UploadSimple className="size-4" />
                    <span>Import notes</span>
                  </Button>
                  <Button
                    type="button"
                    variant="ghost"
                    onClick={cycleExample}
                    className={cn(tileBtnClass, "gap-2")}
                  >
                    <Sparkle className="size-4" />
                    <span>Use example</span>
                  </Button>
                </div>

                {importJob.state.phase !== "idle" && (
                  <div
                    role="status"
                    aria-live="polite"
                    className="-mt-2 space-y-1 rounded-lg border border-border bg-[#f4f4f3] px-3 py-2 text-[0.8125rem] dark:bg-[#16161a]"
                  >
                    <div className="flex items-center gap-2">
                      {importJob.state.phase === "preview" ? (
                        <Check className="size-3.5 shrink-0 text-[#14783a] dark:text-[#6ad690]" />
                      ) : importJob.busy ? (
                        <CircleNotch className="size-3.5 shrink-0 animate-spin text-muted-foreground" />
                      ) : importJob.state.phase === "done" ? (
                        <Check className="size-3.5 shrink-0 text-foreground" />
                      ) : (
                        <X className="size-3.5 shrink-0 text-destructive" />
                      )}
                      <span className="min-w-0 flex-1 truncate text-foreground">
                        {importStatusLabel(importJob.state)}
                      </span>
                      {importJob.state.fileName && (
                        <span className="max-w-[120px] truncate text-xs text-faint">{importJob.state.fileName}</span>
                      )}
                    </div>
                    {(importJob.state.job?.warnings?.length ?? 0) > 0 && (
                      <ul className="space-y-0.5 pl-5 text-xs text-muted-foreground">
                        {importJob.state.job?.warnings?.slice(0, 3).map((w, i) => (
                          <li key={i} className="truncate" title={w}>
                            {w}
                          </li>
                        ))}
                        {(importJob.state.job?.warnings?.length ?? 0) > 3 && (
                          <li>+{(importJob.state.job?.warnings?.length ?? 0) - 3} more warnings</li>
                        )}
                      </ul>
                    )}
                  </div>
                )}

                {(importJob.state.phase === "preview" || importJob.state.phase === "done") && magic?.top_project && (
                  <div className="stage-enter space-y-3 rounded-lg border border-[#14783a]/35 bg-[#14783a]/[0.06] p-4 dark:border-[#58cc7d]/35 dark:bg-[#58cc7d]/[0.08]">
                    <p className="text-[0.8125rem] font-medium text-foreground">
                      Extracted {magic.projects.length} {magic.projects.length === 1 ? "project" : "projects"}
                      {magic.has_profile && " and your profile"}
                    </p>
                    <div className="flex flex-wrap gap-1.5">
                      {magic.projects.map((p) => (
                        <span
                          key={p.path}
                          className="inline-flex items-center gap-1.5 rounded-[4px] border border-border bg-white px-2 py-0.5 text-xs text-foreground dark:bg-[#0e0e11]"
                        >
                          <FileText className="size-3.5 text-muted-foreground" />
                          <span className="max-w-[160px] truncate">{p.name}</span>
                        </span>
                      ))}
                    </div>
                    <MagicPromptCard
                      prompt={magic.prompt}
                      copied={copiedKey === "magic"}
                      onCopy={() => void copyText(magic.prompt, "magic", "Magic test prompt copied")}
                    />
                  </div>
                )}

                <div className="flex items-center gap-3 text-xs text-muted-foreground">
                  <span className="h-px flex-1 bg-border" />
                  <span>Or</span>
                  <span className="h-px flex-1 bg-border" />
                </div>

                <div className="space-y-4">
                  <div className="space-y-1.5">
                    <label htmlFor="onb-name" className="block text-[0.8125rem] font-medium text-foreground/90">
                      Your Name
                    </label>
                    <Input
                      id="onb-name"
                      value={state.name}
                      onChange={(e) => onChange({ name: e.target.value })}
                      placeholder="eg. Alex"
                      className={cn(fieldClass, "h-11 px-3.5")}
                    />
                  </div>

                  <div className="space-y-1.5">
                    <label htmlFor="onb-focus" className="block text-[0.8125rem] font-medium text-foreground/90">
                      Current Focus
                    </label>
                    <Textarea
                      id="onb-focus"
                      rows={4}
                      value={state.focus}
                      onChange={(e) => onChange({ focus: e.target.value })}
                      placeholder="eg. Shipping beta, active clients, key decisions..."
                      className={cn(fieldClass, "min-h-[116px] resize-none px-3.5 py-3 leading-relaxed")}
                    />
                    <p className="text-xs text-muted-foreground">
                      Saved as your first note. Editable anytime.
                    </p>
                  </div>

                  {state.importedFiles.length > 0 && (
                    <div className="flex flex-wrap gap-1.5">
                      {state.importedFiles.map((f, idx) => (
                        <span
                          key={`${f.name}-${idx}`}
                          className="inline-flex items-center gap-1.5 rounded-md border border-border bg-[#f4f4f3] px-2.5 py-1 text-xs text-foreground dark:bg-[#16161a]"
                        >
                          <FileText className="size-3.5 text-muted-foreground" />
                          <span className="max-w-[150px] truncate">{f.name}</span>
                          <Button
                            type="button"
                            variant="ghost"
                            size="icon-xs"
                            aria-label={`Remove ${f.name}`}
                            onClick={() =>
                              onChange({
                                importedFiles: state.importedFiles.filter((_, i) => i !== idx),
                              })
                            }
                            className="size-4 rounded-xs text-muted-foreground hover:text-foreground"
                          >
                            <X className="size-2.5" />
                          </Button>
                        </span>
                      ))}
                    </div>
                  )}
                </div>
                </>
                )}

                <div className="space-y-4 pt-1">
                  <Button
                    type="button"
                    variant={seedMode === "paste" && !pasteResult ? "ghost" : "default"}
                    onClick={() => onChange({ step: 1 })}
                    className={seedMode === "paste" && !pasteResult ? cn(tileBtnClass, "w-full") : primaryCtaClass}
                  >
                    Continue
                  </Button>
                  <p className="text-center text-xs text-muted-foreground">
                    Want to explore first?{" "}
                    <Button
                      type="button"
                      variant="link"
                      onClick={onSkip}
                      className="h-auto p-0 text-xs font-medium text-foreground"
                    >
                      Open workspace
                    </Button>
                  </p>
                </div>
              </div>
            )}

            {/* STEP 2: CONNECT */}
            {state.step === 1 && (
              <div className="space-y-6">
                <div className="text-center">
                  <h1 className="text-[1.625rem] leading-[1.2] font-medium tracking-[-0.022em] text-foreground sm:text-[1.75rem]">
                    Connect Your Chat
                  </h1>
                  <p className="mt-2 text-[0.875rem] text-muted-foreground">
                    Pick your AI client and paste your personal endpoint.
                  </p>
                </div>

                {/* 2x2 client selector matching ref 2 outlined buttons */}
                <div className="grid grid-cols-2 gap-2.5">
                  {CLIENTS.map((c) => {
                    const selected = state.client === c.id;
                    return (
                      <Button
                        key={c.id}
                        type="button"
                        variant="ghost"
                        aria-pressed={selected}
                        onClick={() => onChange({ client: c.id })}
                        className={cn(
                          "h-11 justify-start gap-2.5 rounded-lg border px-3.5 text-[0.875rem] font-normal transition-colors",
                          selected
                            ? "border-[#14783a]/60 bg-[#14783a]/[0.08] font-medium text-foreground hover:bg-[#14783a]/[0.1] dark:border-[#58cc7d]/50 dark:bg-[#58cc7d]/[0.12] dark:text-white dark:hover:bg-[#58cc7d]/[0.16]"
                            : "border-black/[0.1] bg-transparent text-muted-foreground hover:bg-black/[0.03] hover:text-foreground dark:border-white/[0.12] dark:text-white/75 dark:hover:bg-white/[0.05] dark:hover:text-white",
                        )}
                      >
                        <ServiceIcon id={c.id} className="size-4 shrink-0" />
                        <span className="truncate">{c.label}</span>
                      </Button>
                    );
                  })}
                </div>

                {/* Endpoint field + copy */}
                <div className="space-y-2">
                  <div className="flex items-center justify-between">
                    <span className="text-[0.8125rem] font-medium text-foreground/90">
                      {activeClient.id === "claude-code" ? "CLI Command" : activeClient.id === "cursor" ? "MCP Config" : "MCP Server URL"}
                    </span>
                    <Button
                      type="button"
                      variant="ghost"
                      size="sm"
                      onClick={() => void copyText(activeClient.value, "endpoint", `${activeClient.copyLabel} done`)}
                      className="h-7 gap-1.5 rounded-md px-2 text-xs font-normal text-muted-foreground hover:text-foreground"
                    >
                      {copiedKey === "endpoint" ? <Check className="size-3.5 text-brand" /> : <Copy className="size-3.5" />}
                      <span>{copiedKey === "endpoint" ? "Copied" : activeClient.copyLabel}</span>
                    </Button>
                  </div>
                  <code className="block overflow-x-auto rounded-lg border border-black/[0.08] bg-[#f4f4f3] px-3.5 py-3 font-mono text-[0.8125rem] text-foreground dark:border-white/[0.08] dark:bg-[#16161a]">
                    {activeClient.value}
                  </code>
                  <p className="text-xs text-muted-foreground">{activeClient.where}</p>
                  {activeClient.openUrl && (
                    <a
                      href={activeClient.openUrl}
                      target="_blank"
                      rel="noopener noreferrer"
                      className="inline-flex items-center gap-1 text-xs text-muted-foreground underline-offset-4 transition-colors hover:text-foreground hover:underline"
                    >
                      <span>{activeClient.openLabel ?? "Open"}</span>
                      <ArrowUpRight className="size-3.5" />
                    </a>
                  )}
                  {activeClient.permissionsTip && (
                    <p className="rounded-md border border-black/[0.08] px-3 py-2 text-xs leading-relaxed text-foreground/85 dark:border-white/[0.08]">
                      {activeClient.permissionsTip}
                    </p>
                  )}
                </div>

                {/* Paste-once custom instructions: memtwig becomes the default memory, no @-mentions */}
                <div className="space-y-2">
                  <span className="block text-xs font-medium text-foreground">Make it automatic</span>
                  <p className="text-xs text-muted-foreground">
                    Paste once into {activeClient.label}&apos;s instructions so it loads, searches and saves memory in memtwig on its own, without you tagging it in every chat.
                  </p>
                  <div className="flex flex-wrap items-center gap-2">
                    <Button
                      type="button"
                      variant="outline"
                      onClick={() => {
                        const url = activeClient.instructionsUrl;
                        void copyText(
                          APP_INSTRUCTIONS,
                          "instructions",
                          url ? `Copied. Paste it in ${activeClient.instructionsWhere}` : "Instructions copied",
                        ).finally(() => {
                          if (url) window.open(url, "_blank", "noopener,noreferrer");
                        });
                      }}
                      className="h-9 w-full gap-1.5 rounded-md text-[0.8125rem] sm:w-auto"
                    >
                      {copiedKey === "instructions" ? <Check className="size-4 text-brand" /> : <Copy className="size-4" />}
                      <span>
                        {copiedKey === "instructions"
                          ? "Copied"
                          : activeClient.instructionsUrl
                            ? `Copy & open ${activeClient.label} settings`
                            : "Copy instructions"}
                      </span>
                      {activeClient.instructionsUrl && <ArrowUpRight className="size-3.5" />}
                    </Button>
                    {isConsumerChat && (
                      <Button
                        type="button"
                        variant="ghost"
                        onClick={() =>
                          void copyText(
                            CHAT_DEFAULT_MEMORY_PROMPT,
                            "chat-rule",
                            `Copied. Paste it in a ${activeClient.label} chat`,
                          )
                        }
                        className="h-9 w-full gap-1.5 rounded-md text-[0.8125rem] font-normal text-muted-foreground hover:text-foreground sm:w-auto"
                      >
                        {copiedKey === "chat-rule" ? <Check className="size-4 text-brand" /> : <Copy className="size-4" />}
                        <span>{copiedKey === "chat-rule" ? "Copied" : "Or copy chat prompt"}</span>
                      </Button>
                    )}
                  </div>
                  <p className="text-xs text-muted-foreground">
                    Paste it in {activeClient.instructionsWhere}
                    {isConsumerChat ? ", or send the chat prompt directly so your assistant saves the rule itself." : "."}
                  </p>
                  <details className="text-xs text-muted-foreground">
                    <summary className="cursor-pointer select-none hover:text-foreground">See the text</summary>
                    <pre className="mt-2 max-h-44 overflow-auto rounded-lg border border-black/[0.08] bg-[#f4f4f3] px-3.5 py-3 font-mono text-[0.75rem] leading-relaxed whitespace-pre-wrap text-foreground dark:border-white/[0.08] dark:bg-[#16161a]">
                      {APP_INSTRUCTIONS}
                    </pre>
                  </details>
                </div>

                {/* Live OAuth status card */}
                <div
                  className={cn(
                    "flex items-center justify-between gap-3 rounded-lg border px-3.5 py-3 text-xs transition-colors",
                    liveConnected
                      ? "border-[#14783a]/35 bg-[#14783a]/[0.08] text-foreground dark:border-[#58cc7d]/35 dark:bg-[#58cc7d]/[0.1]"
                      : "border-black/[0.08] bg-[#f4f4f3] text-muted-foreground dark:border-white/[0.08] dark:bg-[#16161a]",
                  )}
                >
                  <div className="flex min-w-0 items-center gap-2.5">
                    {liveConnected ? (
                      <Check className="size-4 shrink-0 text-[#14783a] dark:text-[#6ad690]" weight="bold" />
                    ) : (
                      <CircleNotch className="size-4 shrink-0 animate-spin" />
                    )}
                    <div className="min-w-0">
                      <p className="truncate font-medium text-foreground">
                        {liveConnected ? `${activeClient.label} connected` : `Waiting for ${activeClient.label}`}
                      </p>
                      <p className="tabular text-muted-foreground">
                        {liveConnected ? "14-day cardless trial active" : "14-day trial starts on first link"}
                      </p>
                    </div>
                  </div>
                  {!liveConnected && (
                    <Button
                      type="button"
                      variant="ghost"
                      size="sm"
                      onClick={() => void refreshMagic()}
                      className="h-7 shrink-0 rounded-md px-2.5 text-xs font-normal text-foreground hover:bg-black/[0.05] dark:hover:bg-white/[0.08]"
                    >
                      Check
                    </Button>
                  )}
                </div>

                <div className="space-y-4 pt-1">
                  <Button type="button" onClick={() => onChange({ step: 2 })} className={primaryCtaClass}>
                    {liveConnected ? "Continue" : "Continue anyway"}
                  </Button>
                  <p className="text-center text-xs text-muted-foreground">
                    Need to edit your note?{" "}
                    <Button
                      type="button"
                      variant="link"
                      onClick={() => onChange({ step: 0 })}
                      className="h-auto p-0 text-xs font-medium text-foreground"
                    >
                      Back to context
                    </Button>
                  </p>
                </div>
              </div>
            )}

            {/* STEP 3: VERIFY LIVE MEMORY */}
            {state.step === 2 && (
              <div className="space-y-6">
                <div className="text-center">
                  <h1 className="text-[1.625rem] leading-[1.2] font-medium tracking-[-0.022em] text-foreground sm:text-[1.75rem]">
                    Test Live Memory
                  </h1>
                  <p className="mt-2 text-[0.875rem] text-muted-foreground">
                    Send this prompt in {activeClient.label} and see the first edit arrive.
                  </p>
                </div>

                {/* Prompt box */}
                <div className="space-y-3 rounded-lg border border-black/[0.08] bg-[#f4f4f3] p-4 dark:border-white/[0.08] dark:bg-[#16161a]">
                  <p className="text-[0.875rem] leading-relaxed text-foreground">&ldquo;{effectiveSamplePrompt}&rdquo;</p>
                  <div className="flex flex-wrap items-center gap-2">
                    <Button
                      type="button"
                      variant="outline"
                      size="sm"
                      onClick={() => void copyText(effectiveSamplePrompt, "prompt", "Prompt copied")}
                      className="h-8 gap-1.5 rounded-md border-black/10 bg-white px-3 text-xs font-normal text-foreground hover:bg-black/[0.03] dark:border-white/12 dark:bg-[#0e0e11] dark:hover:bg-white/[0.06]"
                    >
                      {copiedKey === "prompt" ? <Check className="size-3.5 text-brand" /> : <Copy className="size-3.5" />}
                      <span>
                        {copiedKey === "prompt" ? "Copied" : samplePrompt.startsWith("What am I") ? "Copy prompt" : "Copy Magic Test Prompt"}
                      </span>
                    </Button>
                  </div>
                  {isConsumerChat && (
                    <label className="flex cursor-pointer items-center gap-2 pt-0.5 text-xs text-muted-foreground select-none hover:text-foreground">
                      <input
                        type="checkbox"
                        checked={includeDefaultRule}
                        onChange={(e) => setIncludeDefaultRule(e.target.checked)}
                        className="size-3.5 rounded accent-foreground"
                      />
                      <span>Also ask {activeClient.label} to make Memtwig my default memory</span>
                    </label>
                  )}
                </div>

                {/* Live note reaction card */}
                <div className="rounded-lg border border-black/[0.08] bg-[#f4f4f3] p-4 dark:border-white/[0.08] dark:bg-[#16161a]">
                  <div className="flex items-center justify-between gap-2 pb-3 text-xs">
                    <span className="font-medium text-foreground">Live sync</span>
                    <span className="inline-flex items-center gap-1.5 text-muted-foreground">
                      {verifyPhase !== "done" ? (
                        <>
                          <CircleNotch className="size-3.5 animate-spin" />
                          <span>Listening</span>
                        </>
                      ) : (
                        <>
                          <Check className="size-3.5 text-[#14783a] dark:text-[#6ad690]" weight="bold" />
                          <span className="text-[#14783a] dark:text-[#6ad690]">Synced</span>
                        </>
                      )}
                    </span>
                  </div>

                  {verifyPhase === "done" && syncedNote ? (
                    <div className="stage-enter relative pl-3 text-[0.8125rem] leading-relaxed text-foreground">
                      <span aria-hidden="true" className="absolute top-1 bottom-1 left-0 w-[2px] rounded-full bg-ai-line" />
                      <p className="truncate font-medium">{syncedNote.title}</p>
                      <p className="truncate font-mono text-xs text-muted-foreground">{syncedNote.path}</p>
                    </div>
                  ) : (
                    <p className="text-[0.8125rem] leading-relaxed text-muted-foreground">
                      {verifyPhase === "done"
                        ? "Your chat is synced with your workspace."
                        : `Waiting for ${activeClient.label} to read or write a note…`}
                    </p>
                  )}
                </div>

                <div className="space-y-4 pt-1">
                  <Button type="button" onClick={onComplete} className={primaryCtaClass}>
                    Open Workspace
                  </Button>
                  <p className="text-center text-xs text-muted-foreground">
                    Want to switch chat client?{" "}
                    <Button
                      type="button"
                      variant="link"
                      onClick={() => onChange({ step: 1 })}
                      className="h-auto p-0 text-xs font-medium text-foreground"
                    >
                      Back to connect
                    </Button>
                  </p>
                </div>
              </div>
            )}
          </div>
        </div>
      </main>
    </div>
  );
}

function MagicPromptCard({ prompt, copied, onCopy }: { prompt: string; copied: boolean; onCopy: () => void }) {
  return (
    <div className="space-y-2 rounded-md border border-black/[0.08] bg-white p-3 dark:border-white/[0.1] dark:bg-[#0c0c0f]">
      <div className="flex items-center justify-between gap-2">
        <span className="text-xs font-medium text-foreground">Magic test prompt</span>
        <Button
          type="button"
          variant="outline"
          size="sm"
          onClick={onCopy}
          className="h-7 gap-1.5 rounded-md border-black/10 bg-white px-2.5 text-xs font-normal text-foreground hover:bg-black/[0.03] dark:border-white/12 dark:bg-[#0e0e11] dark:hover:bg-white/[0.06]"
        >
          {copied ? <Check className="size-3.5 text-brand" /> : <Copy className="size-3.5" />}
          <span>{copied ? "Copied" : "Copy Magic Test Prompt"}</span>
        </Button>
      </div>
      <p className="text-[0.8125rem] leading-relaxed text-foreground">&ldquo;{prompt}&rdquo;</p>
      <p className="text-xs text-muted-foreground">
        Paste it into Claude, ChatGPT or Gemini once Memtwig is connected. In Claude, set Read-only tools and Save to
        Memory to &lsquo;Always allow&rsquo; under Customize → Connectors → Memtwig so memory works silently.
      </p>
    </div>
  );
}
