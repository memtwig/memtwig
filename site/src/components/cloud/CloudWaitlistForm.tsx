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
      <div className="rounded-2xl border border-[#58cc7d]/35 bg-[#58cc7d]/10 p-6">
        <div className="flex items-center gap-2.5 text-base font-medium text-white">
          <Check size={18} className="text-[#58cc7d]" aria-hidden />
          <span>You're on the list.</span>
        </div>
        <p className="mt-2 text-sm text-zinc-300">{joined}</p>
        <div className="mt-5">
          <Button type="button" variant="outline" size="sm" onClick={() => setJoined(null)}>
            Use another email
          </Button>
        </div>
      </div>
    );
  }

  return (
    <form onSubmit={handleSubmit} className="space-y-6">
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

      <div>
        <label htmlFor="cloud-waitlist-email" className="block text-sm font-medium text-white">
          Email
        </label>
        <Input
          id="cloud-waitlist-email"
          name="email"
          type="email"
          required
          autoComplete="email"
          placeholder="you@example.com"
          value={email}
          onChange={(e) => setEmail(e.target.value)}
          className="mt-2"
        />
      </div>

      <fieldset>
        <legend className="block text-sm font-medium text-white">Which chat do you use most?</legend>
        <div className="mt-2.5 flex flex-wrap gap-2">
          {chats.map((c) => (
            <Button
              key={c.id}
              type="button"
              size="sm"
              variant="outline"
              aria-pressed={chat === c.id}
              onClick={() => setChat(c.id)}
              className={chat === c.id ? "border-[#58cc7d]/70 bg-[#58cc7d]/15 text-white hover:bg-[#58cc7d]/20" : "text-zinc-300"}
            >
              {c.label}
            </Button>
          ))}
        </div>
      </fieldset>

      {error && (
        <p role="alert" className="text-sm text-red-400">
          {error}
        </p>
      )}

      <div className="pt-1">
        <Button type="submit" size="lg" disabled={submitting} className="w-full sm:w-auto">
          {submitting ? "Joining..." : "Join early access"}
        </Button>
        <p className="mt-3 text-xs leading-relaxed text-zinc-500">
          We only email you about Memtwig Cloud. See the{" "}
          <a href="/privacy" className="underline underline-offset-4 hover:text-zinc-300">
            privacy policy
          </a>
          .
        </p>
      </div>
    </form>
  );
}
