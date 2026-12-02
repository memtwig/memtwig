import * as React from "react";
import { api, onUnauthorized, type Me } from "@/lib/api";
import { normaliseRoot } from "@/lib/router";
import { WorkspaceProvider } from "@/lib/workspace";
import { SignIn } from "@/views/SignIn";
import { Shell } from "@/components/Shell";
import { Toaster } from "@/components/ui/sonner";
import { TooltipProvider } from "@/components/ui/tooltip";
import { BrandMark } from "@/components/BrandMark";
import { Button } from "@/components/ui/button";

type AuthState = { status: "loading" } | { status: "signed-out" } | { status: "error" } | { status: "signed-in"; me: Me };

export function App() {
  const [auth, setAuth] = React.useState<AuthState>({ status: "loading" });

  const load = React.useCallback(async () => {
    try {
      const me = await api.me();
      setAuth({ status: "signed-in", me });
    } catch (err) {
      const status = (err as { status?: number }).status;
      setAuth(status === 401 ? { status: "signed-out" } : { status: "error" });
    }
  }, []);

  React.useEffect(() => {
    void load();
    return onUnauthorized(() => setAuth({ status: "signed-out" }));
  }, [load]);

  React.useEffect(() => {
    if (auth.status === "signed-in") normaliseRoot();
  }, [auth.status]);

  return (
    <TooltipProvider delayDuration={300}>
      {auth.status === "loading" && (
        <div className="grid h-full place-items-center" aria-busy="true">
          <BrandMark className="size-8 animate-pulse opacity-70" />
        </div>
      )}
      {auth.status === "error" && (
        <div className="grid h-full place-items-center px-6 text-center">
          <div className="space-y-3">
            <BrandMark className="mx-auto size-8" />
            <p className="text-sm text-muted-foreground">Can't reach Memtwig Cloud.</p>
            <Button
              variant="outline"
              onClick={() => {
                setAuth({ status: "loading" });
                void load();
              }}
            >
              Try again
            </Button>
          </div>
        </div>
      )}
      {auth.status === "signed-out" && <SignIn onSignedIn={load} />}
      {auth.status === "signed-in" && (
        <WorkspaceProvider me={auth.me} onSignedOut={() => setAuth({ status: "signed-out" })}>
          <Shell />
        </WorkspaceProvider>
      )}
      <Toaster position="bottom-right" offset={{ bottom: 20, right: 20 }} mobileOffset={{ bottom: 92, left: 12, right: 12 }} />
    </TooltipProvider>
  );
}
