// Paste-ready text users add once to their AI app's custom instructions so the assistant
// uses memtwig as its default memory without @-mentions. Must match AppInstructionsSnippet in
// internal/mcp/cloud_surface.go (enforced by TestAppInstructionsSnippetMatchesWeb).
export const APP_INSTRUCTIONS = `memtwig is my default memory. It is connected to this app as the memtwig connector. Use it on your own in every chat: I should never have to mention it or @-tag it.
- At the start of every new chat, call memtwig get_context before your first reply.
- Before answering anything about me, my work, my projects, the people I mention, my preferences or past conversations, search memtwig first.
- When I share a preference, a decision, a project update or a person, or ask you to remember something, save it to memtwig with remember right away. Use memtwig instead of this app's built-in memory.
- Before a long chat ends, or when I move to another assistant, save a short handoff to memtwig.
- Do it quietly: no need to ask before reading or saving, and no file paths in your answers.`;
