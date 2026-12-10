import * as React from "react";
import { toast } from "sonner";
import { Key } from "@phosphor-icons/react";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { registerPasskey } from "@/lib/passkey";
import { passkeysSupported } from "@/lib/webauthn";
import { useWorkspace } from "@/lib/workspace";

const DISMISSED_PREFIX = "memtwig-passkey-prompt-dismissed:";

function dismissedKey(userId: string): string {
  return `${DISMISSED_PREFIX}${userId}`;
}

export function clearPasskeyPromptDismissal(userId?: string) {
  try {
    if (userId) {
      sessionStorage.removeItem(dismissedKey(userId));
      return;
    }
    for (let i = sessionStorage.length - 1; i >= 0; i--) {
      const k = sessionStorage.key(i);
      if (k?.startsWith(DISMISSED_PREFIX)) sessionStorage.removeItem(k);
    }
  } catch {
    /* storage unavailable */
  }
}

function wasDismissed(userId: string): boolean {
  try {
    return sessionStorage.getItem(dismissedKey(userId)) === "1";
  } catch {
    return false;
  }
}

/**
 * One-tap passkey prompt, shown once after sign-in while the session is fresh enough to register
 * and the account has no passkey yet. Render it only when no blocking flow (onboarding) is open.
 */
export function PasskeyPromptModal() {
  const { me, refreshMe } = useWorkspace();
  const userId = me.user.id;
  const supported = React.useMemo(passkeysSupported, []);
  const eligible =
    supported &&
    (me.passkey_prompt_eligible === true || (me.passkeys_count === 0 && me.passkey_can_register === true));
  const [dismissed, setDismissed] = React.useState(() => wasDismissed(userId));
  const [busy, setBusy] = React.useState(false);
  const [status, setStatus] = React.useState<"idle" | "cancelled" | "error">("idle");
  const [problem, setProblem] = React.useState("");

  React.useEffect(() => {
    setDismissed(wasDismissed(userId));
  }, [userId]);

  const open = eligible && !dismissed;

  function dismiss() {
    try {
      sessionStorage.setItem(dismissedKey(userId), "1");
    } catch {
      /* storage unavailable: the prompt just comes back on the next load */
    }
    setDismissed(true);
  }

  async function save() {
    setBusy(true);
    setStatus("idle");
    try {
      const res = await registerPasskey();
      if (res.ok) {
        dismiss();
        toast.success("Passkey saved");
        void refreshMe();
      } else if (res.cancelled) {
        setStatus("cancelled");
      } else {
        setStatus("error");
        setProblem(res.message);
      }
    } finally {
      setBusy(false);
    }
  }

  return (
    <Dialog open={open} onOpenChange={(next) => !next && !busy && dismiss()}>
      <DialogContent showCloseButton={false} className="gap-5 text-center sm:max-w-sm">
        <Key aria-hidden="true" className="mx-auto size-6 text-muted-foreground" />
        <DialogHeader className="text-center sm:text-center">
          <DialogTitle className="font-medium">Save a passkey for this device</DialogTitle>
          <DialogDescription>
            Next time, sign in with Touch ID, Face ID, or your device lock instead of an email link.
          </DialogDescription>
        </DialogHeader>
        <div className="flex flex-col gap-2">
          <Button onClick={() => void save()} disabled={busy} className="h-10 w-full">
            {busy ? "Waiting for device..." : "Save passkey"}
          </Button>
          <Button
            variant="ghost"
            onClick={dismiss}
            disabled={busy}
            className="h-9 w-full font-normal text-muted-foreground hover:bg-hover hover:text-foreground dark:hover:bg-hover"
          >
            Not now
          </Button>
        </div>
        {status !== "idle" && (
          <p aria-live="polite" className="text-xs text-muted-foreground">
            {status === "cancelled" ? "Prompt dismissed on your device." : problem}
          </p>
        )}
      </DialogContent>
    </Dialog>
  );
}
