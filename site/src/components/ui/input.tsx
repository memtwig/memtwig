import * as React from "react";
import { cn } from "@/lib/utils";

export const Input = React.forwardRef<HTMLInputElement, React.InputHTMLAttributes<HTMLInputElement>>(
  ({ className, ...props }, ref) => (
    <input
      ref={ref}
      className={cn(
        "flex h-11 w-full rounded-xl border border-ink/[0.12] bg-white px-4 text-sm text-foreground placeholder:text-ink-3 focus-visible:border-amber-deep focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[#e8a962]/30 disabled:cursor-not-allowed disabled:opacity-50",
        className,
      )}
      {...props}
    />
  ),
);
Input.displayName = "Input";
