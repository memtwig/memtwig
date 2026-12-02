import * as React from "react";
import { toast } from "sonner";
import { Trash } from "@phosphor-icons/react";
import { api, ApiError, errorMessage, type BillingPlan, type Passkey } from "@/lib/api";
import { useWorkspace } from "@/lib/workspace";
import { formatBytes, formatDay } from "@/lib/format";
import { isSubscribed, planName, planState } from "@/lib/plan";
import { currentPath, navigate, useLocation } from "@/lib/router";
import { createCredential, passkeysSupported } from "@/lib/webauthn";
import { Page, Section, Row, Dot } from "@/components/Page";
import { SegmentedTabs } from "@/components/SegmentedTabs";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";

export function AccountPage() {
  const { refreshMe } = useWorkspace();
  const loc = useLocation();

  // Return from Stripe Checkout / Portal (or the staging stub): /billing?status=success|cancel.
  React.useEffect(() => {
    if (currentPath() !== "billing") return;
    const status = loc.params.get("status");
    void (async () => {
      let me = await refreshMe();
      // Stripe confirms through a webhook that can land a moment after the redirect.
      for (let i = 0; status === "success" && me && !isSubscribed(me) && i < 5; i++) {
        await new Promise((r) => setTimeout(r, 1500));
        me = await refreshMe();
      }
      if (status === "cancel") toast("Checkout cancelled");
      else if (status === "success") {
        if (me && isSubscribed(me)) toast.success("Subscription active");
        else toast("Payment received. Your plan updates in a minute.");
      } else if (me?.is_read_only) toast("Subscription cancelled");
      else toast("Billing updated");
    })();
    navigate("/account", { replace: true });
  }, []); // run once on mount

  React.useEffect(() => {
    if (window.location.hash === "#plan") document.getElementById("plan")?.scrollIntoView({ block: "start" });
  }, []);

  return (
    <Page title="Account">
      <Profile />
      <Plan />
      <Passkeys />
      <Data />
      <Sessions />
    </Page>
  );
}

function Profile() {
  const { me } = useWorkspace();
  const used = me.storage?.used_bytes ?? 0;
  const max = me.storage?.max_bytes ?? 0;
  const pct = max > 0 ? Math.min(100, (used / max) * 100) : 0;
  return (
    <Section>
      <p className="min-w-0 truncate text-lg font-semibold tracking-tight">{me.user.email}</p>
      <p className="mt-1 text-sm text-muted-foreground">Member since {formatDay(me.user.created_at)}</p>
      <div className="mt-6">
        <div className="flex items-baseline justify-between gap-4 text-sm">
          <span className="text-subtle">Storage</span>
          <span className="tabular-nums">
            {formatBytes(used)} <span className="text-muted-foreground">of {formatBytes(max)}</span>
          </span>
        </div>
        <div
          className="mt-2 h-1.5 overflow-hidden rounded-[3px] bg-background/70"
          role="progressbar"
          aria-valuenow={Math.round(pct)}
          aria-valuemin={0}
          aria-valuemax={100}
          aria-label="Storage used"
        >
          <div className={pct > 90 ? "h-full rounded-[3px] bg-[#f0604f]" : "h-full rounded-[3px] bg-brand"} style={{ width: `${Math.max(pct, 1)}%` }} />
        </div>
      </div>
    </Section>
  );
}

