// Typed client for the Memtwig Cloud panel API (contract: OpenBot/Shared/memtwig/cloud-panel-api-contract.md).
// Same-origin only: the session cookie travels automatically and the browser sets Origin on mutations.

export type User = {
  id: string;
  email: string;
  display_name?: string;
  email_verified_at?: string | null;
  created_at?: string;
};

export type Tenant = {
  id: string;
  slug: string;
  plan: string;
  status: string;
  trial_started_at?: string | null;
  trial_ends_at?: string | null;
  storage_bytes?: number;
};

export type Me = {
  user: User;
  tenant: Tenant;
  passkeys_count: number;
  /** Session is fresh enough to register a passkey (signed in within the last 15 minutes). */
  passkey_can_register?: boolean;
  /** No passkey yet and the session is fresh enough to add one. */
  passkey_prompt_eligible?: boolean;
  mcp_url: string;
  is_read_only: boolean;
  subscription: {
    plan: string;
    status: string;
    current_period_end: string | null;
    has_customer: boolean;
  };
  storage: { used_bytes: number; max_bytes: number };
  billing_stub: boolean;
  stub_mode: boolean;
  active_stubs: string[];
};

export type NoteSummary = {
  path: string;
  title: string;
  status: string;
  updated: string;
  folder: string;
  size_bytes: number;
  excerpt: string;
  /** False for notes under `private/`; missing on older servers. */
  in_ai_context?: boolean;
};

export type Note = {
  path: string;
  title: string;
  content: string;
  status: string;
  updated: string;
  size_bytes: number;
  /** False for notes under `private/`; missing on older servers. */
  in_ai_context?: boolean;
};

export type SearchResult = {
  vault: string;
  path: string;
  title: string;
  status: string;
  updated: string;
  score: number;
  snippet: string;
};

export type SearchResponse = { query: string; results: SearchResult[]; warning?: string };

export type GraphNode = {
  id: string;
  kind: "note";
  label: string;
  path: string;
  folder: string;
  status: string;
  size_bytes: number;
  in_ai_context?: boolean;
};

export type GraphEdge = { source: string; target: string; kind: "link" | "decision" };

export type Graph = { nodes: GraphNode[]; edges: GraphEdge[] };

/** One block of the episodic timeline (or of a zoom result). */
export type EpisodeSpan = {
  start: number;
  end: number;
  text?: string;
  summary?: string;
  date?: string;
  pending?: boolean;
  mode?: string;
  forgotten?: boolean;
};

/** A dyadic block awaiting compression: `raw` from its episodes, `merge` from its two child summaries. */
export type EpisodePendingBlock = {
  start: number;
  end: number;
  mode: string;
  inputs: string[] | null;
  ready: boolean;
};

export type EpisodeNode = {
  start: number;
  end: number;
  summary: string;
  updated_at: string;
  mode?: string;
};

export type EpisodesTimeline = {
  scope: string;
  scopes: string[] | null;
  total: number;
  budget: number;
  spans: EpisodeSpan[] | null;
  pending_count: number;
  next_pending?: EpisodePendingBlock | null;
};

export type EpisodesZoom = { scope: string; start: number; end: number; spans: EpisodeSpan[] | null };

export type EpisodeAddResult = {
  scope: string;
  episode?: { idx: number; date: string; text: string; created_at: string };
  total: number;
  pending?: EpisodePendingBlock | null;
  pending_compression?: EpisodePendingBlock | null;
  next_pending?: EpisodePendingBlock | null;
};

export type EpisodeCompressResult = {
  scope: string;
  node: EpisodeNode;
  next_pending?: EpisodePendingBlock | null;
  pending_compression?: EpisodePendingBlock | null;
};

export type EpisodeForgetResult = {
  scope: string;
  start: number;
  end: number;
  invalidated: EpisodeNode[] | null;
  next_pending?: EpisodePendingBlock | null;
};

export type ImportStatus = "queued" | "running" | "ready_preview" | "completed" | "failed";

export type ImportJob = {
  id: string;
  tenant_id?: string;
  job_id?: string;
  source_kind: string;
  filename: string;
  status: ImportStatus | string;
  files_total: number;
  notes_imported: number;
  notes_skipped: number;
  bytes_written: number;
  warnings: string[] | null;
  error_message?: string;
  created_at: string;
  finished_at?: string | null;
};

export type ImportAccepted = { import_id: string; status: "queued"; source_kind: string };

export function isImportActive(job: Pick<ImportJob, "status">): boolean {
  return job.status === "queued" || job.status === "running" || job.status === "ready_preview";
}

/** Profile and projects are already committed; background distillation is still running. */
export function isImportPreviewReady(job: Pick<ImportJob, "status">): boolean {
  return job.status === "ready_preview";
}

