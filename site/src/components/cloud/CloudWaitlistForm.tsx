import * as React from "react";
import { Check } from "@phosphor-icons/react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";

type Chat = "claude" | "chatgpt" | "both";

const chats: Array<{ id: Chat; label: string }> = [
  { id: "claude", label: "Claude" },
  { id: "chatgpt", label: "ChatGPT" },
  { id: "both", label: "Both" },
];

// Posts to the same /api/waitlist endpoint as the original form.
// plan "pro" is the Personal plan; the chat choice travels in primaryAgent.
export function CloudWaitlistForm() {
  const [email, setEmail] = React.useState("");
  const [chat, setChat] = React.useState<Chat>("both");
  const [website, setWebsite] = React.useState("");
  const [submitting, setSubmitting] = React.useState(false);
  const [error, setError] = React.useState<string | null>(null);
  const [joined, setJoined] = React.useState<string | null>(null);

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setError(null);
    const trimmed = email.trim();
    if (!trimmed) {
      setError("Enter your email.");
      return;
    }

    setSubmitting(true);
    try {
      const res = await fetch("/api/waitlist", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          email: trimmed,
          plan: "pro",
          teamSize: "solo",
          primaryAgent: `cloud:${chat}`,
          website,
        }),
      });
      const data = await res.json().catch(() => null);
      if (!res.ok || !data?.ok) {
        setError(data?.error || "Could not submit. Please retry.");
        return;
      }
      setJoined(trimmed.toLowerCase());
    } catch {
      setError("Network error. Please retry.");
    } finally {
      setSubmitting(false);
    }
  };

  if (joined) {
    return (
      <div className="flex flex-col gap-4 rounded-[28px] border border-[#e8a962]/35 bg-[#e8a962]/10 p-6 sm:flex-row sm:items-center sm:justify-between sm:p-8">
        <div>
          <p className="flex items-center gap-2.5 text-xl font-medium text-white">
            <Check size={20} className="text-[#e8a962]" aria-hidden />
            You're on the list.
          </p>
          <p className="mt-2 text-base text-zinc-300">We'll write to {joined} when your spot opens.</p>
        </div>
        <Button type="button" variant="outline" onClick={() => setJoined(null)}>
          Use another email
        </Button>
      </div>
    );
  }

  return (
    <form onSubmit={handleSubmit}>
      <div className="sr-only" aria-hidden="true">
        <label htmlFor="cloud-waitlist-website">Website</label>
        <Input
          id="cloud-waitlist-website"
          name="website"
          type="text"
          tabIndex={-1}
          autoComplete="off"
          value={website}
          onChange={(e) => setWebsite(e.target.value)}
        />
      </div>

      <div className="flex flex-col gap-2 rounded-[28px] border border-white/12 bg-[#111113] p-2 transition-colors focus-within:border-[#e8a962]/60 sm:flex-row sm:items-center sm:rounded-full">
        <label htmlFor="cloud-waitlist-email" className="sr-only">
          Email
        </label>
        <Input
          id="cloud-waitlist-email"
          name="email"
          type="email"
          required
          autoComplete="email"
          placeholder="Your email"
          value={email}
          onChange={(e) => setEmail(e.target.value)}
          className="h-14 flex-1 rounded-full border-0 bg-transparent px-5 text-base focus-visible:ring-0 sm:text-lg"
        />
        <Button type="submit" size="lg" disabled={submitting} className="h-14 w-full px-8 sm:w-auto">
          {submitting ? "Joining..." : "Join early access"}
        </Button>
      </div>

      {error && (
        <p role="alert" className="mt-3 px-5 text-sm text-red-400">
          {error}
        </p>
      )}

      <div className="mt-5 flex flex-col gap-4 px-1 sm:flex-row sm:items-center sm:justify-between sm:px-5">
        <fieldset className="flex flex-wrap items-center gap-x-4 gap-y-3">
          <legend className="float-left mr-1 text-sm text-zinc-400">I mostly use</legend>
          <div className="inline-flex rounded-full border border-white/10 bg-white/[0.03] p-1">
            {chats.map((c) => (
              <Button
                key={c.id}
                type="button"
                size="sm"
                variant="ghost"
                aria-pressed={chat === c.id}
                onClick={() => setChat(c.id)}
                className={chat === c.id ? "bg-white/12 text-white hover:bg-white/12" : "text-zinc-400"}
              >
                {c.label}
              </Button>
            ))}
          </div>
        </fieldset>
        <a href="/privacy" className="text-sm text-zinc-500 underline-offset-4 hover:text-zinc-300 hover:underline">
          Privacy policy
        </a>
      </div>
    </form>
  );
}
