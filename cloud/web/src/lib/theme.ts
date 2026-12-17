import * as React from "react";

export type Theme = "light" | "dark";

function current(): Theme {
  return document.documentElement.classList.contains("dark") ? "dark" : "light";
}

export function applyTheme(theme: Theme) {
  const root = document.documentElement;
  root.classList.toggle("dark", theme === "dark");
  root.style.colorScheme = theme;
  document.querySelector('meta[name="theme-color"]')?.setAttribute("content", theme === "dark" ? "#0D1015" : "#F6F3EC");
  try {
    localStorage.setItem("memtwig-theme", theme);
  } catch {
    /* storage unavailable */
  }
  const url = new URL(window.location.href);
  if (url.searchParams.has("theme")) {
    url.searchParams.set("theme", theme);
    window.history.replaceState(null, "", url);
  }
}

/** Runs synchronously from main.tsx before React mounts (keeps CSP script-src 'self' strict). */
export function initTheme() {
  let next: Theme = "light";
  try {
    const q = new URLSearchParams(window.location.search).get("theme");
    if (q === "light" || q === "dark") {
      next = q;
    } else {
      const saved = localStorage.getItem("memtwig-theme");
      if (saved === "light" || saved === "dark") next = saved;
    }
  } catch {
    /* ignore */
  }
  applyTheme(next);
}

export function useTheme() {
  const [theme, setTheme] = React.useState<Theme>(current);
  const toggle = React.useCallback(() => {
    const next: Theme = current() === "dark" ? "light" : "dark";
    suspendTransitions();
    applyTheme(next);
    setTheme(next);
  }, []);
  return { theme, toggle };
}

/** Prevents every surface from animating its colors at once during a theme swap. */
function suspendTransitions() {
  const style = document.createElement("style");
  style.textContent = "*,*::before,*::after{transition:none!important}";
  document.head.appendChild(style);
  requestAnimationFrame(() => requestAnimationFrame(() => style.remove()));
}
