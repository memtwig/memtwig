import * as React from "react";
import { toast } from "sonner";
import { useWorkspace } from "@/lib/workspace";
import { formatBytes } from "@/lib/format";
import { planLine } from "@/components/Shell";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";

// Giro 1: Connect, Curator and Account are clean holding pages on real data where it is free.

function Page({ title, children }: { title: string; children: React.ReactNode }) {
  return (
    <div className="flex h-full min-h-0 md:py-2 md:pr-2">
      <div className="min-h-0 flex-1 overflow-y-auto bg-background md:rounded-xl md:bg-surface">
        <div className="mx-auto w-full max-w-[720px] px-5 pt-8 pb-32 md:px-10 md:pt-14 md:pb-16">
          <h1 className="text-3xl font-semibold tracking-tight md:text-4xl">{title}</h1>
          <div className="mt-8 space-y-3">{children}</div>
        </div>
      </div>
    </div>
  );
}

function Soon() {
  return (
    <div className="rounded-lg bg-raised/60 px-5 py-4 text-[14px] text-muted-foreground">Coming in the next update.</div>
  );
}

export function ConnectPage() {
  const { me } = useWorkspace();
  return (
    <Page title="Connect">
      <section className="rounded-lg bg-raised/60 p-5">
        <label htmlFor="mcp-url" className="text-sm font-medium">
          MCP server URL
        </label>
        <div className="mt-3 flex flex-col gap-2 sm:flex-row">
          <Input id="mcp-url" readOnly value={me.mcp_url} onFocus={(e) => e.currentTarget.select()} className="h-10 bg-background text-[14px]" />
          <Button
            variant="outline"
            className="h-10 shrink-0 px-4"
            onClick={() =>
              void navigator.clipboard?.writeText(me.mcp_url).then(
                () => toast.success("URL copied"),
                () => toast.error("Couldn't copy"),
              )
            }
          >
            Copy
          </Button>
        </div>
      </section>
      <Soon />
    </Page>
  );
}

export function CuratorPage() {
  return (
    <Page title="Curator">
      <Soon />
    </Page>
  );
}

export function AccountPage() {
  const { me, signOut } = useWorkspace();
  const used = me.storage?.used_bytes ?? 0;
  const max = me.storage?.max_bytes ?? 0;
  const pct = max > 0 ? Math.min(100, (used / max) * 100) : 0;
  return (
    <Page title="Account">
      <section className="rounded-lg bg-raised/60 p-5">
        <div className="flex flex-wrap items-baseline justify-between gap-x-6 gap-y-1">
          <span className="min-w-0 truncate text-[15px] font-medium">{me.user.email}</span>
          <span className="text-sm text-muted-foreground">{planLine(me)}</span>
        </div>
        <div className="mt-6">
          <div className="flex items-baseline justify-between text-sm">
            <span className="text-muted-foreground">Storage</span>
            <span className="tabular-nums">
              {formatBytes(used)} <span className="text-muted-foreground">of {formatBytes(max)}</span>
            </span>
          </div>
          <div className="mt-2 h-1.5 overflow-hidden rounded-[3px] bg-background" role="progressbar" aria-valuenow={Math.round(pct)} aria-valuemin={0} aria-valuemax={100} aria-label="Storage used">
            <div className="h-full rounded-[3px] bg-brand" style={{ width: `${Math.max(pct, 1)}%` }} />
          </div>
        </div>
      </section>
      <Soon />
      <div className="pt-4">
        <Button variant="outline" onClick={() => void signOut()}>
          Sign out
        </Button>
      </div>
    </Page>
  );
}
