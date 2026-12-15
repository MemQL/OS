// The browser's passkeys. The options come from the sign-in node as JSON; the
// browser parses them, shows its prompt, and its answer goes back as JSON.
// Every error the browser gives becomes an outcome: get and create never throw.
import type { PasskeyOutcome, PasskeyPort } from "../ports";

/** What the port needs of a browser, so a test can stand in for it. */
export interface PasskeyBrowser {
  parseRequest?: (json: unknown) => unknown;
  parseCreation?: (json: unknown) => unknown;
  get(options: { publicKey: unknown; signal: AbortSignal }): Promise<{ toJSON(): unknown } | null>;
  create(options: { publicKey: unknown; signal: AbortSignal }): Promise<{ toJSON(): unknown } | null>;
}

/** The browser refused the related-origin request: not a cancel by the person. */
export function relatedOriginRefused(error: unknown): boolean {
  if (!(error instanceof DOMException)) return false;
  return error.name === "SecurityError" || /\bRP ID\b|relying party/i.test(error.message);
}

/** The parse functions of this browser, where it has them. */
interface ParsingCredential {
  parseRequestOptionsFromJSON?: (json: unknown) => unknown;
  parseCreationOptionsFromJSON?: (json: unknown) => unknown;
}

/** This browser's own passkeys. */
function thisBrowser(): PasskeyBrowser {
  const credential = (globalThis as { PublicKeyCredential?: ParsingCredential }).PublicKeyCredential;
  const ask = (call: "get" | "create") => (options: { publicKey: unknown; signal: AbortSignal }) =>
    navigator.credentials[call](options as CredentialCreationOptions & CredentialRequestOptions) as Promise<{
      toJSON(): unknown;
    } | null>;
  return {
    parseRequest: credential?.parseRequestOptionsFromJSON?.bind(credential),
    parseCreation: credential?.parseCreationOptionsFromJSON?.bind(credential),
    get: ask("get"),
    create: ask("create"),
  };
}

/** The outcome of an error the browser gave from get or create. */
function outcome(error: unknown, call: "get" | "create"): PasskeyOutcome {
  if (relatedOriginRefused(error)) return { kind: "unsupported" };
  const name = typeof error === "object" && error !== null ? (error as { name?: unknown }).name : undefined;
  switch (name) {
    case "NotAllowedError":
    case "AbortError":
      return { kind: "cancelled" };
    case "NotSupportedError":
    case "ConstraintError":
      return { kind: "unsupported" };
    case "InvalidStateError":
      return call === "create" ? { kind: "duplicate" } : { kind: "failed" };
    default:
      return { kind: "failed" };
  }
}

export function browserPasskey(browser: PasskeyBrowser = thisBrowser()): PasskeyPort {
  async function prompt(call: "get" | "create", json: unknown, signal: AbortSignal): Promise<PasskeyOutcome> {
    const parse = call === "get" ? browser.parseRequest : browser.parseCreation;
    if (!parse) return { kind: "unsupported" };
    try {
      const credential = await browser[call]({ publicKey: parse(json), signal });
      if (!credential) return { kind: "cancelled" };
      return { kind: "credential", credential: credential.toJSON() };
    } catch (error) {
      return outcome(error, call);
    }
  }
  return {
    supported: () => typeof browser.parseRequest === "function" && typeof browser.parseCreation === "function",
    get: (publicKey, signal) => prompt("get", publicKey, signal),
    create: (publicKey, signal) => prompt("create", publicKey, signal),
  };
}