function Plan() {
  const { me } = useWorkspace();
  const s = planState(me);
  const subscribed = isSubscribed(me);
  const canManage = subscribed || me.subscription?.has_customer;
  const [cycle, setCycle] = React.useState<BillingPlan>("personal");
  const [busy, setBusy] = React.useState<"idle" | "checkout" | "portal">("idle");

  async function go(kind: "checkout" | "portal") {
    setBusy(kind);
    try {
      const res = kind === "checkout" ? await api.checkout(cycle) : await api.portal();
      window.location.assign(res.url);
    } catch (err) {
      toast.error(errorMessage(err));
      setBusy("idle");
    }
  }

  let headline: string;
  let detail = "";
  let tone: "ok" | "warn" | "bad" | "muted" = "muted";
  switch (s.kind) {
    case "readonly":
      headline = "Read-only";
      detail = "Subscribe to edit notes and resume the curator.";
      tone = "bad";
      break;
    case "trial-pending":
      headline = "Trial not started";
      detail = "14 days from your first chat connection.";
      break;
    case "trial":
      headline = `Trial, ${s.days} ${s.days === 1 ? "day" : "days"} left`;
      detail = s.endsOn ? `Ends ${s.endsOn}` : "";
      tone = s.days <= 3 ? "warn" : "ok";
      break;
    case "subscribed":
      headline = `${s.plan} plan`;
      detail = [s.status === "past_due" ? "Payment past due" : "", s.renewsOn ? `Renews ${s.renewsOn}` : ""].filter(Boolean).join(". ");
      tone = s.status === "past_due" ? "warn" : "ok";
      break;
    default:
      headline = planName(me.tenant.plan);
  }

  return (
    <Section title="Plan and billing" className="scroll-mt-6">
      <div id="plan" className="flex items-start gap-3">
        <span className="flex h-[22px] items-center">
          <Dot tone={tone} />
        </span>
        <div>
          <p className="text-[15px] font-semibold tabular-nums">{headline}</p>
          {detail && <p className="mt-1 text-sm text-subtle">{detail}</p>}
        </div>
      </div>

      {(!subscribed || canManage) && (
        <div className="mt-5 flex flex-col gap-3 sm:flex-row sm:flex-wrap sm:items-center">
          {!subscribed && (
            <>
              <SegmentedTabs
                label="Billing cycle"
                value={cycle}
                onValueChange={(v) => setCycle(v as BillingPlan)}
                items={[
                  { value: "personal", label: "Monthly" },
                  { value: "personal_annual", label: "Yearly" },
                ]}
              />
              <Button className="h-11 px-5 md:h-10" disabled={busy !== "idle"} onClick={() => void go("checkout")}>
                {busy === "checkout" ? "Opening checkout..." : s.kind === "readonly" ? "Subscribe" : "Upgrade"}
              </Button>
            </>
          )}
          {canManage && (
            <Button variant="outline" className="h-11 md:h-10" disabled={busy !== "idle"} onClick={() => void go("portal")}>
              {busy === "portal" ? "Opening..." : "Manage billing"}
            </Button>
          )}
        </div>
      )}

      {me.billing_stub && (
        <p className="mt-5 flex items-center gap-2 text-[13px] text-muted-foreground">
          <Dot tone="warn" />
          Staging: simulated billing, no real charges
        </p>
      )}
    </Section>
  );
}

