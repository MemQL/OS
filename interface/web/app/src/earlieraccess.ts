// What a person is told once, after the sign-in that first showed that their
// email address is theirs: every passkey, sign-in and connection from before
// has ended. Approving and connecting an assistant need a passkey, so they are
// offered a new one before they go on.
// The sign-in node names the time of it at every refresh of that session, so
// the browser keeps the time that the person has read of: a reload or another
// tab does not tell them again, as if it had happened twice.
import type { Clock, Session } from "./ports";
import { callEnd, makeFlow, type Flow } from "./flow/flow";

/** The steps of os/home it needs: Loading, and what the person is told. */
export const TOLD_STEPS: readonly string[] = ["loading", "access-ended"];

/** Where the browser keeps the time, in localStorage: that alone, and nothing of who it was. */
export const TOLD_KEY = "memql.interface.access-ended";

/** What the browser keeps of it. Both may throw when the browser lets nothing be kept. */
export interface ToldKeep {
  /** The time the person last read of, or null. */
  read(): string | null;
  write(at: string): void;
}

/** What this browser keeps. */
export function browserTold(): ToldKeep {
  return {
    read: () => window.localStorage.getItem(TOLD_KEY),
    write: (at) => window.localStorage.setItem(TOLD_KEY, at),
  };
}

/** The time the session's person has yet to be told of; undefined when there is none. */
export function yetToTell(session: Session, keep?: ToldKeep): string | undefined {
  const at = session.earlierAccessEndedAt;
  try {
    return at === keep?.read() ? undefined : at;
  } catch {
    return at; // told once more rather than never
  }
}

/** Keeps that the person has read of the time. A browser that keeps nothing tells them again after a reload. */
export function keepTold(at: string, keep?: ToldKeep): void {
  try {
    keep?.write(at);
  } catch {
    // They go on all the same.
  }
}

/** The step that says it, until the person goes on or asks for a passkey; without addPasskey, none is offered. */
export function toldFlow(clock: Clock, goOn: () => void, addPasskey?: () => void): Flow {
  return makeFlow(clock, "access-ended", [], async (core, does) => {
    if (does === "init" && !addPasskey) core.show({ off: ["passkey"] });
    if (does === "goOn") callEnd(goOn);
    if (does === "addPasskey" && addPasskey) callEnd(addPasskey);
  }, "init");
}
