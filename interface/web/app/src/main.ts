// The page's entry: it starts the page on #app with the window's address and
// history, the settings read from /_interface/settings.json, and the ports
// made from them. In this milestone a signed-in person sees one line and a
// button to sign out; the next milestone puts a screen there.
import "./page.css";
import type { Session } from "./ports";
import { startPage, type PageAddress } from "./entry";
import { httpIdentity } from "./http/identity";
import { browserPasskey } from "./http/passkey";
import { systemClock } from "./http/clock";
import { httpViews } from "./http/views";
import { plain } from "./draw/plain/plain";

const host = document.getElementById("app");
if (!host) throw new Error("the page has no #app");

/** The browser's address, changed without loading. */
const address: PageAddress = {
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

/** The settings' JSON, or a throw when the answer is not ok. */
async function readSettings(signal: AbortSignal): Promise<unknown> {
  const response = await fetch("/_interface/settings.json", { signal });
  if (!response.ok) throw new Error(`the page's settings: status ${response.status}`);
  return response.json();
}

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

void startPage(
  host,
  address,
  readSettings,
  ({ identity }) => ({
    identity: httpIdentity(identity),
    passkey: browserPasskey(),
    clock: systemClock,
    views: httpViews(""),
    way: plain,
  }),
  { signedIn },
);