function Passkeys() {
  const { refreshMe, signOut } = useWorkspace();
  const [list, setList] = React.useState<Passkey[] | null>(null);
  const [failed, setFailed] = React.useState(false);
  const [adding, setAdding] = React.useState(false);
  const [problem, setProblem] = React.useState<{ code: string; message: string } | null>(null);
  const [toDelete, setToDelete] = React.useState<Passkey | null>(null);
  const [deleting, setDeleting] = React.useState(false);
  const supported = React.useMemo(passkeysSupported, []);

  const load = React.useCallback(async () => {
    try {
      const res = await api.passkeys();
      setList(res.passkeys ?? []);
      setFailed(false);
    } catch {
      setFailed(true);
    }
  }, []);
  React.useEffect(() => {
    void load();
  }, [load]);

  async function add() {
    setProblem(null);
    setAdding(true);
    try {
      const begin = await api.passkeyRegisterBegin();
      const attestation = await createCredential(begin.options);
      await api.passkeyRegisterFinish(begin.challenge_id, deviceLabel(), attestation);
      toast.success("Passkey added");
      await load();
      void refreshMe();
    } catch (err) {
      if (err instanceof DOMException) {
        if (err.name !== "NotAllowedError" && err.name !== "AbortError") {
          setProblem({ code: "device", message: "This device couldn't create a passkey." });
        }
      } else {
        setProblem({ code: err instanceof ApiError ? err.code : "unknown", message: errorMessage(err) });
      }
    } finally {
      setAdding(false);
    }
  }

  async function remove() {
    if (!toDelete) return;
    setDeleting(true);
    try {
      await api.deletePasskey(toDelete.id);
      toast.success("Passkey deleted");
      setToDelete(null);
      await load();
      void refreshMe();
    } catch (err) {
      toast.error(errorMessage(err));
    } finally {
      setDeleting(false);
    }
  }

  return (
    <Section
      title="Passkeys"
      aside={
        supported && (
          <Button variant="outline" className="h-10 md:h-9" disabled={adding} onClick={() => void add()}>
            {adding ? "Waiting for device..." : "Add passkey"}
          </Button>
        )
      }
    >
      {problem && (
        <div role="alert" className="mb-3 flex flex-col gap-3 rounded-sm bg-[#f0604f]/[0.08] px-4 py-3 sm:flex-row sm:items-center sm:justify-between">
          <p className="flex items-start gap-2 text-sm text-[#f4a493]">
            <span className="mt-[0.5em]">
              <Dot tone="bad" />
            </span>
            {problem.message}
          </p>
          {problem.code === "reauth_required" && (
            <Button variant="outline" size="sm" className="h-9 shrink-0" onClick={() => void signOut()}>
              Sign in again
            </Button>
          )}
        </div>
      )}
      {list === null && !failed && (
        <div className="space-y-2" aria-busy="true">
          <Skeleton className="h-14 rounded-sm bg-background/70" />
        </div>
      )}
      {failed && <p className="text-sm text-muted-foreground">Couldn't load passkeys.</p>}
      {list && list.length === 0 && <Row className="text-[14px] text-muted-foreground">No passkeys yet</Row>}
      {list && list.length > 0 && (
        <ul className="space-y-2">
          {list.map((p) => (
            <li key={p.id}>
              <Row className="flex items-center gap-3 py-2.5 pr-2">
                <div className="min-w-0 flex-1">
                  <p className="truncate text-[14px] font-medium">{p.label || "Passkey"}</p>
                  <p className="mt-0.5 text-[13px] text-muted-foreground tabular-nums">
                    Added {formatDay(p.created_at)}
                    {p.last_used_at ? `, last used ${formatDay(p.last_used_at)}` : ", never used"}
                  </p>
                </div>
                <Button
                  variant="ghost"
                  size="icon"
                  aria-label={`Delete passkey ${p.label || ""}`.trim()}
                  className="size-10 shrink-0 text-muted-foreground hover:text-[#f4a493] md:size-9"
                  onClick={() => setToDelete(p)}
                >
                  <Trash className="size-[18px]" />
                </Button>
              </Row>
            </li>
          ))}
        </ul>
      )}

      <AlertDialog open={toDelete !== null} onOpenChange={(o) => !deleting && !o && setToDelete(null)}>
        <AlertDialogContent className="sm:max-w-md">
          <AlertDialogHeader>
            <AlertDialogTitle>Delete this passkey?</AlertDialogTitle>
            <AlertDialogDescription>{toDelete?.label || "Passkey"}</AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={deleting}>Cancel</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              disabled={deleting}
              onClick={(e) => {
                e.preventDefault();
                void remove();
              }}
            >
              {deleting ? "Deleting..." : "Delete"}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </Section>
  );
}

function deviceLabel(): string {
  const ua = navigator.userAgent;
  const os = /iPhone/.test(ua)
    ? "iPhone"
    : /iPad/.test(ua)
      ? "iPad"
      : /Android/.test(ua)
        ? "Android"
        : /Mac/.test(ua)
          ? "Mac"
          : /Windows/.test(ua)
            ? "Windows"
            : /Linux/.test(ua)
              ? "Linux"
              : "This device";
  const browser = /Edg\//.test(ua) ? "Edge" : /Firefox\//.test(ua) ? "Firefox" : /Chrome\//.test(ua) ? "Chrome" : /Safari\//.test(ua) ? "Safari" : "";
  return browser ? `${os}, ${browser}` : os;
}

function Data() {
  return (
    <Section title="Your data">
      <Row className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
        <div>
          <p className="text-[14px] font-medium">Vault export</p>
          <p className="mt-0.5 text-[13px] text-muted-foreground">Markdown files, one .zip</p>
        </div>
        <Button variant="outline" className="h-10 shrink-0 md:h-9" asChild>
          <a href="/api/v1/export.zip" download>
            Download vault (.zip)
          </a>
        </Button>
      </Row>
    </Section>
  );
}

function Sessions() {
  const { signOut } = useWorkspace();
  const [confirm, setConfirm] = React.useState(false);
  const [busy, setBusy] = React.useState(false);

  async function revokeAll() {
    setBusy(true);
    try {
      await api.revokeAll();
      toast.success("Signed out everywhere");
      setConfirm(false);
      await signOut();
    } catch (err) {
      // revoke-all also ends this session, so a 401 here still means success.
      if (err instanceof ApiError && err.status === 401) await signOut();
      else toast.error(errorMessage(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <Section title="Sessions">
      <div className="flex flex-col gap-2 sm:flex-row">
        <Button variant="outline" className="h-10" onClick={() => void signOut()}>
          Sign out
        </Button>
        <Button
          variant="ghost"
          className="h-10 text-[#f4a493] hover:bg-[#f0604f]/10 hover:text-[#f4a493] dark:hover:bg-[#f0604f]/10"
          onClick={() => setConfirm(true)}
        >
          Sign out all devices and chats
        </Button>
      </div>

      <AlertDialog open={confirm} onOpenChange={(o) => !busy && setConfirm(o)}>
        <AlertDialogContent className="sm:max-w-md">
          <AlertDialogHeader>
            <AlertDialogTitle>Sign out everywhere?</AlertDialogTitle>
            <AlertDialogDescription>
              Ends every browser session and disconnects Claude and ChatGPT. Your passkeys stay.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={busy}>Cancel</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              disabled={busy}
              onClick={(e) => {
                e.preventDefault();
                void revokeAll();
              }}
            >
              {busy ? "Signing out..." : "Sign out everywhere"}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </Section>
  );
}
