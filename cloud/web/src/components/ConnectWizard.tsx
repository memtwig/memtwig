import * as React from "react";
import { toast } from "sonner";
import { ArrowUpRight, Check } from "@phosphor-icons/react";
import { ServiceIcon } from "@/components/ServiceIcons";
import { Button } from "@/components/ui/button";
import { APP_INSTRUCTIONS, CHAT_DEFAULT_MEMORY_PROMPT } from "@/lib/app-instructions";
import { CONNECT_GUIDES, type ConnectGuide, type ConnectTool } from "@/lib/connect-guides";
import { cn } from "@/lib/utils";

async function copyText(text: string, message: string) {
  try {
    await navigator.clipboard?.writeText(text);
  } catch {
    /* clipboard unavailable outside https: the value stays selectable in the field */
  }
  toast.success(message);
}

type CopiedKey = "value" | "instructions" | "chat";

/** Content of the active step, with Back/Next. */
function StepPanel({
  step,
  titles,
  guide,
  value,
  copied,
  connected,
  checking,
  onCopy,
  onCheck,
  onBack,
  onNext,
}: {
  step: number;
  titles: string[];
  guide: ConnectGuide;
  value: string;
  copied: CopiedKey | null;
  connected?: boolean;
  checking: boolean;
  onCopy: (key: CopiedKey, text: string, message: string) => void;
  onCheck?: () => unknown;
  onBack: () => void;
  onNext: () => void;
}) {
  return (
    <section aria-label={titles[step]} className="paper-card min-w-0 rounded-[20px] p-4 sm:p-5">
      {step === 0 && (
        <div>
          <h3 className="text-[0.9375rem] font-medium text-foreground">{titles[0]}</h3>
          <p className="mt-1 text-[0.8125rem] text-muted-foreground">{guide.valueLabel}</p>
          <code className="mt-3 block break-all rounded-lg border border-border bg-secondary px-3.5 py-3 font-mono text-[0.8125rem] leading-relaxed text-foreground">
            {value}
          </code>
          <div className="mt-3 flex flex-wrap items-center gap-2">
            <Button type="button" onClick={() => onCopy("value", value, guide.copyToast)} className="h-9">
              {copied === "value" ? "Copied" : guide.copyLabel}
            </Button>
          </div>
        </div>
      )}

      {step === 1 && (
        <div>
          <h3 className="text-[0.9375rem] font-medium text-foreground">{titles[1]}</h3>
          <p className="mt-1 text-[0.8125rem] text-muted-foreground">{guide.pastePath}</p>
          <ol className="mt-3 flex flex-col gap-2">
            {guide.pasteSteps.map((text, i) => (
              <li key={text} className="flex gap-2.5 text-[0.8125rem] leading-relaxed text-foreground/90">
                <span className="mt-px w-3 shrink-0 text-faint tabular-nums">{i + 1}</span>
                <span className="min-w-0">{text}</span>
              </li>
            ))}
          </ol>
          {guide.openUrl && (
            <Button variant="outline" asChild className="mt-4 h-9 gap-1.5">
              <a href={guide.openUrl} target="_blank" rel="noopener noreferrer">
                {guide.openLabel}
                <ArrowUpRight className="size-4" />
              </a>
            </Button>
          )}
        </div>
      )}

      {step === 2 && (
        <div>
          <h3 className="text-[0.9375rem] font-medium text-foreground">{titles[2]}</h3>
          <p className="mt-1 text-[0.8125rem] leading-relaxed text-muted-foreground">{guide.signIn}</p>
          <p className="mt-3 rounded-lg border border-border px-3.5 py-3 text-[0.8125rem] leading-relaxed text-foreground/90">
            {guide.permissions}
          </p>
          <div className="mt-3 flex flex-wrap items-center gap-2 text-[0.8125rem]">
            {connected ? (
              <span className="text-foreground">Workspace connected.</span>
            ) : (
              <span className="text-muted-foreground">
                Waiting for first connection from {guide.subject ?? guide.name}.
              </span>
            )}
            {onCheck && (
              <Button
                type="button"
                variant="ghost"
                size="sm"
                onClick={() => void onCheck()}
                disabled={checking}
                className="h-7 rounded-md px-2 text-xs font-normal text-muted-foreground hover:bg-hover hover:text-foreground dark:hover:bg-hover"
              >
                {checking ? "Checking..." : "Check connection"}
              </Button>
            )}
          </div>
        </div>
      )}

      {step === 3 && (
        <div>
          <h3 className="text-[0.9375rem] font-medium text-foreground">{titles[3]}</h3>
          <p className="mt-1 text-[0.8125rem] leading-relaxed text-muted-foreground">
            Paste once in {guide.instructionsWhere} so {guide.subject ?? guide.name} loads and saves memory on its own.
          </p>
          <div className="mt-3 flex flex-wrap items-center gap-2">
            <Button
              type="button"
              onClick={() => onCopy("instructions", APP_INSTRUCTIONS, "Instructions copied")}
              className="h-9"
            >
              {copied === "instructions" ? "Copied" : "Copy instructions"}
            </Button>
            {guide.instructionsUrl && (
              <Button variant="outline" asChild className="h-9 gap-1.5">
                <a href={guide.instructionsUrl} target="_blank" rel="noopener noreferrer">
                  Open {guide.name} settings
                  <ArrowUpRight className="size-4" />
                </a>
              </Button>
            )}
            {guide.chatPrompt && (
              <Button
                type="button"
                variant="ghost"
                onClick={() => onCopy("chat", CHAT_DEFAULT_MEMORY_PROMPT, "Chat prompt copied")}
                className="h-9 font-normal text-muted-foreground hover:bg-hover hover:text-foreground dark:hover:bg-hover"
              >
                {copied === "chat" ? "Copied" : "Copy chat prompt"}
              </Button>
            )}
          </div>
          <details className="mt-3 text-[0.8125rem] text-muted-foreground">
            <summary className="cursor-pointer select-none hover:text-foreground">See the text</summary>
            <pre className="mt-2 max-h-44 overflow-auto rounded-lg border border-border bg-secondary px-3.5 py-3 font-mono text-[0.75rem] leading-relaxed whitespace-pre-wrap text-foreground">
              {APP_INSTRUCTIONS}
            </pre>
          </details>
        </div>
      )}

      <div className="mt-5 flex items-center justify-between gap-2">
        {step > 0 ? (
          <Button
            type="button"
            variant="ghost"
            onClick={onBack}
            className="h-9 font-normal text-muted-foreground hover:bg-hover hover:text-foreground dark:hover:bg-hover"
          >
            Back
          </Button>
        ) : (
          <span />
        )}
        {step < 3 && (
          <Button type="button" variant={step === 0 ? "outline" : "default"} onClick={onNext} className="h-9">
            Next
          </Button>
        )}
      </div>
    </section>
  );
}

