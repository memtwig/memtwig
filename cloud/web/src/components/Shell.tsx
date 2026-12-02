import * as React from "react";
import {
  Graph,
  Notebook,
  PlugsConnected,
  Plus,
  Sparkle,
  UserCircle,
  CaretUpDown,
  type Icon,
} from "@phosphor-icons/react";
import { navigate, useLocation, type Section } from "@/lib/router";
import { useWorkspace } from "@/lib/workspace";
import { cn } from "@/lib/utils";
import { BrandMark } from "@/components/BrandMark";
import { Button } from "@/components/ui/button";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { NotesView } from "@/views/NotesView";
import { ConnectPage } from "@/views/ConnectPage";
import { CuratorPage } from "@/views/CuratorPage";
import { AccountPage } from "@/views/AccountPage";
import { planLine } from "@/lib/plan";
import { Skeleton } from "@/components/ui/skeleton";

// The graph pulls in d3-force and the layout code: load it only when the Graph section opens.
const GraphPage = React.lazy(() => import("@/views/GraphPage").then((m) => ({ default: m.GraphPage })));

function GraphFallback() {
  return (
    <div className="flex h-full min-h-0 md:py-2 md:pr-2">
      <div className="flex flex-1 flex-col bg-background p-5 pb-28 md:rounded-xl md:bg-surface md:pb-5">
        <Skeleton className="h-7 w-32 bg-raised" />
        <Skeleton className="mt-5 flex-1 rounded-lg bg-raised/50" />
      </div>
    </div>
  );
}
import { useShortcut } from "@/lib/shortcuts";

const NAV: Array<{ id: Section; label: string; icon: Icon }> = [
  { id: "notes", label: "Notes", icon: Notebook },
  { id: "graph", label: "Graph", icon: Graph },
  { id: "connect", label: "Connect", icon: PlugsConnected },
  { id: "curator", label: "Curator", icon: Sparkle },
  { id: "account", label: "Account", icon: UserCircle },
];

type ShellUI = { setImmersive: (v: boolean) => void };
const ShellCtx = React.createContext<ShellUI>({ setImmersive: () => {} });
export const useShellUI = () => React.useContext(ShellCtx);

export function Shell() {
  const loc = useLocation();
  const [immersive, setImmersive] = React.useState(false);
  const ui = React.useMemo(() => ({ setImmersive }), []);

  useShortcut("g n", () => navigate("/notes"));
  useShortcut("g g", () => navigate("/graph"));

  return (
    <ShellCtx.Provider value={ui}>
      <div className="flex h-full min-h-0 overflow-hidden">
        <Sidebar active={loc.section} />
        <main
          className="relative flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden"
          style={{ viewTransitionName: "panel-content" }}
        >
          {loc.section === "notes" && <NotesView />}
          {loc.section === "graph" && (
            <React.Suspense fallback={<GraphFallback />}>
              <GraphPage />
            </React.Suspense>
          )}
          {loc.section === "connect" && <ConnectPage />}
          {loc.section === "curator" && <CuratorPage />}
          {loc.section === "account" && <AccountPage />}
        </main>
      </div>
      {!immersive && <MobileNav active={loc.section} />}
    </ShellCtx.Provider>
  );
}

function Sidebar({ active }: { active: Section }) {
  const { me, readOnly } = useWorkspace();
  return (
    <aside className="hidden w-[244px] shrink-0 flex-col bg-sidebar px-3 pt-4 pb-3 md:flex">
      <div className="flex h-9 items-center gap-2.5 px-2">
        <BrandMark className="size-[22px]" />
        <span className="truncate text-[15px] font-semibold tracking-tight">Memtwig</span>
      </div>

      <Tooltip>
        <TooltipTrigger asChild>
          <span className="mt-4 block">
            <Button
              variant="secondary"
              className="h-9 w-full justify-start gap-2.5 bg-raised px-2.5 text-[13.5px] hover:bg-accent"
              disabled={readOnly}
              onClick={() => navigate("/notes?new=1")}
            >
              <Plus weight="bold" className="size-4" />
              New note
              <kbd className="ml-auto rounded-xs bg-white/[0.06] px-1.5 py-0.5 text-[11px] font-medium text-muted-foreground">
                C
              </kbd>
            </Button>
          </span>
        </TooltipTrigger>
        {readOnly && <TooltipContent side="right">Read-only workspace</TooltipContent>}
      </Tooltip>

      <nav aria-label="Workspace" className="mt-4 flex flex-col gap-0.5">
        {NAV.map((item) => {
          const isActive = item.id === active;
          const I = item.icon;
          return (
            <Button
              key={item.id}
              variant="ghost"
              aria-current={isActive ? "page" : undefined}
              onClick={() => navigate(`/${item.id}`)}
              className={cn(
                "h-9 justify-start gap-2.5 px-2.5 text-[13.5px] font-medium text-muted-foreground hover:bg-white/[0.04] hover:text-foreground dark:hover:bg-white/[0.04]",
                isActive && "bg-raised text-foreground hover:bg-raised dark:hover:bg-raised",
              )}
            >
              <I weight={isActive ? "fill" : "regular"} className={cn("size-[18px]", isActive && "text-brand")} />
              {item.label}
            </Button>
          );
        })}
      </nav>

      <div className="mt-auto space-y-1">
        <StatusFlags />
        <AccountMenu email={me.user.email} />
      </div>
    </aside>
  );
}

