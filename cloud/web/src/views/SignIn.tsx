import * as React from "react";
import { api, ApiError, errorMessage } from "@/lib/api";
import { getAssertion, passkeysSupported } from "@/lib/webauthn";
import { EnvelopeSimple, Fingerprint, LockSimple, MarkdownLogo, PlugsConnected } from "@phosphor-icons/react";
import { BrandMark } from "@/components/BrandMark";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";

type Busy = "idle" | "link" | "passkey";
type Problem = { message: string; code?: string } | null;

const EMAIL_RE = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;
const RESEND_SECONDS = 30;

type AuthConfig = { signup_mode: "open" | "invite_only"; passkeys_enabled: boolean };
const DEFAULT_CONFIG: AuthConfig = { signup_mode: "open", passkeys_enabled: true };

export function SignIn({ onSignedIn }: { onSignedIn: () => void | Promise<void> }) {
  const [email, setEmail] = React.useState("");
  const [busy, setBusy] = React.useState<Busy>("idle");
  const [problem, setProblem] = React.useState<Problem>(null);
  const [sentTo, setSentTo] = React.useState<string | null>(null);
  const [cooldown, setCooldown] = React.useState(0);
  const [inviteCode, setInviteCode] = React.useState("");
  const [config, setConfig] = React.useState<AuthConfig>(DEFAULT_CONFIG);
  const [inviteFromUrl, setInviteFromUrl] = React.useState(false);
  const [invitePrompted, setInvitePrompted] = React.useState(false);
  const inviteRef = React.useRef<HTMLInputElement>(null);
  const hasPasskeys = React.useMemo(passkeysSupported, []) && config.passkeys_enabled;

  React.useEffect(() => {
    const invite = new URLSearchParams(window.location.search).get("invite")?.trim();
    if (invite) {
      setInviteCode(invite);
      setInviteFromUrl(true);
    }
    let cancelled = false;
    api
      .authConfig()
      .then((c) => {
        if (!cancelled) setConfig({ signup_mode: c.signup_mode, passkeys_enabled: c.passkeys_enabled !== false });
      })
      .catch(() => {});
    return () => {
      cancelled = true;
    };
  }, []);

  React.useEffect(() => {
    if (cooldown <= 0) return;
    const t = window.setTimeout(() => setCooldown((c) => c - 1), 1000);
    return () => window.clearTimeout(t);
  }, [cooldown]);

  // Never shown up front: only for ?invite= links or after the backend says this email needs one.
  const showInvite =
    inviteFromUrl ||
    invitePrompted ||
    problem?.code === "invite_required" ||
    problem?.code === "invalid_invite";

  React.useEffect(() => {
    if (invitePrompted) inviteRef.current?.focus();
  }, [invitePrompted]);

  async function sendLink(target: string) {
    setProblem(null);
    if (!EMAIL_RE.test(target)) {
      setProblem({ message: errorMessage(new ApiError(400, "invalid_email")), code: "invalid_email" });
      return;
    }
    setBusy("link");
    try {
      await api.requestMagicLink(target, inviteCode.trim() || undefined);
      setSentTo(target);
      setCooldown(RESEND_SECONDS);
    } catch (err) {
      const code = err instanceof ApiError ? err.code : undefined;
      if (code === "invite_required" || code === "invalid_invite") setInvitePrompted(true);
      setProblem({ message: errorMessage(err), code });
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
    <main className="signin-stage relative flex min-h-dvh flex-col lg:grid lg:h-dvh lg:grid-cols-[minmax(0,1.04fr)_minmax(0,1fr)]">
      {/* Inset warm ambient card: brand, the 3D mascot with its mini-bots, calm positioning copy */}
      <div className="shrink-0 px-3 pt-3 sm:px-4 sm:pt-4 lg:h-full lg:p-[18px]">
        <section
          aria-label="Memtwig Cloud"
          className="signin-glow relative flex flex-col overflow-hidden rounded-[22px] px-4 pt-3.5 pb-3 sm:px-5 sm:pt-4 sm:pb-3.5 lg:h-full lg:rounded-[28px] lg:px-10 lg:pt-[30px] lg:pb-10"
        >
          <div aria-hidden="true" className="signin-amb signin-amb-c" />
          <div aria-hidden="true" className="signin-amb signin-amb-a" />
          <div aria-hidden="true" className="signin-amb signin-amb-b" />
          <div aria-hidden="true" className="signin-amb signin-amb-d" />

          <header className="relative flex items-center gap-2.5">
            <span className="flex size-[34px] items-center justify-center rounded-[10px] bg-[#1b2636] shadow-[inset_0_1px_0_rgb(255_255_255/0.14),0_4px_12px_-4px_rgb(27_38_54/0.45)] dark:bg-[#222a39] dark:shadow-[inset_0_1px_0_rgb(255_255_255/0.08),0_0_0_1px_rgb(243_239_231/0.08)]">
              <BrandMark className="size-[21px] text-[#F6F3EC] dark:text-[#F6F3EC]" />
            </span>
            <span className="text-[17px] font-semibold tracking-[-0.02em] text-foreground">memtwig</span>
            <span className="rounded-full border border-[rgb(143_82_18/0.14)] bg-white/65 px-2 py-0.5 text-[11px] font-medium tracking-wide text-brand uppercase dark:border-white/10 dark:bg-white/5">
              Cloud
            </span>
          </header>

          <div className="relative flex flex-1 flex-col items-center justify-center text-center">
            <div className="signin-mascot-tile mx-auto w-[176px] sm:w-[196px] lg:w-[min(400px,100%,45vh)] dark:my-2 dark:w-[136px] dark:sm:w-[152px] dark:lg:my-0 dark:lg:mb-2 dark:lg:w-[min(300px,100%,36vh)]">
              <img
                src="/signin-mascot.webp"
                alt=""
                width={800}
                height={800}
                decoding="async"
                draggable={false}
                className="signin-mascot block aspect-square w-full select-none"
              />
            </div>

            <div className="hidden max-w-[480px] flex-col items-center lg:flex">
              <p className="mt-[22px] text-[2.375rem] leading-[1.06] font-semibold tracking-[-0.035em] text-balance text-foreground xl:text-[2.75rem]">
                Everything you know, <span className="text-brand">in one calm place.</span>
              </p>
              <p className="mt-3.5 max-w-[400px] text-[15.5px] leading-relaxed text-balance text-subtle">
                Your notes stay plain Markdown, your AI chats remember what matters, and your vault stays yours.
              </p>
              <ul className="mt-6 flex flex-wrap justify-center gap-2" aria-label="Highlights">
                <li className="signin-pill inline-flex items-center gap-2 rounded-full py-1.5 pr-3.5 pl-3 text-[13px] font-medium text-foreground">
                  <MarkdownLogo className="size-4 text-amber" weight="fill" aria-hidden="true" />
                  Plain Markdown
                </li>
                <li className="signin-pill inline-flex items-center gap-2 rounded-full py-1.5 pr-3.5 pl-3 text-[13px] font-medium text-foreground">
                  <PlugsConnected className="size-4 text-lavender" weight="fill" aria-hidden="true" />
                  MCP ready
                </li>
                <li className="signin-pill inline-flex items-center gap-2 rounded-full py-1.5 pr-3.5 pl-3 text-[13px] font-medium text-foreground">
                  <LockSimple className="size-4 text-sage" weight="fill" aria-hidden="true" />
                  Private vault
                </li>
              </ul>
            </div>
          </div>
        </section>
      </div>

      {/* Form panel */}
      <div className="relative flex flex-1 flex-col items-center justify-start px-4 pt-5 pb-7 sm:px-6 sm:pt-7 sm:pb-8 lg:min-h-0 lg:justify-center lg:overflow-y-auto lg:px-10 lg:pt-12 lg:pb-7">
        <div className="w-full max-w-[420px] rounded-3xl border border-border bg-surface p-6 shadow-[0_1px_2px_rgb(27_38_54/0.04),0_8px_28px_rgb(27_38_54/0.05),0_32px_64px_-32px_rgb(27_38_54/0.12)] sm:p-8 dark:shadow-[0_24px_60px_-24px_rgb(0_0_0/0.6)]">
          {sentTo ? (
            <section aria-live="polite">
              <span
                aria-hidden="true"
                className="mb-5 flex size-11 items-center justify-center rounded-2xl bg-brand-soft text-brand"
              >
                <EnvelopeSimple className="size-[22px]" weight="duotone" />
              </span>
              <h1 className="text-[1.75rem] leading-tight font-semibold tracking-[-0.03em]">Check your email</h1>
              <p className="mt-2.5 text-[15px] leading-relaxed text-subtle">
                Sign-in link sent to <span className="font-medium break-all text-foreground">{sentTo}</span>.
              </p>
              <div className="mt-7 flex flex-col gap-2.5">
                <Button
                  variant="outline"
                  size="lg"
                  disabled={cooldown > 0 || busy !== "idle"}
                  onClick={() => sendLink(sentTo)}
                  className="h-12 rounded-xl text-[15px] tabular-nums"
                >
                  {busy === "link" ? "Sending..." : cooldown > 0 ? `Resend in ${cooldown}s` : "Resend link"}
                </Button>
                <Button
                  variant="ghost"
                  size="lg"
                  className="h-12 rounded-xl text-[15px] text-subtle"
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
              <h1 className="text-[1.75rem] leading-tight font-semibold tracking-[-0.03em]">Sign in</h1>
              <p className="mt-2 text-[15px] leading-relaxed text-subtle">We'll email you a one-tap link. No password needed.</p>
              <form
                className="mt-7 space-y-3"
                noValidate
                onSubmit={(e) => {
                  e.preventDefault();
                  void sendLink(email.trim());
                }}
              >
                <label htmlFor="email" className="block text-[13px] font-medium text-subtle">
                  Email
                </label>
                <Input
                  id="email"
                  type="email"
                  inputMode="email"
                  autoComplete="username webauthn"
                  placeholder="you@example.com"
                  value={email}
                  onChange={(e) => {
                    setEmail(e.target.value);
                    if (!inviteFromUrl) setInvitePrompted(false);
                  }}
                  aria-invalid={problem?.code === "invalid_email" || undefined}
                  className="h-12 rounded-xl bg-canvas/60 px-3.5 text-[15px] md:text-[15px] dark:bg-raised"
                />
                {showInvite && (
                  <>
                    <label htmlFor="invite" className="block pt-1 text-[13px] font-medium text-subtle">
                      Invite code
                    </label>
                    <Input
                      id="invite"
                      ref={inviteRef}
                      type="text"
                      autoComplete="off"
                      autoCapitalize="none"
                      spellCheck={false}
                      placeholder="Enter your beta invite code"
                      value={inviteCode}
                      onChange={(e) => setInviteCode(e.target.value)}
                      aria-invalid={problem?.code === "invalid_invite" || undefined}
                      className="h-12 rounded-xl bg-canvas/60 px-3.5 text-[15px] md:text-[15px] dark:bg-raised"
                    />
                  </>
                )}
                <Button
                  type="submit"
                  size="lg"
                  className="mt-1 h-12 w-full rounded-xl text-[15px] font-semibold"
                  disabled={busy !== "idle"}
                >
                  {busy === "link" ? "Sending..." : "Email me a sign-in link"}
                </Button>
              </form>

              {hasPasskeys && (
                <>
                  <div className="my-5 flex items-center gap-3 text-xs text-faint" aria-hidden="true">
                    <span className="h-px flex-1 bg-border" />
                    or
                    <span className="h-px flex-1 bg-border" />
                  </div>
                  <Button
                    variant="outline"
                    size="lg"
                    className="h-12 w-full gap-2 rounded-xl text-[15px]"
                    disabled={busy !== "idle"}
                    onClick={signInWithPasskey}
                  >
                    <Fingerprint className="size-5 text-brand" aria-hidden="true" />
                    {busy === "passkey" ? "Waiting for passkey..." : "Sign in with a passkey"}
                  </Button>
                </>
              )}

              {problem && <ProblemLine problem={problem} />}
            </section>
          )}
        </div>

        <footer className="mt-6 flex flex-wrap items-center justify-center gap-x-5 gap-y-1 text-xs text-faint">
          <a href="https://memtwig.com/cloud" className="rounded-sm hover:text-subtle focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none">
            memtwig.com
          </a>
          <span aria-hidden="true" className="size-1 rounded-full bg-faint/50" />
          <a href="https://memtwig.com/privacy" className="rounded-sm hover:text-subtle focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none">
            Privacy
          </a>
        </footer>
      </div>
    </main>
  );
}

function ProblemLine({ problem }: { problem: NonNullable<Problem> }) {
  if (problem.code === "invite_required") {
    return (
      <p role="status" className="mt-4 rounded-xl bg-brand-soft px-3 py-2.5 text-sm leading-relaxed text-subtle">
        {problem.message}
      </p>
    );
  }
  return (
    <p role="alert" className="mt-4 flex gap-2 rounded-xl bg-remove-soft px-3 py-2.5 text-sm leading-relaxed text-destructive">
      <span aria-hidden="true" className="mt-[0.55em] size-1.5 shrink-0 rounded-full bg-terracotta" />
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
