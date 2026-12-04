package install

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// piManagedMarker marks the extension file as owned by `memtwig install pi`.
// An extension file without it is treated as hand-written and never overwritten.
const piManagedMarker = "memtwig:managed-extension"

// piExtensionTemplate is the TypeScript extension written to
// ~/.pi/agent/extensions/memtwig.ts. It runs `memtwig hook pi` for the
// session-start identity block and for the per-prompt prefetch, and injects
// the returned context as a hidden custom message.
const piExtensionTemplate = `// memtwig:managed-extension v1
// Installed by "memtwig install pi". Re-running the installer overwrites this file.
// Remove it (or delete the marker above) to keep a hand-written version.

import { spawn, type ChildProcess } from "node:child_process";
import type { ExtensionAPI } from "@earendil-works/pi-coding-agent";

const MEMTWIG_BIN = __MEMTWIG_BIN__;
const PROMPT_TIMEOUT_MS = 12_000;
const SESSION_TIMEOUT_MS = 5_000;

function readContext(raw: string): string {
	const text = raw.trim();
	if (!text) return "";
	try {
		const parsed = JSON.parse(text) as { additionalContext?: unknown };
		return typeof parsed.additionalContext === "string" ? parsed.additionalContext.trim() : "";
	} catch {
		return "";
	}
}

// Runs "memtwig hook pi ..." with a JSON payload on stdin and resolves with the
// additionalContext the hook wants injected ("" when there is nothing to add).
function runHook(
	args: string[],
	payload: Record<string, unknown>,
	timeoutMs: number,
	signal?: AbortSignal,
): Promise<string> {
	return new Promise((resolve) => {
		let timer: ReturnType<typeof setTimeout> | undefined;
		let settled = false;
		const finish = (value: string) => {
			if (settled) return;
			settled = true;
			if (timer) clearTimeout(timer);
			resolve(value);
		};

		let child: ChildProcess;
		try {
			child = spawn(MEMTWIG_BIN, args, { stdio: ["pipe", "pipe", "ignore"] });
		} catch {
			finish("");
			return;
		}

		timer = setTimeout(() => child.kill("SIGKILL"), timeoutMs);
		let out = "";
		child.stdout?.setEncoding("utf8");
		child.stdout?.on("data", (chunk: string) => {
			out += chunk;
		});
		child.on("error", () => finish(""));
		child.on("close", () => finish(readContext(out)));
		if (signal) {
			if (signal.aborted) child.kill("SIGKILL");
			else signal.addEventListener("abort", () => child.kill("SIGKILL"), { once: true });
		}
		child.stdin?.on("error", () => {});
		child.stdin?.end(JSON.stringify(payload));
	});
}

export default function (pi: ExtensionAPI) {
	// Identity / SOUL context is fetched once per session in the background and
	// attached to the first user prompt, so session start is never blocked.
	let identity: Promise<string> = Promise.resolve("");
	let identityPending = false;

	pi.on("session_start", (_event, ctx) => {
		identityPending = true;
		identity = runHook(["hook", "pi", "--event", "session-start"], { cwd: ctx.cwd }, SESSION_TIMEOUT_MS);
	});

	pi.on("before_agent_start", async (event, ctx) => {
		if (event.messageType !== "user") return;
		const prompt = event.prompt?.trim();
		if (!prompt) return;

		const parts: string[] = [];
		if (identityPending) {
			identityPending = false;
			const text = await identity;
			if (text) parts.push(text);
		}

		const prefetch = await runHook(
			["hook", "pi"],
			{ prompt, cwd: ctx.cwd, session_id: ctx.sessionManager.getSessionId() },
			PROMPT_TIMEOUT_MS,
			ctx.signal,
		);
		if (prefetch) parts.push(prefetch);
		if (parts.length === 0) return;

		return {
			message: { customType: "memtwig", content: parts.join("\n\n"), display: false },
		};
	});
}
`

func piPaths(home string) (mcpPath, extPath string) {
	agentDir := filepath.Join(home, ".pi", "agent")
	return filepath.Join(agentDir, "mcp.json"), filepath.Join(agentDir, "extensions", "memtwig.ts")
}

func installPi(bin, home string, dryRun bool) (Result, error) {
	mcpPath, extPath := piPaths(home)

	mcpData, err := readJSONMap(mcpPath)
	if err != nil {
		return Result{}, err
	}
	servers, _ := mcpData["mcpServers"].(map[string]any)
	if servers == nil {
		servers = map[string]any{}
	}
	mcpChanged := false
	existing, exists := servers["memtwig"]
	switch {
	case !exists:
		mcpChanged = true
	case isMemtwigCommand(existing) && !isMemtwigStdioEntry(existing, bin):
		// Our own entry pointing somewhere else (older binary path): refresh it.
		mcpChanged = true
	}
	if mcpChanged {
		servers["memtwig"] = map[string]any{"command": bin, "args": []string{"mcp"}}
		mcpData["mcpServers"] = servers
	}
	mcpOut, err := json.MarshalIndent(mcpData, "", "  ")
	if err != nil {
		return Result{}, err
	}

	wantExt := strings.ReplaceAll(piExtensionTemplate, "__MEMTWIG_BIN__", strconv.Quote(bin))
	extChanged := false
	extPreview := "(already up to date)"
	raw, readErr := os.ReadFile(extPath)
	switch {
	case readErr == nil && string(raw) == wantExt:
	case readErr == nil && !strings.Contains(string(raw), piManagedMarker):
		extPreview = "(left untouched: file exists and is not managed by memtwig)"
	case readErr != nil && !errors.Is(readErr, os.ErrNotExist):
		return Result{}, readErr
	default:
		extChanged = true
		extPreview = wantExt
	}

	res := Result{
		Harness:    "pi",
		ConfigPath: mcpPath + " + " + extPath,
		Changed:    mcpChanged || extChanged,
		DryRun:     dryRun,
		Preview:    fmt.Sprintf("# %s\n%s\n\n# %s\n%s", mcpPath, string(mcpOut), extPath, extPreview),
	}
	if dryRun {
		return res, nil
	}
	if mcpChanged {
		if err := writeWithBackup(mcpPath, append(mcpOut, '\n')); err != nil {
			return res, err
		}
	}
	if extChanged {
		if err := writeWithBackup(extPath, []byte(wantExt)); err != nil {
			return res, err
		}
	}
	return res, nil
}

// isMemtwigCommand reports whether an mcpServers.memtwig entry was created by
// memtwig itself (command basename is a memtwig binary), so the installer may
// refresh it. Custom wrappers are left alone.
func isMemtwigCommand(entry any) bool {
	m, ok := entry.(map[string]any)
	if !ok {
		return false
	}
	cmd, _ := m["command"].(string)
	if cmd == "" {
		return false
	}
	switch strings.ToLower(filepath.Base(cmd)) {
	case "memtwig", "memtwig.real", "memtwig.exe":
		return true
	}
	return false
}

func isMemtwigStdioEntry(entry any, bin string) bool {
	m, ok := entry.(map[string]any)
	if !ok {
		return false
	}
	if cmd, _ := m["command"].(string); cmd != bin {
		return false
	}
	args, _ := m["args"].([]any)
	if len(args) != 1 {
		return false
	}
	first, _ := args[0].(string)
	return first == "mcp"
}
