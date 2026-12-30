// The page's entry: it starts the page on #app with the window's address and
// history, the settings read from /_interface/settings.json, and the ports
// made from them, the welcome's over the browser among them. A signed-in
// person goes on to what the address shows: home, the Screens page, Your
// look, or the way into a sandbox; the browser's entry of the welcome follows
// their look. The welcome's document is fetched once for the page's life,
// for the welcome, the looks' names and the examples after sign-in.
import "./page.css";
import { identityOf, startPage, type PageAddress } from "./entry";
import { browserWelcome } from "./firstvisit";
import { startSignedIn } from "./signedin";
import { browserTold } from "./earlieraccess";
import { httpApi } from "./http/api";
import { browserPasskey } from "./http/passkey";
import { systemClock } from "./http/clock";
import { httpViews } from "./http/views";
import { lookNamesIn, welcomeDocument } from "./http/looks";
import { browserEntry } from "./ownlook";
import { plain } from "./draw/plain/plain";

const host = document.getElementById("app");
if (!host) throw new Error("the page has no #app");

/** The welcome's document: fetched once for the page's life, when first asked, and again only after a fetch that failed. */
const welcomeDoc = welcomeDocument("");
/** The looks' names, for Your look, from that document. */
const lookNames = lookNamesIn(welcomeDoc);
/** What the welcome needs of the browser, its document the one fetch above. */
const welcome = { ...browserWelcome(), document: welcomeDoc };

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

// A mail client can reuse an open tab. A fragment-only navigation
// otherwise skips startup, leaving the link visible and unhandled.
// Re-enter through the same early fragment removal as a fresh tab.
// The page about the people is MemQL OS's, which is loaded in the place of this one.
window.addEventListener("hashchange", () => {
  if (/^#(?:people|(?:signin|invite|verify|handoff|manager)=[a-zA-Z0-9_-]{43})$/.test(location.hash)) location.reload();
});

startPage(
  host,
  address,
  readSettings,
  (settings) => ({
    identity: identityOf(settings),
    passkey: browserPasskey(),
    copyText: text => navigator.clipboard.writeText(text),
    clock: systemClock,
    views: httpViews(""),
    way: plain,
    welcome,
    openPasskeys: () => window.location.assign(settings.identity + "/passkeys"),
  }),
  (settings) => ({
    signedIn(session, signedOut, place, seen) {
      startSignedIn(host, place, session, signedOut, {
        // The same refresh as the shell's, under the same lock.
        identity: identityOf(settings),
        passkey: browserPasskey(),
        views: httpViews(""),
        api: (token, renew, timeoutMs) => httpApi(settings.api, token, renew, { timeoutMs }),
        way: plain,
        clock: systemClock,
        ownHost: window.location.hostname,
        // Replaced, so the page with the link is not left in the history.
        leave: (to) => window.location.replace(to),
        lookNames,
        keep: browserEntry(),
        told: browserTold(),
        welcome,
      }, seen);
    },
  }),
).catch(reportError);
