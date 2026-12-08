import type { Me } from "@/lib/api";
import { daysLeft, formatDay } from "@/lib/format";

export type PlanState =
  | { kind: "readonly" }
  | { kind: "trial-pending" }
  | { kind: "trial"; days: number; endsOn: string }
  | { kind: "subscribed"; plan: string; status: string; renewsOn: string }
  | { kind: "other"; label: string };

const ACTIVE_STATUSES = new Set(["active", "trialing", "past_due"]);

export function planName(plan: string): string {
  if (plan === "pro") return "Pro";
  if (plan === "personal" || plan === "personal_annual") return "Personal";
  if (plan === "trial") return "Trial";
  return plan ? plan[0].toUpperCase() + plan.slice(1) : "No plan";
}

export function isSubscribed(me: Me): boolean {
  const sub = me.subscription;
  return Boolean(sub && sub.plan && sub.plan !== "trial" && sub.plan !== "readonly" && ACTIVE_STATUSES.has(sub.status));
}

export function planState(me: Me): PlanState {
  if (me.is_read_only) return { kind: "readonly" };
  if (isSubscribed(me)) {
    return {
      kind: "subscribed",
      plan: planName(me.subscription.plan),
      status: me.subscription.status,
      renewsOn: formatDay(me.subscription.current_period_end),
    };
  }
  if ((me.tenant.plan || me.subscription?.plan) === "trial") {
    if (!me.tenant.trial_ends_at && !me.tenant.trial_started_at) return { kind: "trial-pending" };
    const d = daysLeft(me.tenant.trial_ends_at);
    return { kind: "trial", days: d ?? 0, endsOn: formatDay(me.tenant.trial_ends_at) };
  }
  return { kind: "other", label: planName(me.tenant.plan) };
}

/** One short line for the sidebar account button. */
export function planLine(me: Me): string {
  const s = planState(me);
  switch (s.kind) {
    case "readonly":
      return "Read-only";
    case "trial-pending":
      return "Trial not started";
    case "trial":
      return `Trial, ${s.days} ${s.days === 1 ? "day" : "days"} left`;
    case "subscribed":
      return `${s.plan} plan`;
    default:
      return s.label;
  }
}
