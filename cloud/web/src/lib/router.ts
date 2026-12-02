import * as React from "react";
import { flushSync } from "react-dom";

// Tiny history router. Section changes run inside a View Transition (content pane only);
// query-only changes inside a section stay instant.

export type Section = "notes" | "graph" | "connect" | "curator" | "account";
export const SECTIONS: Section[] = ["notes", "graph", "connect", "curator", "account"];

export type Location = { section: Section; params: URLSearchParams };

function parse(): Location {
  const seg = window.location.pathname.replace(/^\/+/, "").split("/")[0] as Section;
  const section = SECTIONS.includes(seg) ? seg : "notes";
  return { section, params: new URLSearchParams(window.location.search) };
}

const listeners = new Set<() => void>();
let current = parse();

function emit() {
  current = parse();
  listeners.forEach((fn) => fn());
}

window.addEventListener("popstate", emit);

export type NavGuard = () => boolean;
let guard: NavGuard | null = null;
/** A guard returns false to cancel navigation (unsaved edits). */
export function setNavGuard(fn: NavGuard | null) {
  guard = fn;
}

export function navigate(to: string, opts: { replace?: boolean } = {}) {
  if (guard && !guard()) return;
  const prevSection = current.section;
  const apply = () => {
    if (opts.replace) window.history.replaceState(null, "", to);
    else window.history.pushState(null, "", to);
    emit();
  };
  const nextSection = new URL(to, window.location.origin).pathname.replace(/^\/+/, "").split("/")[0];
  const reduced = window.matchMedia("(prefers-reduced-motion: reduce)").matches;
  const doc = document as Document & { startViewTransition?: (cb: () => void) => unknown };
  if (nextSection !== prevSection && doc.startViewTransition && !reduced) {
    doc.startViewTransition(() => flushSync(apply));
  } else {
    apply();
  }
}

export function useLocation(): Location {
  return React.useSyncExternalStore(
    (fn) => {
      listeners.add(fn);
      return () => listeners.delete(fn);
    },
    () => current,
  );
}

/** Normalises "/" to "/notes" once at boot. */
export function normaliseRoot() {
  const seg = window.location.pathname.replace(/^\/+/, "").split("/")[0];
  if (!SECTIONS.includes(seg as Section)) {
    window.history.replaceState(null, "", "/notes" + window.location.search);
    emit();
  }
}