export type PasteSource = "chatgpt" | "claude" | "gemini" | "manual";

export type BootstrapPrompt = {
  prompt: string;
  lang: "en" | "it" | string;
  max_bytes: number;
  sources: PasteSource[];
};

export type BootstrapNote = { name: string; path: string };

export type BootstrapPasteResult = {
  notes_created: number;
  notes_updated: number;
  profile_updated: boolean;
  profile_locked?: boolean;
  preferences: number;
  projects: BootstrapNote[];
  files: string[];
  mode: "structured" | "llm" | "raw" | string;
  redactions: number;
  commit?: string;
  magic_prompt: string;
  top_project?: string;
  connected: boolean;
};

export type MagicPrompt = {
  prompt: string;
  lang: string;
  top_project?: string;
  top_project_path?: string;
  has_profile: boolean;
  connected: boolean;
  projects: BootstrapNote[];
};

export type HistoryKind = "curator" | "remember" | "import-distill" | "bootstrap" | string;

export type HistoryEntry = {
  sha: string;
  short: string;
  kind: HistoryKind;
  subject: string;
  date: string;
  reverted: boolean;
};

export type CuratorRun = {
  id: string;
  status: "running" | "completed" | "failed" | "reverted" | string;
  started_at: string;
  finished_at?: string | null;
  commit_sha?: string;
  reverted_by_sha?: string;
  notes_touched: number;
  proposals_opened: number;
  summary_md?: string;
  error_message?: string;
  created_at: string;
  /** Vault files the run's commit changed. */
  files_touched?: string[];
};

export type CuratorActiveJob = { status: "queued" | "running"; created_at: string };

export type CuratorRunsResponse = { runs: CuratorRun[]; active_job?: CuratorActiveJob | null };

export type Passkey = {
  id: string;
  label: string;
  created_at: string;
  last_used_at?: string | null;
  backup_eligible?: boolean;
};

export type BillingPlan = "personal" | "personal_annual";

export class ApiError extends Error {
  status: number;
  code: string;
  constructor(status: number, code: string) {
    super(code);
    this.status = status;
    this.code = code;
  }
}

type Listener = () => void;
const unauthorizedListeners = new Set<Listener>();

/** Fired when any call returns 401, so the app can drop back to the sign-in screen. */
export function onUnauthorized(fn: Listener) {
  unauthorizedListeners.add(fn);
  return () => {
    unauthorizedListeners.delete(fn);
  };
}

async function request<T>(
  method: "GET" | "POST" | "PUT" | "DELETE",
  url: string,
  body?: unknown,
  opts: { quiet401?: boolean; headers?: Record<string, string>; rawBody?: string } = {},
): Promise<T> {
  const headers: Record<string, string> = { Accept: "application/json", ...opts.headers };
  let payload: string | undefined;
  if (opts.rawBody !== undefined) {
    payload = opts.rawBody;
    headers["Content-Type"] = "application/json";
  } else if (body instanceof FormData) {
    payload = body as unknown as string; // browser sets multipart boundary itself
  } else if (body !== undefined) {
    payload = JSON.stringify(body);
    headers["Content-Type"] = "application/json";
  }
  let res: Response;
  try {
    res = await fetch(url, { method, headers, body: payload, credentials: "same-origin" });
  } catch {
    throw new ApiError(0, "network_error");
  }
  if (res.status === 401 && !opts.quiet401) {
    unauthorizedListeners.forEach((fn) => fn());
  }
  const text = await res.text();
  let data: unknown = null;
  if (text) {
    try {
      data = JSON.parse(text);
    } catch {
      data = null;
    }
  }
  if (!res.ok) {
    const code =
      data && typeof data === "object" && "error" in data && typeof (data as { error: unknown }).error === "string"
        ? (data as { error: string }).error
        : `http_${res.status}`;
    throw new ApiError(res.status, code);
  }
  return data as T;
}

