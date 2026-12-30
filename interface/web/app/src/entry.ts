// What the page does when it loads, with the window's address, its history
// and the settings read handed in, so a test can stand in for each. The code
// of an enrolment link and a sandbox's link leave the address before anything
// is read.
import { httpIdentity, type HttpIdentity } from "./http/identity";
import { sayAsHere, startShell, type ShellEnds, type ShellPlace, type Says, type ShellPorts } from "./shell";

/** What GET /_interface/settings.json answers: where the sign-in node and the API are. */
export interface Settings {
  firstOwner?: boolean;
  oneOwner?: boolean;
  /** What the built-in screens say in other words here. */
  says?: Says;
  identity: string;
  api: string;
}

/** The window's address: its path, its hash, and replace, which changes it without loading. */
export type PageAddress = ShellPlace;

/** How long the settings read may take before the page starts without it, in milliseconds. */
export const SETTINGS_TIMEOUT_MS = 5_000;

/** The paths whose hash carries what must leave the address at once: an enrolment code, a sandbox's link. */
const HELD = ["/identity/setup", "/identity/enroll", "/sandbox"];

/** The port to the sign-in node the settings name, which takes calls about the owners only where owners are invited. */
export const identityOf = (settings: Settings): HttpIdentity => httpIdentity(settings.identity, { firstOwner: !!settings.firstOwner, oneOwner: !!settings.oneOwner });

/** Each address is the page's own when the settings cannot be read. */
const FALLBACK: Settings = { identity: "", api: "" };

/** The settings in the answer, or an error saying why it holds none. */
function settingsIn(answer: unknown): Settings {
  const read = answer as Partial<Settings> | null;
  if (typeof read !== "object" || read === null || Array.isArray(read) || typeof read.identity !== "string" || typeof read.api !== "string") {
    throw new Error("the page's settings are not {\"identity\", \"api\"}");
  }
  return { ...(read.firstOwner === true ? { firstOwner: true } : {}), ...(read.oneOwner === true ? { oneOwner: true } : {}), ...(read.says ? { says: read.says } : {}), identity: read.identity, api: read.api };
}

/** The settings as read within the time, or the fallback, the error reported once. */
async function readWithin(read: (signal: AbortSignal) => Promise<unknown>, timeoutMs: number): Promise<Settings> {
  const controller = new AbortController();
  let timer: ReturnType<typeof setTimeout> | undefined;
  const late = new Promise<never>((_, reject) => {
    timer = setTimeout(() => {
      controller.abort();
      reject(new Error(`the page's settings did not come within ${timeoutMs} ms`));
    }, timeoutMs);
  });
  try {
    const reading = read(controller.signal);
    reading.catch(() => {}); // a read that fails after the time is already reported as late
    return settingsIn(await Promise.race([reading, late]));
  } catch (e) {
    reportError(e);
    return FALLBACK;
  } finally {
    clearTimeout(timer);
  }
}

/**
 * Starts the page in the host. On setup, enrolment and sandbox pages it first
 * takes the hash and replaces the address, before any wait; the hash is
 * handed on once, in memory, and then forgotten. Then it reads the settings,
 * makes the ports and the ends from them, and starts the shell.
 */
export async function startPage(
  host: HTMLElement,
  address: PageAddress,
  readSettings: (signal: AbortSignal) => Promise<unknown>,
  portsFor: (settings: Settings) => ShellPorts,
  ends: ShellEnds | ((settings: Settings) => ShellEnds),
  timeoutMs = SETTINGS_TIMEOUT_MS,
): Promise<{ stop(): void }> {
  let held: string | undefined;
  const path = address.pathname;
  if (HELD.includes(path) || address.hash.startsWith("#signin=")) {
    held = address.hash;
    address.replace(path);
  }
  const place: ShellPlace = {
    get pathname() {
      return address.pathname;
    },
    get hash() {
      if (held === undefined) return address.hash;
      const hash = held;
      held = undefined;
      return hash;
    },
    replace: (path) => address.replace(path),
  };
  const settings = await readWithin(readSettings, timeoutMs);
  sayAsHere(settings.says);
  if (path === "/identity/setup" && !settings.firstOwner && !settings.oneOwner) {
    host.textContent = "Setup unavailable. Reopen your link to try again.";
    return { stop() {} };
  }
  return startShell(host, place, portsFor(settings), typeof ends === "function" ? ends(settings) : ends);
}
