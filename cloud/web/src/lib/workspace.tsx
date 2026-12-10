import * as React from "react";
import { api, type Me, type NoteSummary } from "@/lib/api";

type NotesState =
  | { status: "loading" }
  | { status: "error" }
  | { status: "ready"; notes: NoteSummary[]; folders: string[] };

type Workspace = {
  me: Me;
  readOnly: boolean;
  notes: NotesState;
  reloadNotes: () => Promise<void>;
  refreshMe: () => Promise<Me | null>;
  signOut: () => Promise<void>;
};

const Ctx = React.createContext<Workspace | null>(null);

export function WorkspaceProvider({
  me: initialMe,
  onSignedOut,
  children,
}: {
  me: Me;
  onSignedOut: () => void;
  children: React.ReactNode;
}) {
  const [me, setMe] = React.useState(initialMe);
  const [notes, setNotes] = React.useState<NotesState>({ status: "loading" });

  const reloadNotes = React.useCallback(async () => {
    try {
      const res = await api.notes();
      setNotes({ status: "ready", notes: res.notes ?? [], folders: res.folders ?? [] });
    } catch {
      setNotes((prev) => (prev.status === "ready" ? prev : { status: "error" }));
    }
  }, []);

  const refreshMe = React.useCallback(async () => {
    try {
      const next = await api.me();
      setMe(next);
      return next;
    } catch {
      /* 401 is handled globally */
      return null;
    }
  }, []);

  const signOut = React.useCallback(async () => {
    try {
      sessionStorage.removeItem(`memtwig-passkey-prompt-dismissed:${me.user.id}`);
    } catch {
      /* storage unavailable */
    }
    try {
      await api.logout();
    } catch {
      /* the session may already be gone (revoke-all); signing out locally is enough */
    }
    onSignedOut();
  }, [me.user.id, onSignedOut]);

  React.useEffect(() => {
    void reloadNotes();
  }, [reloadNotes]);

  const value = React.useMemo(
    () => ({ me, readOnly: me.is_read_only, notes, reloadNotes, refreshMe, signOut }),
    [me, notes, reloadNotes, refreshMe, signOut],
  );
  return <Ctx.Provider value={value}>{children}</Ctx.Provider>;
}

export function useWorkspace(): Workspace {
  const v = React.useContext(Ctx);
  if (!v) throw new Error("useWorkspace outside WorkspaceProvider");
  return v;
}
