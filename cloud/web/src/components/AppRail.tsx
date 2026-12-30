import {
  ClockCountdown,
  FileText,
  Graph,
  Moon,
  NotePencil,
  PlugsConnected,
  SlidersHorizontal,
  Sparkle,
  Sun,
  UserCircle,
} from "@phosphor-icons/react";
import { BrandMark } from "@/components/BrandMark";
import type { Section } from "@/lib/router";
import { Button } from "@/components/ui/button";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { cn } from "@/lib/utils";

/**
 * Floating icon rail: two crisp frosted capsules on the paper frame (primary views + bottom utilities).
 * The active view gets the soft amber highlight used for active pills on iOS; the brand tile stays deep navy.
 */
export function AppRail({
  section,
  theme,
  pendingCount,
  readOnly,
  onSection,
  onNewNote,
  onToggleTheme,
  onOpenOnboarding,
}: {
  section: Section;
  theme: "light" | "dark";
  pendingCount: number;
  readOnly?: boolean;
  onSection: (s: Section) => void;
  onNewNote: () => void;
  onToggleTheme: () => void;
  onOpenOnboarding: () => void;
}) {
  const navItems: Array<{
    id: Section;
    label: string;
    icon: typeof FileText;
    badge?: number;
  }> = [
    { id: "notes", label: "Notes", icon: FileText },
    { id: "graph", label: "Memory graph", icon: Graph },
    { id: "episodes", label: "Episodes", icon: ClockCountdown },
    { id: "curator", label: "Curator", icon: Sparkle, badge: pendingCount > 0 ? pendingCount : undefined },
    { id: "connect", label: "Connected chats", icon: PlugsConnected },
    { id: "account", label: "Account", icon: UserCircle },
  ];

  const capsule = "glass flex flex-col items-center gap-1 rounded-[20px] p-1.5";
  const idle = "size-10 rounded-[14px] text-muted-foreground hover:bg-hover hover:text-foreground dark:hover:bg-hover";

  return (
    <aside
      aria-label="Primary navigation"
      className="hidden h-full shrink-0 flex-col items-center justify-between py-3 pl-3 select-none md:flex"
    >
      <div className="flex flex-col items-center">
        <div className={capsule}>
          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                type="button"
                variant="ghost"
                size="icon-sm"
                aria-label="Orbit Atlas notes"
                onClick={() => onSection("notes")}
                className="mb-1 size-10 rounded-[14px] bg-[#1b2636] shadow-[inset_0_1px_0_rgb(255_255_255/0.14),0_4px_12px_-4px_rgb(27_38_54/0.45)] hover:bg-[#243246] dark:bg-[#222a39] dark:hover:bg-[#2a3445]"
              >
                <BrandMark className="size-[24px] text-[#F4F3EF] dark:text-[#F4F3EF]" />
              </Button>
            </TooltipTrigger>
            <TooltipContent side="right">Orbit Atlas</TooltipContent>
          </Tooltip>

          {navItems.map((item) => {
            const Icon = item.icon;
            const active = section === item.id;
            return (
              <Tooltip key={item.id}>
                <TooltipTrigger asChild>
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon-sm"
                    aria-label={item.label}
                    aria-current={active ? "page" : undefined}
                    onClick={() => onSection(item.id)}
                    className={cn(
                      "relative transition-all",
                      idle,
                      active &&
                        "bg-amber/20 text-foreground shadow-[inset_0_0_0_1px_rgb(232_169_98/0.35)] hover:bg-amber/25 hover:text-foreground dark:bg-brand-soft dark:text-brand dark:hover:bg-brand-soft dark:hover:text-brand",
                    )}
                  >
                    <Icon className="size-5" weight={active ? "fill" : "regular"} />
                    {item.badge ? (
                      <span
                        aria-hidden="true"
                        className="absolute top-1.5 right-1.5 size-2 rounded-full bg-amber ring-2 ring-[var(--glass-strong)]"
                      />
                    ) : null}
                  </Button>
                </TooltipTrigger>
                <TooltipContent side="right">
                  {item.label}
                  {item.badge ? ` (${item.badge})` : ""}
                </TooltipContent>
              </Tooltip>
            );
          })}

          <div aria-hidden="true" className="my-1 h-px w-6 bg-border" />

          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                type="button"
                variant="ghost"
                size="icon-sm"
                aria-label="New note"
                disabled={readOnly}
                onClick={onNewNote}
                className={cn(idle, "text-brand hover:text-brand")}
              >
                <NotePencil className="size-5" />
              </Button>
            </TooltipTrigger>
            <TooltipContent side="right">
              New note <span className="opacity-60">⌘N</span>
            </TooltipContent>
          </Tooltip>
        </div>
      </div>

      <div className="flex flex-col items-center">
        <div className={capsule}>
          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                type="button"
                variant="ghost"
                size="icon-sm"
                aria-label={theme === "dark" ? "Light theme" : "Dark theme"}
                onClick={onToggleTheme}
                className={idle}
              >
                {theme === "dark" ? <Sun className="size-5" /> : <Moon className="size-5" />}
              </Button>
            </TooltipTrigger>
            <TooltipContent side="right">{theme === "dark" ? "Light theme" : "Dark theme"}</TooltipContent>
          </Tooltip>

          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                type="button"
                variant="ghost"
                size="icon-sm"
                aria-label="Open onboarding setup"
                onClick={onOpenOnboarding}
                className={idle}
              >
                <SlidersHorizontal className="size-5" />
              </Button>
            </TooltipTrigger>
            <TooltipContent side="right">Setup guide</TooltipContent>
          </Tooltip>
        </div>
      </div>
    </aside>
  );
}