export const api = {
  me: () => request<Me>("GET", "/api/v1/auth/me", undefined, { quiet401: true }),
  logout: () => request<{ status: string }>("POST", "/api/v1/auth/logout"),
  authConfig: () =>
    request<{ signup_mode: "open" | "invite_only"; passkeys_enabled: boolean }>("GET", "/api/v1/auth/config", undefined, {
      quiet401: true,
    }),
  requestMagicLink: (email: string, inviteCode?: string) =>
    request<{ status: string }>(
      "POST",
      "/api/v1/auth/magic-link/request",
      { email, purpose: "login", redirect: "/", ...(inviteCode ? { invite_code: inviteCode } : {}) },
      { quiet401: true },
    ),
  passkeyLoginBegin: (email?: string) =>
    request<{ challenge_id: string; options: unknown }>(
      "POST",
      "/api/v1/auth/passkey/login/begin",
      email ? { email } : {},
      { quiet401: true },
    ),
  // The server reads the challenge id from this header and the raw assertion JSON from the body.
  passkeyLoginFinish: (challengeId: string, credentialJSON: string) =>
    request<{ user: User; tenant: Tenant }>("POST", "/api/v1/auth/passkey/login/finish", undefined, {
      quiet401: true,
      headers: { "X-WebAuthn-Challenge-Id": challengeId },
      rawBody: credentialJSON,
    }),

  notes: () => request<{ notes: NoteSummary[]; folders?: string[] | null }>("GET", "/api/v1/notes"),
  note: (path: string) => request<Note>("GET", `/api/v1/note?path=${encodeURIComponent(path)}`),
  saveNote: (path: string, content: string) => request<Note>("PUT", "/api/v1/note", { path, content }),
  moveNote: (from: string, to: string) =>
    request<{ from: string; path: string; moved: Record<string, string>; links_updated: number }>(
      "POST",
      "/api/v1/note/move",
      { from, to },
    ),
  createFolder: (path: string) => request<{ status: string; path: string }>("POST", "/api/v1/folder", { path }),
  deleteFolder: (path: string) =>
    request<{ status: string; path: string; notes: number }>("DELETE", `/api/v1/folder?path=${encodeURIComponent(path)}`),
  deleteNote: (path: string) =>
    request<{ status: string; path: string }>("DELETE", `/api/v1/note?path=${encodeURIComponent(path)}`),
  search: (q: string, n = 20) =>
    request<SearchResponse>("GET", `/api/v1/search?q=${encodeURIComponent(q)}&n=${n}`),
  graph: () => request<Graph>("GET", "/api/v1/graph"),

  episodes: (scope: string, budget: number) =>
    request<EpisodesTimeline>("GET", `/api/v1/episodes?scope=${encodeURIComponent(scope)}&budget=${budget}`),
  episodeAdd: (body: { scope: string; text: string; date?: string }) =>
    request<EpisodeAddResult>("POST", "/api/v1/episodes", body),
  episodeZoom: (scope: string, start: number, end: number) =>
    request<EpisodesZoom>(
      "GET",
      `/api/v1/episodes/zoom?scope=${encodeURIComponent(scope)}&start=${start}&end=${end}`,
    ),
  episodeCompress: (body: { scope: string; start: number; end: number; summary: string }) =>
    request<EpisodeCompressResult>("POST", "/api/v1/episodes/compress", body),
  episodeForget: (body: { scope: string; start: number; end: number }) =>
    request<EpisodeForgetResult>("POST", "/api/v1/episodes/forget", body),

  uploadImport: (file: File, opts: { target?: "imported" | "root" } = {}) => {
    const form = new FormData();
    if (opts.target) form.append("target", opts.target); // text fields before the file part
    form.append("file", file, file.name);
    return request<ImportAccepted>("POST", "/api/v1/imports", form);
  },
  getImport: async (id: string): Promise<ImportJob> => {
    const res = await request<ImportJob | { import: ImportJob }>("GET", `/api/v1/imports/${encodeURIComponent(id)}`);
    return res && typeof res === "object" && "import" in res ? res.import : (res as ImportJob);
  },
  listImports: () => request<{ imports: ImportJob[] | null }>("GET", "/api/v1/imports"),
  curatorRuns: (limit = 20) => request<CuratorRunsResponse>("GET", `/api/v1/curator/runs?limit=${limit}`),
  curatorRun: () => request<{ status: "queued" | "already_queued" }>("POST", "/api/v1/curator/run"),
  curatorRevert: () =>
    request<{ status: string; run_id: string; reverted_by_sha: string }>("POST", "/api/v1/curator/revert"),

  bootstrapPrompt: (lang?: "en" | "it") =>
    request<BootstrapPrompt>("GET", `/api/v1/onboarding/bootstrap-prompt${lang ? `?lang=${lang}` : ""}`),
  bootstrapPaste: (text: string, source: PasteSource = "manual") =>
    request<BootstrapPasteResult>("POST", "/api/v1/bootstrap/paste", { text, source }),
  magicPrompt: () => request<MagicPrompt>("GET", "/api/v1/onboarding/magic-prompt"),
  history: (limit = 30) => request<{ commits: HistoryEntry[] | null }>("GET", `/api/v1/history?limit=${limit}`),
  undo: (sha: string) =>
    request<{ status: string; reverted: string; subject: string; revert_commit: string }>(
      "POST",
      `/api/v1/undo/${encodeURIComponent(sha)}`,
    ),

  checkout: (plan: BillingPlan) =>
    request<{ session_id: string; url: string }>("POST", "/api/v1/billing/checkout", {
      plan,
      annual: plan === "personal_annual",
    }),
  portal: () => request<{ session_id: string; url: string }>("POST", "/api/v1/billing/portal"),

  passkeys: () => request<{ passkeys: Passkey[] | null }>("GET", "/api/v1/auth/passkeys"),
  passkeyRegisterBegin: () =>
    request<{ challenge_id: string; options: unknown }>("POST", "/api/v1/auth/passkey/register/begin"),
  // Same wire format as login/finish: challenge id and label in headers, raw attestation JSON as body.
  passkeyRegisterFinish: (challengeId: string, label: string, credentialJSON: string) =>
    request<{ credential: { id: string; label: string; created_at: string } }>(
      "POST",
      "/api/v1/auth/passkey/register/finish",
      undefined,
      {
        headers: { "X-WebAuthn-Challenge-Id": challengeId, "X-WebAuthn-Label": label },
        rawBody: credentialJSON,
      },
    ),
  deletePasskey: (id: string) => request<{ deleted: string }>("DELETE", `/api/v1/auth/passkeys/${encodeURIComponent(id)}`),
  revokeAll: () => request<{ status: string }>("POST", "/api/v1/auth/revoke-all"),
};

