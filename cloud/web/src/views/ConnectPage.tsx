import * as React from "react";
import { toast } from "sonner";
import { useWorkspace } from "@/lib/workspace";
import { planState } from "@/lib/plan";
import { navigate } from "@/lib/router";
import { Page, Section, Dot } from "@/components/Page";
import { SegmentedTabs } from "@/components/SegmentedTabs";
import { TabsContent } from "@/components/ui/tabs";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";

const GUIDES: Record<"claude" | "chatgpt", string[]> = {
  claude: [
    "Open Claude and go to Settings, then Connectors.",
    "Choose Add custom connector.",
    "Name it Memtwig and paste your server URL.",
    "Select Add, then Approve on the Memtwig sign-in screen.",
  ],
  chatgpt: [
    "Open ChatGPT and go to Settings, then Apps & Connectors.",
    "Choose Create.",
    "Name it Memtwig and paste your server URL.",
    "Select Create, then Approve on the Memtwig sign-in screen.",
  ],
};

export function ConnectPage() {
  const { me } = useWorkspace();
  const [copied, setCopied] = React.useState(false);
  const [tab, setTab] = React.useState<"claude" | "chatgpt">("claude");

  async function copy() {
    try {
      await navigator.clipboard.writeText(me.mcp_url);
      setCopied(true);
      toast.success("Server URL copied");
      window.setTimeout(() => setCopied(false), 2000);
    } catch {
      toast.error("Couldn't copy. Select the URL and copy it manually.");
    }
  }

  return (
    <Page title="Connect">
      <TrialStatus />

      <Section title="Your server URL">
        <div className="flex flex-col gap-2 sm:flex-row">
          <Input
            id="mcp-url"
            readOnly
            aria-label="Memtwig server URL"
            value={me.mcp_url}
            onFocus={(e) => e.currentTarget.select()}
            className="h-11 min-w-0 bg-background/70 text-[15px] md:h-10 md:text-[14px]"
          />
          <Button onClick={copy} className="h-11 shrink-0 px-5 md:h-10" aria-live="polite">
            {copied ? "Copied" : "Copy URL"}
          </Button>
        </div>
      </Section>

      <Section title="Add Memtwig to your chat">
        <SegmentedTabs
          label="Chat app"
          value={tab}
          onValueChange={(v) => setTab(v as "claude" | "chatgpt")}
          items={[
            { value: "claude", label: "Claude" },
            { value: "chatgpt", label: "ChatGPT" },
          ]}
        >
          {(["claude", "chatgpt"] as const).map((key) => (
            <TabsContent key={key} value={key} className="mt-5">
              <ol className="space-y-2">
                {GUIDES[key].map((step, i) => (
                  <li key={i} className="flex gap-4 rounded-sm bg-background/70 px-4 py-3.5">
                    <span className="grid size-6 shrink-0 place-items-center rounded-[5px] bg-raised text-[13px] font-semibold text-subtle tabular-nums">
                      {i + 1}
                    </span>
                    <span className="pt-0.5 text-[15px] leading-relaxed text-foreground/90">{step}</span>
                  </li>
                ))}
              </ol>
            </TabsContent>
          ))}
        </SegmentedTabs>
      </Section>
    </Page>
  );
}

function TrialStatus() {
  const { me } = useWorkspace();
  const s = planState(me);

  if (s.kind === "readonly") {
    return (
      <Section className="bg-[#f0604f]/[0.08]">
        <div className="flex flex-col gap-4 sm:flex-row sm:items-center sm:justify-between">
          <div className="flex items-start gap-3">
            <span className="flex h-[22px] items-center">
              <Dot tone="bad" />
            </span>
            <div>
              <p className="text-[15px] font-semibold">Your workspace is read-only</p>
              <p className="mt-1 text-sm text-subtle">Chats can still read your notes. Pick a plan to save new ones.</p>
            </div>
          </div>
          <Button variant="outline" className="h-10 shrink-0" onClick={() => navigate("/account#plan")}>
            Choose a plan
          </Button>
        </div>
      </Section>
    );
  }

  let tone: "ok" | "warn" | "muted" = "muted";
  let headline = "";
  let detail = "";
  if (s.kind === "trial-pending") {
    tone = "muted";
    headline = "14-day trial";
    detail = "Starts the first time Claude or ChatGPT connects.";
  } else if (s.kind === "trial") {
    tone = s.days <= 3 ? "warn" : "ok";
    headline = `Trial, ${s.days} ${s.days === 1 ? "day" : "days"} left`;
    detail = s.endsOn ? `Ends ${s.endsOn}` : "";
  } else if (s.kind === "subscribed") {
    tone = "ok";
    headline = `${s.plan} plan`;
    detail = s.renewsOn ? `Renews ${s.renewsOn}` : "";
  } else {
    headline = s.label;
  }

  return (
    <Section>
      <div className="flex items-start gap-3">
        <span className="flex h-[22px] items-center">
          <Dot tone={tone} />
        </span>
        <div>
          <p className="text-[15px] font-semibold tabular-nums">{headline}</p>
          {detail && <p className="mt-1 text-sm text-subtle">{detail}</p>}
        </div>
      </div>
    </Section>
  );
}
