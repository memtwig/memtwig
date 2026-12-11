import * as React from "react";
import { Folder } from "@phosphor-icons/react";
import { Dialog, DialogContent, DialogTitle } from "@/components/ui/dialog";
import { cn } from "@/lib/utils";

/** Obsidian-style "Move to…": type to filter the vault's folders, Enter to move. */
export function MoveDialog({
  open,
  label,
  folders,
  exclude,
  onClose,
  onPick,
}: {
  open: boolean;
  /** What is being moved, shown in the placeholder. */
  label: string;
  folders: string[];
  /** Folders that are not valid targets (current folder, the moved folder and its subfolders). */
  exclude: (folder: string) => boolean;
  onClose: () => void;
  onPick: (folder: string) => void;
}) {
  const [query, setQuery] = React.useState("");
  const [cursor, setCursor] = React.useState(0);
  const listRef = React.useRef<HTMLUListElement>(null);

  React.useEffect(() => {
    if (open) {
      setQuery("");
      setCursor(0);
    }
  }, [open]);

  const options = React.useMemo(() => {
    const q = query.trim().toLowerCase();
    return ["", ...folders].filter((f) => !exclude(f) && (!q || (f || "/").toLowerCase().includes(q)));
  }, [folders, exclude, query]);

  React.useEffect(() => setCursor(0), [query]);
  React.useEffect(() => {
    listRef.current?.querySelector<HTMLElement>(`[data-index="${cursor}"]`)?.scrollIntoView({ block: "nearest" });
  }, [cursor]);

  return (
    <Dialog open={open} onOpenChange={(o) => !o && onClose()}>
      <DialogContent showCloseButton={false} className="top-[18%] translate-y-0 gap-0 overflow-hidden p-0 sm:max-w-lg">
        <DialogTitle className="sr-only">Move {label}</DialogTitle>
        <input
          autoFocus
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "ArrowDown") {
              e.preventDefault();
              setCursor((c) => Math.min(c + 1, options.length - 1));
            } else if (e.key === "ArrowUp") {
              e.preventDefault();
              setCursor((c) => Math.max(c - 1, 0));
            } else if (e.key === "Enter" && options[cursor] !== undefined) {
              e.preventDefault();
              onPick(options[cursor]);
            }
          }}
          placeholder={`Move “${label}” to…`}
          aria-label="Folder"
          className="h-12 w-full border-b border-border bg-transparent px-4 text-[0.9375rem] outline-none placeholder:text-faint"
        />
        <ul ref={listRef} role="listbox" aria-label="Folders" className="scroll-thin max-h-80 overflow-y-auto p-1.5">
          {options.length === 0 && <li className="px-3 py-2.5 text-[0.875rem] text-faint">No folders</li>}
          {options.map((f, i) => (
            <li key={f || "/"} role="option" aria-selected={i === cursor} data-index={i}>
              <button
                type="button"
                onMouseMove={() => setCursor(i)}
                onClick={() => onPick(f)}
                className={cn(
                  "flex h-9 w-full items-center gap-2.5 rounded-md px-3 text-left text-[0.875rem] text-foreground/90",
                  i === cursor && "bg-hover text-foreground",
                )}
              >
                <Folder className="size-[18px] shrink-0 text-faint" />
                <span className="truncate">{f || "/"}</span>
              </button>
            </li>
          ))}
        </ul>
        <p className="border-t border-border px-4 py-2 text-[0.75rem] text-faint">
          ↑↓ to choose · Enter to move · Esc to cancel
        </p>
      </DialogContent>
    </Dialog>
  );
}
