import * as React from "react";
import { flushSync } from "react-dom";

// Tiny history router. Section changes run inside a View Transition (content pane only);
// query-only changes inside a section stay instant.

export type Section = "notes" | "graph" | "episodes" | "connect" | "curator" | "account";
export const SECTIONS: Section[] = ["notes", "graph", "episodes", "connect", "curator", "account"];

export type Location = { section: Section; params: URLSearchParams };

// /billing is the Stripe (or stub) return URL: it renders the Account section.
const ALIASES: Record<string, Section> = { billing: "account" };

export function sectionOf(pathname: string): Section {
  const seg = pathname.replace(/^\/+/, "").split("/")[0];
  if (SECTIONS.includes(seg as Section)) return seg as Section;
  return ALIASES[seg] ?? "notes";
}

function parse(): Location {
  return { section: sectionOf(window.location.pathname), params: new URLSearchParams(window.location.search) };
}

export function currentPath(): string {
  return window.location.pathname.replace(/^\/+/, "").split("/")[0];
}

const listeners = new Set<() => void>();
let current = parse();

function emit() {
  current = parse();
  listeners.forEach((fn) => fn());
}

window.addEventListener("popstate", emit);

/**
 * A guard returns true to let navigation through. Returning false holds it; the guard keeps
 * `proceed` and calls it later (for example after a "Discard changes?" dialog).
 */
export type NavGuard = (proceed: () => void) => boolean;
let guard: NavGuard | null = null;
export function setNavGuard(fn: NavGuard | null) {
  guard = fn;
}

export function navigate(to: string, opts: { replace?: boolean } = {}) {
  if (guard && !guard(() => go(to, opts))) return;
  go(to, opts);
}

function go(to: string, opts: { replace?: boolean }) {
  const prevSection = current.section;
  const apply = () => {
    if (opts.replace) window.history.replaceState(null, "", to);
    else window.history.pushState(null, "", to);
    emit();
  };
  const nextSection = sectionOf(new URL(to, window.location.origin).pathname);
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
  const seg = currentPath();
  if (!SECTIONS.includes(seg as Section) && !(seg in ALIASES)) {
    window.history.replaceState(null, "", "/notes" + window.location.search);
    emit();
  }
}
