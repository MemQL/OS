// A session on return, and its end.
import type { IdentityPort, Session } from "../ports";

/** The session the sign-in node continues, or null when there is none to continue. */
export async function resume(identity: IdentityPort): Promise<Session | null> {
  const answer = await identity.refresh();
  return answer.ok ? answer.value : null;
}

/**
 * Signs out. A failure is ignored: the person asked to leave, and the end of
 * the cookie is the sign-in node's to keep.
 */
export async function signOut(identity: IdentityPort): Promise<void> {
  await identity.logout();
}
