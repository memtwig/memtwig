import * as React from "react";
import { cn } from "@/lib/utils";

/** Single reading column inside the inset panel, shared by Connect, Curator and Account. */
export function Page({
  title,
  actions,
  children,
}: {
  title: string;
  actions?: React.ReactNode;
  children: React.ReactNode;
}) {
  return (
    // Same column and title as Connect and Curator; the Shell scroller owns scrolling and the surface.
    <div className="mx-auto flex w-full max-w-[760px] flex-col gap-12 px-6 pt-24 pb-24 md:px-12 md:pt-28">
      <header className="flex flex-wrap items-end justify-between gap-4">
        <h1 className="text-[2.5rem] leading-[1.08] font-medium tracking-[-0.032em] text-foreground md:text-[3.25rem]">
          {title}
        </h1>
        {actions && <div className="flex flex-wrap items-center gap-2">{actions}</div>}
      </header>
      <div className="space-y-4">{children}</div>
    </div>
  );
}

/** Tonal card on the panel surface; sections are separated by space, not rules. */
export function Section({
  title,
  aside,
  children,
  className,
}: {
  title?: string;
  aside?: React.ReactNode;
  children: React.ReactNode;
  className?: string;
}) {
  return (
    <section className={cn("rounded-3xl border border-border bg-raised/70 p-5 md:p-6 dark:bg-raised/60", className)}>
      {(title || aside) && (
        <div className="mb-4 flex flex-wrap items-center justify-between gap-x-4 gap-y-2">
          {title && <h2 className="text-base font-semibold tracking-tight">{title}</h2>}
          {aside}
        </div>
      )}
      {children}
    </section>
  );
}

/** Nested row card inside a Section (14 px radius, concentric with the 24 px section). */
export function Row({ className, children }: { className?: string; children: React.ReactNode }) {
  return <div className={cn("rounded-[14px] border border-border bg-surface px-4 py-3 shadow-[0_1px_2px_rgb(27_38_54/0.03)] dark:bg-surface/80 dark:shadow-none", className)}>{children}</div>;
}

export function Dot({ tone }: { tone: "ok" | "warn" | "bad" | "muted" }) {
  const color = tone === "ok" ? "bg-sage" : tone === "warn" ? "bg-amber" : tone === "bad" ? "bg-terracotta" : "bg-faint";
  return <span aria-hidden="true" className={cn("inline-block size-1.5 shrink-0 rounded-full", color)} />;
}
