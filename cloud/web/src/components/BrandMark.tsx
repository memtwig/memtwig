import { cn } from "@/lib/utils";

/** Memtwig Dawn Horizon mark: bare "m" monogram + amber dot, no tile (matches brand-kit mark-light/mark-dark). */
export function BrandMark({ className }: { className?: string }) {
  return (
    <svg viewBox="0 0 64 64" fill="none" aria-hidden="true" className={cn("size-6 shrink-0 text-[#1B2636] dark:text-[#F6F3EC]", className)}>
      <path d="M13 46V27C13 21.5 17.2 17.5 22.5 17.5C27.8 17.5 32 21.5 32 27V46" stroke="currentColor" strokeWidth="5.2" strokeLinecap="round" />
      <path d="M32 27C32 21.5 36.2 17.5 41.5 17.5C46.8 17.5 51 21.5 51 27V35.5" stroke="currentColor" strokeWidth="5.2" strokeLinecap="round" />
      <circle cx="51" cy="45" r="4.4" className="fill-[#D68C45] dark:fill-[#E8A962]" />
    </svg>
  );
}
