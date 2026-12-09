import * as React from "react";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";

export type NoteNameRequest =
  | { mode: "child"; dir: string; parentLabel: string }
  | { mode: "rename"; path: string; title: string };

/** Asks for a title before creating a sub-note or renaming one. */
export function NoteNameDialog({
  request,
  previewPath,
  onClose,
  onSubmit,
}: {
  request: NoteNameRequest | null;
  previewPath: (title: string) => string;
  onClose: () => void;
  onSubmit: (title: string) => Promise<void>;
}) {
  const [value, setValue] = React.useState("");
  const [busy, setBusy] = React.useState(false);

  React.useEffect(() => {
    if (request) setValue(request.mode === "rename" ? request.title : "");
  }, [request]);

  const title = value.trim();
  const isChild = request?.mode === "child";

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    if (!title || busy) return;
    setBusy(true);
    try {
      await onSubmit(title);
    } finally {
      setBusy(false);
    }
  }

  return (
    <Dialog open={request !== null} onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="sm:max-w-md">
        <form onSubmit={(e) => void submit(e)} className="flex flex-col gap-5">
          <DialogHeader>
            <DialogTitle className="font-medium">{isChild ? "New sub-note" : "Rename note"}</DialogTitle>
            <DialogDescription>
              {request?.mode === "child"
                ? `Inside ${request.parentLabel}`
                : previewPath(value.trim() || "untitled") && previewPath(value.trim() || "untitled") !== request?.path
                  ? "Changes the title and renames the file. Links to it are updated."
                  : "Changes the title."}
            </DialogDescription>
          </DialogHeader>
          <div className="flex flex-col gap-2">
            <Input
              autoFocus
              value={value}
              onChange={(e) => setValue(e.target.value)}
              placeholder="Title"
              aria-label="Title"
              className="h-10 text-[0.9375rem] md:text-[0.9375rem]"
            />
            {previewPath(title || "untitled") && (
              <p className="truncate font-mono text-[0.75rem] text-faint">{previewPath(title || "untitled")}</p>
            )}
          </div>
          <DialogFooter>
            <Button type="button" variant="ghost" onClick={onClose}>
              Cancel
            </Button>
            <Button type="submit" disabled={!title || busy}>
              {isChild ? "Create" : "Rename"}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
