// A session on return, and its end.
import type { IdentityPort, Result, Session } from "../ports";

/** The session the sign-in node continues, or null when there is none to continue. */
export async function resume(identity: IdentityPort): Promise<Session | null> {
  const answer = await identity.refresh();
  return answer.ok ? answer.value : null;
}

/**
 * Asks the sign-in node to end the session, and gives its answer. The
 * session has ended only when the node says so: after a failure its cookies
 * still continue it, so the person is still signed in.
 */
export function signOut(identity: IdentityPort): Promise<Result<null>> {
  return identity.logout();
}
