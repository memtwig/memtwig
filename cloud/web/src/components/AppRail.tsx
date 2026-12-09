import {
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
 * Floating dark vertical icon rail inspired by ref 6:
 * two frosted outer capsules (primary views + bottom utilities) with a deep inner dark pill.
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
    { id: "curator", label: "Curator", icon: Sparkle, badge: pendingCount > 0 ? pendingCount : undefined },
    { id: "connect", label: "Connected chats", icon: PlugsConnected },
    { id: "account", label: "Account", icon: UserCircle },
  ];

  return (
    <aside
      aria-label="Primary navigation"
      className="hidden h-full shrink-0 flex-col items-center justify-between py-2.5 pl-2.5 select-none md:flex"
    >
      {/* Top frosted capsule containing the dark floating rail (faithful to ref 6) */}
      <div className="flex flex-col items-center rounded-[14px] border border-black/[0.08] bg-white/55 p-1.5 shadow-[0_6px_22px_-8px_rgb(15_23_42/0.14),inset_0_1px_0_rgb(255_255_255/0.85)] backdrop-blur-xl dark:border-white/[0.08] dark:bg-white/[0.03] dark:shadow-[0_10px_28px_-8px_rgb(0_0_0/0.65)]">
        <div className="flex flex-col items-center gap-1 rounded-[10px] bg-[#141a24] p-1.5 text-white/70 shadow-[inset_0_1px_0_rgb(255_255_255/0.09)] dark:bg-[#0b0e13] dark:ring-1 dark:ring-white/[0.07]">
          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                type="button"
                variant="ghost"
                size="icon-sm"
                aria-label="Memtwig notes"
                onClick={() => onSection("notes")}
                className="mb-1 size-8 rounded-[7px] hover:bg-white/10"
              >
                <BrandMark className="size-5 text-[#F6F3EC] dark:text-[#F6F3EC]" />
              </Button>
            </TooltipTrigger>
            <TooltipContent side="right">Memtwig Cloud</TooltipContent>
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
                      "relative size-8 rounded-[7px] transition-all",
                      active
                        ? "bg-white/[0.18] text-white shadow-[inset_0_1px_0_rgb(255_255_255/0.22)] hover:bg-white/[0.22] hover:text-white"
                        : "text-white/55 hover:bg-white/[0.08] hover:text-white/95",
                    )}
                  >
                    <Icon className="size-[17px]" weight={active ? "fill" : "regular"} />
                  </Button>
                </TooltipTrigger>
                <TooltipContent side="right">
                  {item.label}
                  {item.badge ? ` (${item.badge})` : ""}
                </TooltipContent>
              </Tooltip>
            );
          })}

          <div aria-hidden="true" className="my-1 h-px w-5 bg-white/10" />

          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                type="button"
                variant="ghost"
                size="icon-sm"
                aria-label="New note"
                disabled={readOnly}
                onClick={onNewNote}
                className="size-8 rounded-[7px] text-white/60 hover:bg-white/[0.08] hover:text-white"
              >
                <NotePencil className="size-[17px]" />
              </Button>
            </TooltipTrigger>
            <TooltipContent side="right">
              New note <span className="opacity-60">⌘N</span>
            </TooltipContent>
          </Tooltip>
        </div>
      </div>

      {/* Bottom compact frosted capsule (theme + setup) */}
      <div className="flex flex-col items-center rounded-[14px] border border-black/[0.08] bg-white/55 p-1.5 shadow-[0_6px_22px_-8px_rgb(15_23_42/0.14),inset_0_1px_0_rgb(255_255_255/0.85)] backdrop-blur-xl dark:border-white/[0.08] dark:bg-white/[0.03] dark:shadow-[0_10px_28px_-8px_rgb(0_0_0/0.65)]">
        <div className="flex flex-col items-center gap-1 rounded-[10px] bg-[#141a24] p-1.5 text-white/70 shadow-[inset_0_1px_0_rgb(255_255_255/0.09)] dark:bg-[#0b0e13] dark:ring-1 dark:ring-white/[0.07]">
          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                type="button"
                variant="ghost"
                size="icon-sm"
                aria-label={theme === "dark" ? "Light theme" : "Dark theme"}
                onClick={onToggleTheme}
                className="size-8 rounded-[7px] text-white/60 hover:bg-white/[0.08] hover:text-white"
              >
                {theme === "dark" ? <Sun className="size-[17px]" /> : <Moon className="size-[17px]" />}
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
                className="size-8 rounded-[7px] text-white/60 hover:bg-white/[0.08] hover:text-white"
              >
                <SlidersHorizontal className="size-[17px]" />
              </Button>
            </TooltipTrigger>
            <TooltipContent side="right">Setup guide</TooltipContent>
          </Tooltip>
        </div>
      </div>
    </aside>
  );
}
