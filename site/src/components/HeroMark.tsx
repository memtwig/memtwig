import * as React from "react";
import { MotionConfig, motion, useReducedMotion } from "motion/react";

const INK = "#F6F3EC";
const DOT = "#E8A962";
const EASE = [0.22, 1, 0.36, 1] as const;

/**
 * The memtwig Dawn Horizon mark drawn inline (mark-dark.svg geometry): the bare
 * "m" monogram draws in arch by arch, then the dawn amber dot lands under the
 * second arch. On hover a signal runs up the first stem into the arch, the same
 * path a recalled note takes from the vault to the agent.
 */
export function HeroTwigBadge() {
  const prefersReduced = useReducedMotion();
  const [signal, setSignal] = React.useState(0);
  const fire = () => {
    if (!prefersReduced) setSignal((n) => n + 1);
  };

  return (
    <MotionConfig reducedMotion="user">
      <motion.span
        whileHover={{ scale: 1.05, rotate: -4 }}
        whileTap={{ scale: 0.97 }}
        transition={{ type: "spring", stiffness: 340, damping: 20 }}
        onHoverStart={fire}
        onTap={fire}
        className="twig-badge ml-3 inline-block size-10 cursor-pointer align-[-0.12em] rounded-[14px] bg-ink shadow-[0_10px_24px_-6px_rgba(27,38,54,0.4)] sm:ml-4 sm:size-14 xl:size-[3.75rem]"
        aria-hidden="true"
        tabIndex={-1}
      >
        <svg viewBox="0 0 64 64" className="block size-full" fill="none">
          {/* first arch, then the second one */}
          <path className="twig-stroke" pathLength={1} d="M13 46V27C13 21.5 17.2 17.5 22.5 17.5C27.8 17.5 32 21.5 32 27V46" stroke={INK} strokeWidth="5.2" strokeLinecap="round" style={{ ["--d" as string]: "0.15s" }} />
          <path className="twig-stroke" pathLength={1} d="M32 27C32 21.5 36.2 17.5 41.5 17.5C46.8 17.5 51 21.5 51 27V35.5" stroke={INK} strokeWidth="5.2" strokeLinecap="round" style={{ ["--d" as string]: "0.55s" }} />
          {/* dawn amber dot */}
          <circle className="twig-bud" cx="51" cy="45" r="4.4" fill={DOT} />
          {/* recall signal: runs up the first stem into the arch */}
          {signal > 0 && (
            <motion.path
              key={signal}
              d="M13 46V27C13 21.5 17.2 17.5 22.5 17.5C27.8 17.5 32 21.5 32 27V35.5"
              pathLength={1}
              stroke="#FFF6E8"
              strokeWidth="2"
              strokeLinecap="round"
              strokeLinejoin="round"
              strokeDasharray="0.28 1.4"
              initial={{ strokeDashoffset: 0.28, opacity: 1 }}
              animate={{ strokeDashoffset: -1, opacity: [1, 1, 0] }}
              transition={{ duration: 0.75, ease: EASE, times: [0, 0.8, 1] }}
            />
          )}
        </svg>
      </motion.span>
    </MotionConfig>
  );
}
