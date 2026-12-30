// Per-tool connection steps shown by the Connect wizard (ConnectView and onboarding).
import { INSTRUCTIONS_SETTINGS_URLS } from "@/lib/app-instructions";

export type ConnectTool = "claude" | "chatgpt" | "gemini" | "cursor" | "claude-code" | "other";

export type ConnectGuide = {
  id: ConnectTool;
  name: string;
  /** Phrase used inside sentences when `name` is generic (defaults to `name`). */
  subject?: string;
  /** Step 2 title override (defaults to `Paste it in ${name}`). */
  pasteTitle?: string;
  /** What the value to copy is, shown above it. */
  valueLabel: string;
  /** Step 1 title, e.g. "Copy your MCP URL". */
  copyTitle: string;
  copyLabel: string;
  copyToast: string;
  value: (url: string) => string;
  /** Where the value goes, as the tool names it. */
  pastePath: string;
  pasteSteps: string[];
  openUrl?: string;
  openLabel?: string;
  signIn: string;
  permissions: string;
  /** Where the paste-once instructions go so the tool uses Orbit Atlas without being tagged. */
  instructionsWhere: string;
  instructionsUrl?: string;
  /** Consumer chats also accept the rule as a chat message. */
  chatPrompt: boolean;
};

export const CONNECT_GUIDES: ConnectGuide[] = [
  {
    id: "claude",
    name: "Claude",
    valueLabel: "MCP server URL",
    copyTitle: "Copy your MCP URL",
    copyLabel: "Copy URL",
    copyToast: "URL copied",
    value: (url) => url,
    pastePath: "Customize → Connectors → Add custom connector",
    pasteSteps: [
      "Open Customize → Connectors in Claude, on web or desktop.",
      "Select Add custom connector.",
      "Name it Orbit Atlas, paste the URL, then select Add.",
    ],
    openUrl: "https://claude.ai/customize/connectors",
    openLabel: "Open Claude Connectors",
    signIn: "Claude opens an Orbit Atlas sign-in window. Sign in with your email link or passkey, then approve access.",
    permissions:
      "In Customize → Connectors → Orbit Atlas → Tool permissions, set Read-only tools and Save to Memory to Always allow.",
    instructionsWhere: "Settings → Your Claude → Instructions",
    instructionsUrl: INSTRUCTIONS_SETTINGS_URLS.claude,
    chatPrompt: true,
  },
  {
    id: "chatgpt",
    name: "ChatGPT",
    valueLabel: "MCP server URL",
    copyTitle: "Copy your MCP URL",
    copyLabel: "Copy URL",
    copyToast: "URL copied",
    value: (url) => url,
    pastePath: "Settings → Apps & Connectors → Create custom connector",
    pasteSteps: [
      "Open Settings → Apps & Connectors in ChatGPT.",
      "Turn on Developer mode under Advanced settings so notes can be saved.",
      "Select Create custom connector, name it Orbit Atlas, paste the URL, then select Create.",
    ],
    openUrl: "https://chatgpt.com/apps",
    openLabel: "Open ChatGPT Apps",
    signIn: "ChatGPT opens an Orbit Atlas sign-in window. Sign in with your email link or passkey, then approve access.",
    permissions:
      "Lookups run without prompts. When ChatGPT asks to confirm a save, tick Remember for this conversation.",
    instructionsWhere: "Settings → Personalization → Custom instructions",
    instructionsUrl: INSTRUCTIONS_SETTINGS_URLS.chatgpt,
    chatPrompt: true,
  },
  {
    id: "gemini",
    name: "Gemini",
    valueLabel: "MCP server URL",
    copyTitle: "Copy your MCP URL",
    copyLabel: "Copy URL",
    copyToast: "URL copied",
    value: (url) => url,
    pastePath: "Settings → Connected apps → Add MCP server",
    pasteSteps: [
      "Open Settings → Connected apps in Gemini.",
      "Select Add MCP server.",
      "Paste the URL, name it Orbit Atlas, then save.",
    ],
    openUrl: "https://gemini.google.com/apps",
    openLabel: "Open Gemini Apps",
    signIn: "Gemini opens an Orbit Atlas sign-in window. Sign in with your email link or passkey, then approve access.",
    permissions: "On the first memory call, choose Always allow so later lookups and saves stay silent.",
    instructionsWhere: "Settings → Personal context → Your instructions for Gemini",
    instructionsUrl: INSTRUCTIONS_SETTINGS_URLS.gemini,
    chatPrompt: true,
  },
  {
    id: "cursor",
    name: "Cursor",
    valueLabel: "MCP config",
    copyTitle: "Copy your MCP config",
    copyLabel: "Copy JSON",
    copyToast: "Config copied",
    value: (url) => `{"mcpServers":{"orbit-atlas":{"url":"${url}"}}}`,
    pastePath: "Settings → MCP → Add new global server",
    pasteSteps: [
      "Open Settings → MCP and select Add new global server, or edit ~/.cursor/mcp.json.",
      "Paste the JSON if the file is empty, or add the \"orbit-atlas\" entry inside your existing \"mcpServers\" object, then save.",
      "Check that orbit-atlas shows as connected in Settings → MCP.",
    ],
    signIn: "Cursor opens the Orbit Atlas sign-in page in your browser. Sign in with your email link or passkey, then approve access.",
    permissions: "If the browser does not open, use the Connect action next to orbit-atlas in Settings → MCP.",
    instructionsWhere: "Settings → Rules → User Rules, or .cursor/rules/orbit-atlas.mdc in a project",
    chatPrompt: false,
  },
  {
    id: "claude-code",
    name: "Claude Code",
    valueLabel: "Terminal command",
    copyTitle: "Copy the CLI command",
    copyLabel: "Copy command",
    copyToast: "Command copied",
    value: (url) => `claude mcp add --transport http --scope user orbit-atlas ${url}`,
    pastePath: "Your terminal, then /mcp in Claude Code",
    pasteSteps: [
      "Open a terminal.",
      "Paste the command and run it.",
      "In Claude Code, run /mcp, pick orbit-atlas, then select Authenticate.",
    ],
    signIn: "The browser opens the Orbit Atlas sign-in page. Sign in with your email link or passkey, then approve access.",
    permissions: "--scope user enables Orbit Atlas across all projects; omit it if you only want it in the current repo.",
    instructionsWhere: "~/.claude/CLAUDE.md, or the CLAUDE.md of a project",
    chatPrompt: false,
  },
  {
    id: "other",
    name: "Other provider",
    subject: "your provider",
    pasteTitle: "Add it in your provider",
    valueLabel: "Streamable HTTP MCP server URL (OAuth 2.1)",
    copyTitle: "Copy your MCP URL",
    copyLabel: "Copy URL",
    copyToast: "URL copied",
    value: (url) => url,
    pastePath: "MCP / Connectors settings, or your client's MCP config file",
    pasteSteps: [
      "Open MCP servers or Connectors in any AI client that supports remote Streamable HTTP MCP with OAuth.",
      "Add a new remote server named orbit-atlas and paste the URL.",
      "If your client uses a JSON config file, add a \"orbit-atlas\" entry pointing its \"url\" field to this URL, then reload.",
    ],
    signIn: "Your provider opens the Orbit Atlas sign-in page via OAuth. Sign in with your email link or passkey, then approve access.",
    permissions: "Allow Orbit Atlas's read and save tools without repeated confirmations so memory works across chats.",
    instructionsWhere: "your provider's custom instructions, system prompt, or rules file",
    chatPrompt: true,
  },
];

export function connectToolName(id: ConnectTool): string {
  const guide = CONNECT_GUIDES.find((g) => g.id === id);
  return guide?.subject ?? guide?.name ?? "your chat";
}
