// From a failed call to the notice a screen shows. A code not named here is
// the server's notice.
import type { ApiOutcome, Failure } from "../ports";

const SIGN_IN: Record<string, "rejected" | "expired" | "busy"> = {
  rate_limited: "busy",
  assertion_rejected: "rejected",
  user_verification_required: "rejected",
  sign_count_regression: "rejected",
  challenge_expired: "expired",
  challenge_not_found: "expired",
};

/** The notice of sign-in's problem step for the failure. */
export function signInNotice(f: Failure): "rejected" | "expired" | "busy" | "unreachable" | "server" {
  if (f.kind === "unreachable") return "unreachable";
  return Object.hasOwn(SIGN_IN, f.code) ? SIGN_IN[f.code]! : "server";
}

const ADD_PASSKEY: Record<string, { step: "problem" | "refused"; id: string }> = {
  enrolment_expired: { step: "refused", id: "link-expired" },
  enrolment_already_used: { step: "refused", id: "link-used" },
  enrolment_revoked: { step: "refused", id: "link-invalid" },
  enrolment_invalid: { step: "refused", id: "link-invalid" },
  unauthenticated: { step: "refused", id: "link-invalid" },
  duplicate_credential: { step: "problem", id: "duplicate" },
  attestation_rejected: { step: "problem", id: "rejected" },
  user_verification_required: { step: "problem", id: "rejected" },
  challenge_user_mismatch: { step: "problem", id: "rejected" },
  challenge_expired: { step: "problem", id: "expired" },
  challenge_not_found: { step: "problem", id: "expired" },
  rate_limited: { step: "problem", id: "busy" },
};

/**
 * The step and notice of adding a passkey for the failure: refused when the
 * link can never be used again, problem when trying again may help.
 */
export function addPasskeyNotice(f: Failure): { step: "problem" | "refused"; id: string } {
  if (f.kind === "unreachable") return { step: "problem", id: "unreachable" };
  return Object.hasOwn(ADD_PASSKEY, f.code) ? { ...ADD_PASSKEY[f.code]! } : { step: "problem", id: "server" };
}

/**
 * The notice of a signed-in screen's problem step for an API outcome that
 * holds no rows: unreachable, or the server's notice with the operation's
 * own reference when it gave one.
 */
export function apiNotice(o: Exclude<ApiOutcome, { kind: "rows" | "signedOut" }>, id = "server"): { id: string; reference?: string } {
  if (o.kind === "unreachable") return { id: "unreachable" };
  return o.reference ? { id, reference: o.reference } : { id };
}
