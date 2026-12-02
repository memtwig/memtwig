// Minimal WebAuthn helpers for go-webauthn JSON (base64url binary fields).

function b64urlToBuf(s: string): ArrayBuffer {
  const pad = "=".repeat((4 - (s.length % 4)) % 4);
  const b64 = (s + pad).replace(/-/g, "+").replace(/_/g, "/");
  const bin = atob(b64);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out.buffer;
}

function bufToB64url(buf: ArrayBuffer | null | undefined): string {
  if (!buf) return "";
  const bytes = new Uint8Array(buf);
  let bin = "";
  for (let i = 0; i < bytes.length; i++) bin += String.fromCharCode(bytes[i]);
  return btoa(bin).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

export function passkeysSupported(): boolean {
  return typeof window !== "undefined" && "PublicKeyCredential" in window && !!navigator.credentials?.get;
}

type RequestOptionsJSON = {
  challenge: string;
  timeout?: number;
  rpId?: string;
  allowCredentials?: Array<{ type: "public-key"; id: string; transports?: AuthenticatorTransport[] }>;
  userVerification?: UserVerificationRequirement;
  extensions?: AuthenticationExtensionsClientInputs;
};

/** Runs navigator.credentials.get with server options and returns the assertion as JSON text. */
export async function getAssertion(options: unknown): Promise<string> {
  const wrapper = options as { publicKey?: RequestOptionsJSON; mediation?: CredentialMediationRequirement };
  const pk = wrapper.publicKey ?? (options as RequestOptionsJSON);
  const publicKey: PublicKeyCredentialRequestOptions = {
    challenge: b64urlToBuf(pk.challenge),
    timeout: pk.timeout,
    rpId: pk.rpId,
    userVerification: pk.userVerification,
    extensions: pk.extensions,
    allowCredentials: pk.allowCredentials?.map((c) => ({
      type: c.type,
      id: b64urlToBuf(c.id),
      transports: c.transports,
    })),
  };
  const cred = (await navigator.credentials.get({ publicKey })) as PublicKeyCredential | null;
  if (!cred) throw new DOMException("No credential", "NotAllowedError");
  const resp = cred.response as AuthenticatorAssertionResponse;
  return JSON.stringify({
    id: cred.id,
    rawId: bufToB64url(cred.rawId),
    type: cred.type,
    authenticatorAttachment: cred.authenticatorAttachment ?? undefined,
    clientExtensionResults: cred.getClientExtensionResults(),
    response: {
      clientDataJSON: bufToB64url(resp.clientDataJSON),
      authenticatorData: bufToB64url(resp.authenticatorData),
      signature: bufToB64url(resp.signature),
      userHandle: resp.userHandle ? bufToB64url(resp.userHandle) : undefined,
    },
  });
}

type CreationOptionsJSON = {
  rp: PublicKeyCredentialRpEntity;
  user: { id: string; name: string; displayName: string };
  challenge: string;
  pubKeyCredParams: PublicKeyCredentialParameters[];
  timeout?: number;
  excludeCredentials?: Array<{ type: "public-key"; id: string; transports?: AuthenticatorTransport[] }>;
  authenticatorSelection?: AuthenticatorSelectionCriteria;
  attestation?: AttestationConveyancePreference;
  extensions?: AuthenticationExtensionsClientInputs;
};

/** Runs navigator.credentials.create with server options and returns the attestation as JSON text. */
export async function createCredential(options: unknown): Promise<string> {
  const wrapper = options as { publicKey?: CreationOptionsJSON };
  const pk = wrapper.publicKey ?? (options as CreationOptionsJSON);
  const publicKey: PublicKeyCredentialCreationOptions = {
    rp: pk.rp,
    user: { id: b64urlToBuf(pk.user.id), name: pk.user.name, displayName: pk.user.displayName },
    challenge: b64urlToBuf(pk.challenge),
    pubKeyCredParams: pk.pubKeyCredParams,
    timeout: pk.timeout,
    excludeCredentials: pk.excludeCredentials?.map((c) => ({ type: c.type, id: b64urlToBuf(c.id), transports: c.transports })),
    authenticatorSelection: pk.authenticatorSelection,
    attestation: pk.attestation,
    extensions: pk.extensions,
  };
  const cred = (await navigator.credentials.create({ publicKey })) as PublicKeyCredential | null;
  if (!cred) throw new DOMException("No credential", "NotAllowedError");
  const resp = cred.response as AuthenticatorAttestationResponse;
  return JSON.stringify({
    id: cred.id,
    rawId: bufToB64url(cred.rawId),
    type: cred.type,
    authenticatorAttachment: cred.authenticatorAttachment ?? undefined,
    clientExtensionResults: cred.getClientExtensionResults(),
    response: {
      clientDataJSON: bufToB64url(resp.clientDataJSON),
      attestationObject: bufToB64url(resp.attestationObject),
      transports: typeof resp.getTransports === "function" ? resp.getTransports() : undefined,
    },
  });
}
