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
    <div className="flex h-full min-h-0 md:py-2 md:pr-2">
      <div className="min-h-0 flex-1 overflow-y-auto bg-background md:rounded-xl md:bg-surface">
        <div className="mx-auto w-full max-w-[760px] px-5 pt-8 pb-32 md:px-10 md:pt-14 md:pb-20">
          <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-4">
            <h1 className="text-3xl font-semibold tracking-tight md:text-4xl">{title}</h1>
            {actions && <div className="flex flex-wrap items-center gap-2">{actions}</div>}
          </div>
          <div className="mt-8 space-y-4 md:mt-10">{children}</div>
        </div>
      </div>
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
    <section className={cn("rounded-[10px] bg-raised/60 p-5 md:p-6", className)}>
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

/** Nested row card inside a Section (6 px radius, concentric with the 10 px section). */
export function Row({ className, children }: { className?: string; children: React.ReactNode }) {
  return <div className={cn("rounded-sm bg-background/70 px-4 py-3", className)}>{children}</div>;
}

export function Dot({ tone }: { tone: "ok" | "warn" | "bad" | "muted" }) {
  const color = tone === "ok" ? "bg-brand" : tone === "warn" ? "bg-amber-400" : tone === "bad" ? "bg-[#f0604f]" : "bg-faint";
  return <span aria-hidden="true" className={cn("inline-block size-1.5 shrink-0 rounded-full", color)} />;
}
