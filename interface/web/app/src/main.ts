// The page's entry: it reads its settings, makes the ports, and starts the
// shell on #app. In this milestone a signed-in person sees one line and a
// button to sign out; the next milestone puts a screen there.
import type { Session } from "./ports";
import "./page.css";
import { startShell, type ShellPlace } from "./shell";
import { httpIdentity } from "./http/identity";
import { browserPasskey } from "./http/passkey";
import { systemClock } from "./http/clock";
import { httpViews } from "./http/views";
import { plain } from "./draw/plain/plain";

/** What GET /_interface/settings.json answers: where the sign-in node and the API are. */
interface Settings {
  identity: string;
  api: string;
}

/** The settings, or the page's own address for each when they cannot be read. */
async function settings(): Promise<Settings> {
  try {
    const response = await fetch("/_interface/settings.json");
    if (!response.ok) throw new Error(`status ${response.status}`);
    const read = (await response.json()) as Partial<Settings>;
    return {
      identity: typeof read.identity === "string" ? read.identity : "",
      api: typeof read.api === "string" ? read.api : "",
    };
  } catch (e) {
    reportError(e);
    return { identity: "", api: "" };
  }
}

const host = document.getElementById("app");
if (!host) throw new Error("the page has no #app");

/** The browser's address, changed without loading. */
const place: ShellPlace = {
  get pathname() {
    return window.location.pathname;
  },
  get hash() {
    return window.location.hash;
  },
  replace(path) {
    history.replaceState(null, "", path);
  },
};

/** Signed in: a line and a button that signs out. */
function signedIn(_session: Session, signOut: () => Promise<void>): void {
  const main = document.createElement("main");
  main.className = "app-signed-in";
  const line = document.createElement("p");
  line.textContent = "Signed in.";
  const button = document.createElement("button");
  button.type = "button";
  button.textContent = "Sign out";
  button.addEventListener("click", () => {
    button.disabled = true;
    void signOut();
  });
  main.append(line, button);
  host!.replaceChildren(main);
  button.focus();
}

const { identity } = await settings();
startShell(
  host,
  place,
  { identity: httpIdentity(identity), passkey: browserPasskey(), clock: systemClock, views: httpViews(""), way: plain },
  { signedIn },
);
