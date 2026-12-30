// A change that a passkey confirms: Identity gives a challenge for exactly
// what is asked, and takes the same request with the passkey's answer.
import type { PasskeyPort, Result } from "../ports";

/** What Identity answers while it waits for a passkey. create says that it is a new one. */
export interface Challenged {
  create?: boolean;
  challenge?: string;
  options?: { publicKey?: unknown };
}

/**
 * Makes the request with a passkey's confirmation: Identity's answer, or the
 * notice of the form for what ended it on this device, where nothing changed.
 */
export async function confirm<T extends Challenged>(
  call: (body: Record<string, unknown>) => Promise<Result<T>>,
  passkey: PasskeyPort,
  request: Record<string, unknown>,
  signal: AbortSignal,
  /** Whether an answer without a challenge says that nothing is left to confirm. */
  settled?: (answer: T) => boolean,
): Promise<Result<T> | "retry" | "unsupported"> {
  if (!passkey.supported()) return "unsupported";
  const asked = await call(request);
  if (!asked.ok) return asked;
  const { challenge, create, options } = asked.value;
  if (!challenge && settled?.(asked.value)) return asked;
  if (!challenge || !options?.publicKey) throw new Error("ownership: no challenge to confirm");
  const made = create ? await passkey.create(options.publicKey, signal) : await passkey.get(options.publicKey, signal);
  if (made.kind === "unsupported") return "unsupported";
  if (made.kind !== "credential" || signal.aborted) return "retry";
  return call({ ...request, challenge, credential: made.credential });
}