function StatusFlags({ compact }: { compact?: boolean }) {
  const { me, readOnly } = useWorkspace();
  if (!me.stub_mode && !readOnly) return null;
  return (
    <div className={cn("flex flex-col gap-0.5", compact && "flex-row gap-3")}>
      {readOnly && (
        <Tooltip>
          <TooltipTrigger asChild>
            <span
              tabIndex={0}
              className="flex h-7 items-center gap-2 rounded-md px-2.5 text-xs text-[#f4a493] outline-none focus-visible:ring-2 focus-visible:ring-ring"
            >
              <span className="size-1.5 rounded-full bg-[#f0604f]" aria-hidden="true" />
              Read-only
            </span>
          </TooltipTrigger>
          <TooltipContent side="right">Notes stay readable and exportable</TooltipContent>
        </Tooltip>
      )}
      {me.stub_mode && (
        <Tooltip>
          <TooltipTrigger asChild>
            <span
              tabIndex={0}
              className="flex h-7 items-center gap-2 rounded-md px-2.5 text-xs text-muted-foreground outline-none focus-visible:ring-2 focus-visible:ring-ring"
            >
              <span className="size-1.5 rounded-full bg-amber-400" aria-hidden="true" />
              Staging
            </span>
          </TooltipTrigger>
          <TooltipContent side="right">Email, billing and semantic search are simulated</TooltipContent>
        </Tooltip>
      )}
    </div>
  );
}

function AccountMenu({ email }: { email: string }) {
  const ws = useWorkspace();
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button
          variant="ghost"
          className="h-auto w-full justify-start gap-2.5 px-2 py-2 text-left hover:bg-white/[0.04] dark:hover:bg-white/[0.04]"
        >
          <span
            aria-hidden="true"
            className="grid size-7 shrink-0 place-items-center rounded-full bg-raised text-[12px] font-semibold text-subtle uppercase"
          >
            {email.slice(0, 1)}
          </span>
          <span className="min-w-0 flex-1">
            <span className="block truncate text-[13px] font-medium text-foreground">{email}</span>
            <span className="block truncate text-xs font-normal text-muted-foreground">{planLine(ws.me)}</span>
          </span>
          <CaretUpDown className="size-3.5 text-faint" />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent side="top" align="start" className="w-[220px]">
        <DropdownMenuLabel className="truncate text-xs font-normal text-muted-foreground">{email}</DropdownMenuLabel>
        <DropdownMenuSeparator />
        <DropdownMenuItem onSelect={() => navigate("/account")}>Account</DropdownMenuItem>
        <DropdownMenuItem onSelect={() => void ws.signOut()}>Sign out</DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

function MobileNav({ active }: { active: Section }) {
  return (
    <nav
      aria-label="Workspace"
      className="fixed inset-x-3 bottom-[max(0.75rem,env(safe-area-inset-bottom))] z-40 flex items-center justify-between rounded-xl border border-white/[0.06] bg-popover/90 p-1.5 shadow-[0_8px_30px_rgb(0_0_0/0.45)] backdrop-blur-xl md:hidden"
    >
      {NAV.map((item) => {
        const isActive = item.id === active;
        const I = item.icon;
        return (
          <Button
            key={item.id}
            variant="ghost"
            aria-label={item.label}
            aria-current={isActive ? "page" : undefined}
            onClick={() => navigate(`/${item.id}`)}
            className={cn(
              "h-11 flex-1 rounded-md text-muted-foreground hover:bg-transparent dark:hover:bg-transparent",
              isActive && "bg-raised text-brand hover:bg-raised dark:hover:bg-raised",
            )}
          >
            <I weight={isActive ? "fill" : "regular"} className="size-[22px]" />
          </Button>
        );
      })}
    </nav>
  );
}

export { StatusFlags };
