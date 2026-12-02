import * as React from "react";

// Keyboard-first helpers: single keys ("c", "/", "e"), two-key sequences ("g n")
// and "mod+s" (Cmd on macOS, Ctrl elsewhere). Plain keys are ignored while typing.

function isTyping(target: EventTarget | null): boolean {
  const el = target as HTMLElement | null;
  if (!el) return false;
  const tag = el.tagName;
  return tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT" || el.isContentEditable;
}

let pendingPrefix: { key: string; at: number } | null = null;

export function useShortcut(combo: string, handler: (e: KeyboardEvent) => void, enabled = true) {
  const ref = React.useRef(handler);
  ref.current = handler;

  React.useEffect(() => {
    if (!enabled) return;
    const parts = combo.toLowerCase().split(" ");
    const isMod = combo.startsWith("mod+");
    const modKey = isMod ? combo.slice(4).toLowerCase() : "";

    const onKey = (e: KeyboardEvent) => {
      if (e.defaultPrevented) return;
      const key = e.key.toLowerCase();
      if (isMod) {
        if ((e.metaKey || e.ctrlKey) && key === modKey) {
          e.preventDefault();
          ref.current(e);
        }
        return;
      }
      if (e.metaKey || e.ctrlKey || e.altKey) return;
      if (isTyping(e.target)) return;
      if (parts.length === 2) {
        if (pendingPrefix && pendingPrefix.key === parts[0] && Date.now() - pendingPrefix.at < 900 && key === parts[1]) {
          pendingPrefix = null;
          e.preventDefault();
          ref.current(e);
        }
        return;
      }
      if (key === parts[0]) {
        e.preventDefault();
        ref.current(e);
      }
    };
    const onPrefix = (e: KeyboardEvent) => {
      if (e.metaKey || e.ctrlKey || e.altKey || isTyping(e.target)) return;
      if (e.key.toLowerCase() === "g") pendingPrefix = { key: "g", at: Date.now() };
    };
    window.addEventListener("keydown", onKey);
    if (parts.length === 2) window.addEventListener("keyup", onPrefix);
    return () => {
      window.removeEventListener("keydown", onKey);
      window.removeEventListener("keyup", onPrefix);
    };
  }, [combo, enabled]);
}
