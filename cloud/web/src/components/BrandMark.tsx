import { cn } from "@/lib/utils";

/** Memtwig twig mark (same geometry as site/public/favicon.svg). */
export function BrandMark({ className }: { className?: string }) {
  return (
    <svg viewBox="0 0 32 32" fill="none" aria-hidden="true" className={cn("size-6 shrink-0", className)}>
      <rect width="32" height="32" rx="8" fill="#58cc7d" />
      <path d="M16 24.5V8" stroke="#111312" strokeWidth="2.6" strokeLinecap="round" />
      <path d="M16 18.2L22 12.2" stroke="#111312" strokeWidth="2.6" strokeLinecap="round" />
      <path d="M16 13.8L10.2 9.4" stroke="#111312" strokeWidth="2.6" strokeLinecap="round" />
      <circle cx="22.5" cy="11.7" r="2.2" fill="#111312" />
    </svg>
  );
}
