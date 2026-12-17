import * as React from "react";
import { Slot } from "@radix-ui/react-slot";
import { cva, type VariantProps } from "class-variance-authority";
import { cn } from "@/lib/utils";

const buttonVariants = cva(
  "inline-flex items-center justify-center gap-2 whitespace-nowrap rounded-full text-sm font-medium transition-all focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background disabled:pointer-events-none disabled:opacity-50 cursor-pointer",
  {
    variants: {
      variant: {
        default: "bg-primary text-primary-foreground shadow-[0_8px_20px_-8px_rgba(27,38,54,0.45)] hover:bg-ink-hover hover:-translate-y-px",
        outline: "border border-ink/[0.1] bg-white text-foreground shadow-[0_1px_2px_rgba(27,38,54,0.05)] hover:border-ink/20 hover:bg-white hover:-translate-y-px",
        ghost: "text-muted-foreground hover:bg-ink/[0.06] hover:text-foreground",
        secondary: "bg-secondary text-secondary-foreground hover:bg-well",
        amber: "bg-amber text-ink shadow-[0_8px_20px_-8px_rgba(212,145,68,0.6)] hover:bg-[#eeb576] hover:-translate-y-px",
        dark: "bg-ink text-canvas hover:bg-ink-hover",
      },
      size: {
        default: "h-10 px-5 py-2",
        sm: "h-8 px-3.5 text-sm",
        lg: "h-12 px-6 text-sm sm:text-base",
        icon: "h-9 w-9",
      },
    },
    defaultVariants: {
      variant: "default",
      size: "default",
    },
  },
);

export interface ButtonProps
  extends React.ButtonHTMLAttributes<HTMLButtonElement>,
    VariantProps<typeof buttonVariants> {
  asChild?: boolean;
}

const Button = React.forwardRef<HTMLButtonElement, ButtonProps>(
  ({ className, variant, size, asChild = false, ...props }, ref) => {
    const Comp = asChild ? Slot : "button";
    return (
      <Comp
        className={cn(buttonVariants({ variant, size, className }))}
        ref={ref}
        {...props}
      />
    );
  },
);
Button.displayName = "Button";

export { Button, buttonVariants };
