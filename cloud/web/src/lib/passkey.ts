import { api, ApiError, errorMessage } from "@/lib/api";
import { createCredential } from "@/lib/webauthn";

export type PasskeyRegistration =
  | { ok: true }
  /** The OS prompt was dismissed: nothing went wrong. */
  | { ok: false; cancelled: true }
  | { ok: false; cancelled: false; code: string; message: string };

/** "Mac, Chrome" style label stored with the credential. */
export function deviceLabel(): string {
  const ua = navigator.userAgent;
  const os = /iPhone/.test(ua)
    ? "iPhone"
    : /iPad/.test(ua)
      ? "iPad"
      : /Android/.test(ua)
        ? "Android"
        : /Mac/.test(ua)
          ? "Mac"
          : /Windows/.test(ua)
            ? "Windows"
            : /Linux/.test(ua)
              ? "Linux"
              : "This device";
  const browser = /Edg\//.test(ua) ? "Edge" : /Firefox\//.test(ua) ? "Firefox" : /Chrome\//.test(ua) ? "Chrome" : /Safari\//.test(ua) ? "Safari" : "";
  return browser ? `${os}, ${browser}` : os;
}

/** Full WebAuthn registration round trip: begin, create the credential on the device, finish. */
export async function registerPasskey(): Promise<PasskeyRegistration> {
  try {
    const begin = await api.passkeyRegisterBegin();
    const attestation = await createCredential(begin.options);
    await api.passkeyRegisterFinish(begin.challenge_id, deviceLabel(), attestation);
    return { ok: true };
  } catch (err) {
    if (err instanceof DOMException) {
      if (err.name === "NotAllowedError" || err.name === "AbortError") return { ok: false, cancelled: true };
      return { ok: false, cancelled: false, code: "device", message: "This device couldn't create a passkey." };
    }
    return {
      ok: false,
      cancelled: false,
      code: err instanceof ApiError ? err.code : "unknown",
      message: errorMessage(err),
    };
  }
}