/** Human copy for API error codes. Dry and short, no raw provider text. */
export function errorMessage(err: unknown): string {
  const code = err instanceof ApiError ? err.code : "unknown";
  switch (code) {
    case "network_error":
      return "Can't reach Memtwig Cloud. Check your connection and try again.";
    case "invalid_email":
      return "Enter a valid email address.";
    case "rate_limited":
    case "rate_limit_exceeded":
      return "Too many requests. Wait a minute and try again.";
    case "unsupported_format":
      return "Unsupported file. Upload a .zip, .json (conversations.json) or .md file.";
    case "upload_too_large":
      return "That file is too large to import.";
    case "quota_exceeded":
      return "Importing this would exceed your storage quota.";
    case "empty_upload":
    case "invalid_upload":
      return "We couldn't read that file. Try another one.";
    case "import_unavailable":
      return "Import is temporarily unavailable. Try again shortly.";
    case "mail_delivery_failed":
      return "We couldn't send the email. Try again in a moment.";
    case "invite_required":
      return "Memtwig Cloud is invite-only right now. Enter your beta invite code to create an account.";
    case "invalid_invite":
      return "That invite code isn't valid or has already been used.";
    case "beta_capacity_reached":
      return "The closed beta is full right now.";
    case "origin_not_allowed":
      return "Request blocked. Reload the page and try again.";
    case "write_permission_required":
      return "Your workspace is read-only. Notes can be read and exported, not changed.";
    case "quota_exceeded":
      return "Storage is full. Delete notes or upgrade to save this change.";
    case "invalid_path":
      return "That note path isn't valid. Use letters, numbers, dashes and folders, ending in .md.";
    case "not_found":
      return "This note no longer exists.";
    case "invalid_credentials":
      return "No passkey found for this account. Use an email link instead.";
    case "invalid_or_expired_challenge":
      return "The passkey request expired. Try again.";
    case "tenant_suspended":
      return "This workspace is suspended.";
    case "query_required":
      return "Type something to search.";
    case "curator_unavailable":
      return "The curator is unavailable right now. Try again later.";
    case "no_curator_commit":
      return "There is no curator run left to undo.";
    case "revert_conflict":
      return "This change can't be undone automatically because later edits touch the same notes.";
    case "already_reverted":
      return "This change was already undone.";
    case "commit_not_reversible":
      return "Only Memtwig changes (curator, remember, imports, bootstrap) can be undone here.";
    case "commit_not_found":
      return "That change no longer exists in your history.";
    case "paste_too_large":
      return "That's more than 64 KB. Trim the answer and try again.";
    case "paste_too_short":
      return "Paste the full answer from your assistant first.";
    case "subscription_already_active":
      return "You already have an active subscription. Use Manage billing to change it.";
    case "billing_not_configured":
      return "Billing isn't available yet. Try again later.";
    case "no_stripe_customer":
      return "No billing account yet. Subscribe first.";
    case "reauth_required":
      return "Adding a passkey needs a sign-in from the last 15 minutes. Sign out, sign in again, then retry.";
    case "credential_already_registered":
      return "This passkey is already registered.";
    case "email_verification_required":
      return "Confirm your email before adding a passkey.";
    case "passkey_not_found":
      return "This passkey no longer exists.";
    default:
      return "Something went wrong. Try again.";
  }
}
