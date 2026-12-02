import * as React from "react";
import { api, ApiError, errorMessage } from "@/lib/api";
import { getAssertion, passkeysSupported } from "@/lib/webauthn";
import { BrandMark } from "@/components/BrandMark";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";

type Busy = "idle" | "link" | "passkey";
type Problem = { message: string; code?: string } | null;

const EMAIL_RE = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;
const RESEND_SECONDS = 30;

export function SignIn({ onSignedIn }: { onSignedIn: () => void | Promise<void> }) {
  const [email, setEmail] = React.useState("");
  const [busy, setBusy] = React.useState<Busy>("idle");
  const [problem, setProblem] = React.useState<Problem>(null);
  const [sentTo, setSentTo] = React.useState<string | null>(null);
  const [cooldown, setCooldown] = React.useState(0);
  const hasPasskeys = React.useMemo(passkeysSupported, []);

  React.useEffect(() => {
    if (cooldown <= 0) return;
    const t = window.setTimeout(() => setCooldown((c) => c - 1), 1000);
    return () => window.clearTimeout(t);
  }, [cooldown]);

  async function sendLink(target: string) {
    setProblem(null);
    if (!EMAIL_RE.test(target)) {
      setProblem({ message: errorMessage(new ApiError(400, "invalid_email")), code: "invalid_email" });
      return;
    }
    setBusy("link");
    try {
      await api.requestMagicLink(target);
      setSentTo(target);
      setCooldown(RESEND_SECONDS);
    } catch (err) {
      setProblem({ message: errorMessage(err), code: err instanceof ApiError ? err.code : undefined });
    } finally {
      setBusy("idle");
    }
  }

  async function signInWithPasskey() {
    setProblem(null);
    setBusy("passkey");
    try {
      const trimmed = email.trim();
      const begin = await api.passkeyLoginBegin(EMAIL_RE.test(trimmed) ? trimmed : undefined);
      const assertion = await getAssertion(begin.options);
      await api.passkeyLoginFinish(begin.challenge_id, assertion);
      await onSignedIn();
    } catch (err) {
      if (err instanceof DOMException) {
        setProblem({
          message:
            err.name === "NotAllowedError" || err.name === "AbortError"
              ? "Passkey sign-in was cancelled."
              : "This device couldn't use a passkey. Use an email link instead.",
        });
      } else {
        setProblem({ message: errorMessage(err), code: err instanceof ApiError ? err.code : undefined });
      }
    } finally {
      setBusy("idle");
    }
  }

  return (
    <main className="relative flex min-h-full flex-col bg-background">
      <div
        aria-hidden="true"
        className="pointer-events-none absolute inset-x-0 top-0 h-80 bg-[radial-gradient(60%_100%_at_50%_0%,rgb(88_204_125/0.07),transparent)]"
      />
      <header className="relative flex items-center gap-2.5 px-6 pt-6 md:px-10 md:pt-8">
        <BrandMark />
        <span className="text-[15px] font-semibold tracking-tight">Memtwig Cloud</span>
      </header>

      <div className="relative flex flex-1 items-center justify-center px-5 py-12">
        <div className="w-full max-w-[380px]">
          {sentTo ? (
            <section aria-live="polite">
              <h1 className="text-3xl font-semibold tracking-tight">Check your email</h1>
              <p className="mt-3 text-[15px] leading-relaxed text-subtle">
                Sign-in link sent to <span className="break-all text-foreground">{sentTo}</span>.
              </p>
              <div className="mt-8 flex flex-col gap-2.5">
                <Button
                  variant="outline"
                  size="lg"
                  disabled={cooldown > 0 || busy !== "idle"}
                  onClick={() => sendLink(sentTo)}
                  className="tabular-nums"
                >
                  {busy === "link" ? "Sending..." : cooldown > 0 ? `Resend in ${cooldown}s` : "Resend link"}
                </Button>
                <Button
                  variant="ghost"
                  size="lg"
                  onClick={() => {
                    setSentTo(null);
                    setProblem(null);
                  }}
                >
                  Use a different email
                </Button>
              </div>
              {problem && <ProblemLine problem={problem} />}
            </section>
          ) : (
            <section>
              <h1 className="text-3xl font-semibold tracking-tight">Sign in</h1>
              <form
                className="mt-8 space-y-3"
                noValidate
                onSubmit={(e) => {
                  e.preventDefault();
                  void sendLink(email.trim());
                }}
              >
                <label htmlFor="email" className="block text-sm font-medium text-subtle">
                  Email
                </label>
                <Input
                  id="email"
                  type="email"
                  inputMode="email"
                  autoComplete="username webauthn"
                  placeholder="you@example.com"
                  value={email}
                  onChange={(e) => setEmail(e.target.value)}
                  aria-invalid={problem?.code === "invalid_email" || undefined}
                  className="h-11 bg-surface text-[15px]"
                />
                <Button type="submit" size="lg" className="h-11 w-full text-[15px]" disabled={busy !== "idle"}>
                  {busy === "link" ? "Sending..." : "Email me a sign-in link"}
                </Button>
              </form>

              {hasPasskeys && (
                <>
                  <div className="my-6 flex items-center gap-3 text-xs text-faint" aria-hidden="true">
                    <span className="h-px flex-1 bg-border" />
                    or
                    <span className="h-px flex-1 bg-border" />
                  </div>
                  <Button
                    variant="outline"
                    size="lg"
                    className="h-11 w-full text-[15px]"
                    disabled={busy !== "idle"}
                    onClick={signInWithPasskey}
                  >
                    {busy === "passkey" ? "Waiting for passkey..." : "Sign in with a passkey"}
                  </Button>
                </>
              )}

              {problem && <ProblemLine problem={problem} />}
            </section>
          )}
        </div>
      </div>

      <footer className="relative flex flex-wrap items-center justify-center gap-x-5 gap-y-1 px-6 pb-8 text-xs text-faint">
        <a href="https://memtwig.com/cloud" className="hover:text-subtle">
          memtwig.com
        </a>
        <a href="https://memtwig.com/privacy" className="hover:text-subtle">
          Privacy
        </a>
      </footer>
    </main>
  );
}

function ProblemLine({ problem }: { problem: NonNullable<Problem> }) {
  return (
    <p role="alert" className="mt-4 flex gap-2 text-sm leading-relaxed text-[#f4a493]">
      <span aria-hidden="true" className="mt-[0.55em] size-1.5 shrink-0 rounded-full bg-[#f0604f]" />
      <span>
        {problem.message}
        {problem.code === "beta_capacity_reached" && (
          <>
            {" "}
            <a href="https://memtwig.com/cloud#waitlist" className="text-foreground underline underline-offset-4">
              Join the waitlist
            </a>
          </>
        )}
      </span>
    </p>
  );
}
