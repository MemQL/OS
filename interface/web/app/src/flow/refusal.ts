// From a failed call to the notice a screen shows. A code not named here is
// the server's notice.
import type { ApiOutcome, Failure } from "../ports";

type SignInNotice = "rejected" | "expired" | "busy" | "account-not-active" | "person-removed" | "unreachable" | "server";
const SIGN_IN: Record<string, SignInNotice> = {
  rate_limited: "busy",
  assertion_rejected: "rejected",
  user_verification_required: "rejected",
  sign_count_regression: "rejected",
  challenge_expired: "expired",
  challenge_not_found: "expired",
  account_not_active: "account-not-active",
  person_removed: "person-removed",
};

/** The notice of sign-in's problem step for the failure. */
export function signInNotice(f: Failure): SignInNotice {
  if (f.kind === "unreachable") return "unreachable";
  return Object.hasOwn(SIGN_IN, f.code) ? SIGN_IN[f.code]! : "server";
}

const ADD_PASSKEY: Record<string, { step: "start" | "problem" | "refused"; id: string }> = {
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
  account_not_active: { step: "problem", id: "account-not-active" },
  account_check_unavailable: { step: "problem", id: "account-check-unavailable" },
  // Whoever is signed in and has a passkey adds another one right after a sign-in.
  fresh_sign_in_required: { step: "start", id: "fresh-sign-in" },
};

/**
 * The step and notice of adding a passkey for the failure: refused when the
 * link can never be used again, problem when trying again may help, and start
 * when the person signs in again first.
 */
export function addPasskeyNotice(f: Failure): { step: "start" | "problem" | "refused"; id: string } {
  if (f.kind === "unreachable") return { step: "problem", id: "unreachable" };
  return Object.hasOwn(ADD_PASSKEY, f.code) ? { ...ADD_PASSKEY[f.code]! } : { step: "problem", id: "server" };
}

const ADDRESS: Record<string, "account-suspended" | "address-in-use" | "address-not-shown"> = {
  account_suspended: "account-suspended",
  address_in_use: "address-in-use",
  address_not_shown: "address-not-shown",
};

/**
 * Why the address of an invitation cannot take the owner's role, as the
 * notice of the screen that sends or accepts it; undefined for a failure that
 * is not about the address.
 */
export function addressNotice(f: Failure): (typeof ADDRESS)[string] | undefined {
  return f.kind === "refused" && Object.hasOwn(ADDRESS, f.code) ? ADDRESS[f.code] : undefined;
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
