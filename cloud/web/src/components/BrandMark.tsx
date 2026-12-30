import { cn } from "@/lib/utils";

/** Orbit Atlas mark, small-size cut (orbit-brand suite-marks/atlas-g/atlas-small), no tile. */
export function BrandMark({ className }: { className?: string }) {
  return (
    <svg viewBox="0 0 256 256" fill="currentColor" aria-hidden="true" className={cn("size-6 shrink-0 text-[#121314] dark:text-[#F4F3EF]", className)}>
      <path d="M56.20 197.60A100 100 0 1 1 199.80 197.60A82 82 0 1 0 56.20 197.60ZM82.05 208.12A68 68 0 1 1 173.95 208.12A51 51 0 1 0 82.05 208.12Z" />
      <circle cx="128" cy="186" r="37" />
    </svg>
  );
}
