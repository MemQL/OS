// The page's entry: it starts the page on #app with the window's address and
// history, the settings read from /_interface/settings.json, and the ports
// made from them. A signed-in person goes on to home, or into a sandbox.
import "./page.css";
import { startPage, type PageAddress } from "./entry";
import { startSignedIn } from "./signedin";
import { httpApi } from "./http/api";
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

startPage(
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
  (settings) => ({
    signedIn(session, signedOut, place, seen) {
      startSignedIn(host, place, session, signedOut, {
        // The same refresh as the shell's, under the same lock.
        identity: httpIdentity(settings.identity),
        api: (token, renew, timeoutMs) => httpApi(settings.api, token, renew, { timeoutMs }),
        way: plain,
        clock: systemClock,
        ownHost: window.location.hostname,
        // Replaced, so the page with the link is not left in the history.
        leave: (to) => window.location.replace(to),
      }, seen);
    },
  }),
).catch(reportError);
