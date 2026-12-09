import { ServiceIcon } from "@/components/ServiceIcons";
import type { AgentId } from "@/lib/portal-types";
import { cn } from "@/lib/utils";

const SIZES = {
  xs: { box: "size-4", icon: "size-2.5" },
  sm: { box: "size-5", icon: "size-3" },
  md: { box: "size-7", icon: "size-4" },
} as const;

/** Real service glyphs inside a quiet tinted container so AI authorship reads unmistakably. */
export function AgentAvatar({
  agent,
  size = "sm",
  className,
}: {
  agent: AgentId | "cursor";
  size?: keyof typeof SIZES;
  className?: string;
}) {
  return (
    <span
      aria-hidden="true"
      className={cn(
        "inline-flex shrink-0 items-center justify-center rounded-full bg-secondary text-foreground ring-1 ring-border ring-inset",
        SIZES[size].box,
        className,
      )}
    >
      <ServiceIcon id={agent} className={SIZES[size].icon} />
    </span>
  );
}

export function YouAvatar({
  size = "sm",
  initial = "Y",
  className,
}: {
  size?: keyof typeof SIZES;
  initial?: string;
  className?: string;
}) {
  return (
    <span
      aria-hidden="true"
      className={cn(
        "inline-flex shrink-0 items-center justify-center rounded-full bg-[#1b2636] font-medium text-white uppercase",
        size === "xs" ? "size-4 text-[0.5625rem]" : size === "sm" ? "size-5 text-[0.625rem]" : "size-7 text-xs",
        className,
      )}
    >
      {initial.slice(0, 1)}
    </span>
  );
}