/**
 * Step-by-step connection guide: tool picker on top, numbered step rail on the left and the active
 * step on the right (single column on narrow screens). Render it with `key={tool}` so switching
 * tools starts over at step 1.
 */
export function ConnectWizard({
  tool,
  onToolChange,
  mcpUrl,
  connected,
  onCheck,
  className,
}: {
  tool: ConnectTool;
  onToolChange: (tool: ConnectTool) => void;
  mcpUrl: string;
  /** Live link status, when the caller tracks it. */
  connected?: boolean;
  /** Re-checks the link status; offered while not connected. */
  onCheck?: () => unknown;
  className?: string;
}) {
  const guide = CONNECT_GUIDES.find((g) => g.id === tool) ?? CONNECT_GUIDES[0];
  const [step, setStep] = React.useState(0);
  const [done, setDone] = React.useState<boolean[]>([false, false, false, false]);
  const [copied, setCopied] = React.useState<CopiedKey | null>(null);
  const [checking, setChecking] = React.useState(false);
  const copyTimer = React.useRef<number | undefined>(undefined);

  React.useEffect(() => () => window.clearTimeout(copyTimer.current), []);

  const markDone = (index: number) =>
    setDone((prev) => (prev[index] ? prev : prev.map((v, i) => (i === index ? true : v))));

  const copy = (key: CopiedKey, text: string, message: string) => {
    // Steps 1 and 4 are done by copying; steps 2 and 3 by moving past them.
    if (step === 0 || step === 3) markDone(step);
    setCopied(key);
    window.clearTimeout(copyTimer.current);
    copyTimer.current = window.setTimeout(() => setCopied(null), 1800);
    void copyText(text, message);
  };

  const next = () => {
    if (step === 1 || step === 2) markDone(step);
    setStep((s) => Math.min(s + 1, 3));
  };

  const check = async () => {
    if (!onCheck) return;
    setChecking(true);
    try {
      await onCheck();
    } finally {
      setChecking(false);
    }
  };

  const titles = [
    guide.copyTitle,
    guide.pasteTitle ?? `Paste it in ${guide.name}`,
    "Sign in & approve access",
    "Make it automatic",
  ];
  const stepsDone = done.map((v, i) => (i === 2 ? v || Boolean(connected) : v));

  return (
    <div className={cn("flex w-full flex-col gap-6", className)}>
      <div role="group" aria-label="AI tool" className="flex flex-wrap gap-2">
        {CONNECT_GUIDES.map((g) => {
          const selected = g.id === guide.id;
          return (
            <Button
              key={g.id}
              type="button"
              variant="ghost"
              aria-pressed={selected}
              onClick={() => onToolChange(g.id)}
              className={cn(
                "h-9 gap-2 rounded-full border bg-surface px-3.5 text-[0.8125rem] font-normal transition-colors",
                selected
                  ? "border-brand/60 bg-brand/[0.08] font-medium text-foreground hover:bg-brand/[0.1] dark:border-brand/50 dark:bg-brand/[0.12] dark:hover:bg-brand/[0.16]"
                  : "border-input text-muted-foreground hover:bg-hover hover:text-foreground dark:hover:bg-hover",
              )}
            >
              <ServiceIcon id={g.id} className="size-[18px] shrink-0" />
              <span>{g.name}</span>
            </Button>
          );
        })}
      </div>

      {/* Two columns once the viewport is desktop-sized and this column is wide enough for both. */}
      <div className="@container">
        <div className="flex flex-col gap-5 md:@min-[480px]:grid md:@min-[480px]:grid-cols-[168px_minmax(0,1fr)] md:@min-[480px]:items-start md:@min-[480px]:gap-x-6">
        <ol aria-label="Connection steps" className="flex flex-col gap-2">
          {titles.map((title, i) => {
            const active = step === i;
            return (
              <li
                key={title}
                className="relative after:pointer-events-none after:absolute after:top-[34px] after:-bottom-2 after:left-[20px] after:w-px after:-translate-x-1/2 after:bg-border last:after:hidden"
              >
                <button
                  type="button"
                  aria-current={active ? "step" : undefined}
                  onClick={() => setStep(i)}
                  className={cn(
                    "flex w-full items-center gap-2.5 rounded-lg px-2 py-2 text-left text-[0.8125rem] leading-snug transition-colors",
                    active
                      ? "bg-hover font-medium text-foreground"
                      : "text-muted-foreground hover:bg-hover hover:text-foreground",
                  )}
                >
                  <span
                    className={cn(
                      "flex size-6 shrink-0 items-center justify-center rounded-full text-xs tabular-nums",
                      stepsDone[i] && !active
                        ? "bg-secondary text-foreground"
                        : active
                          ? "bg-foreground text-background"
                          : "border border-border text-faint",
                    )}
                  >
                    {stepsDone[i] && !active ? <Check className="size-4" weight="bold" /> : i + 1}
                  </span>
                  <span className="min-w-0">{title}</span>
                </button>
              </li>
            );
          })}
        </ol>

        <StepPanel
          step={step}
          titles={titles}
          guide={guide}
          value={guide.value(mcpUrl)}
          copied={copied}
          connected={connected}
          checking={checking}
          onCopy={copy}
          onCheck={onCheck ? () => void check() : undefined}
          onBack={() => setStep((s) => Math.max(s - 1, 0))}
          onNext={next}
        />
        </div>
      </div>
    </div>
  );
}
