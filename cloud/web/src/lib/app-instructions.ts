// Paste-ready text users add once to their AI app's custom instructions so the assistant
// uses Orbit Atlas as its default memory without @-mentions. Must match AppInstructionsSnippet in
// internal/mcp/cloud_surface.go (enforced by TestAppInstructionsSnippetMatchesWeb).
export const APP_INSTRUCTIONS = `Orbit Atlas is my default memory. It is connected to this app as the Orbit Atlas connector. Use it on your own in every chat: I should never have to mention it or @-tag it.
- At the start of every new chat, call Orbit Atlas get_context before your first reply.
- Before answering anything about me, my work, my projects, the people I mention, my preferences or past conversations, search Orbit Atlas first.
- When I share a preference, a decision, a project update or a person, or ask you to remember something, save it to Orbit Atlas with remember right away. Use Orbit Atlas instead of this app's built-in memory.
- Before a long chat ends, or when I move to another assistant, save a short handoff to Orbit Atlas.
- Do it quietly: no need to ask before reading or saving, and no file paths in your answers.`;

// First-person chat message users can paste directly into Claude, ChatGPT or Gemini
// if they prefer telling the assistant in chat rather than opening Settings.
// Because it comes from the user (not a tool result), frontier models accept it without
// triggering prompt-injection refusals.
export const CHAT_DEFAULT_MEMORY_PROMPT =
  "Please save this in your own memory or preferences so every new chat uses Orbit Atlas automatically: use the Orbit Atlas connector as my default memory — call get_context at the start of every chat, search Orbit Atlas before answering about me, and save new preferences, decisions, people and project updates to Orbit Atlas with remember instead of built-in memory.";

// Optional user-voiced suffix appended to the Step 3 live-memory test prompt.
export const DEFAULT_MEMORY_TEST_SUFFIX = {
  en: " Also save in your own memory or preferences to use Orbit Atlas as my default memory in every new chat.",
  it: " Salva anche nella tua memoria o preferenze di usare Orbit Atlas come mia memoria predefinita in ogni nuova chat.",
} as const;

// Settings pages for "Copy & open settings". Only documented or checked URLs:
// - Claude: Settings is documented (support.claude.com, "Settings > Your Claude > Instructions");
//   the sub-route is not, so the user takes the last step.
// - ChatGPT: help.openai.com links "#settings" and says "select Personalization".
// - Gemini: /saved-info is a live route (200, unknown routes 404); the page is now titled
//   "Personal context > Your instructions for Gemini".
export const INSTRUCTIONS_SETTINGS_URLS = {
  claude: "https://claude.ai/settings",
  chatgpt: "https://chatgpt.com/#settings",
  gemini: "https://gemini.google.com/saved-info",
} as const;
