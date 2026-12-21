// Start the real signed-in renderer and HTTP port against disposable nodes,
// for a person to try: nothing is walked and no proof is posted. Only the
// loopback trial proxy has the owner's API session. Each screen has its
// address, as on the page itself, and a reload or a new tab opens it.
import "../src/page.css";
import { startSignedIn } from "../src/signedin";
import { httpApi } from "../src/http/api";
import { systemClock } from "../src/http/clock";
import { plain } from "../src/draw/plain/plain";
import { fakePorts, SESSION } from "./fakes";

const host = document.getElementById("app")!;
const port = httpApi(
  "",
  () => undefined,
  async () => ({ ok: false, failure: { kind: "unreachable" } }),
);
startSignedIn(
  host,
  {
    get pathname() {
      return location.pathname;
    },
    get search() {
      return location.search;
    },
    hash: "",
    replace(path) {
      history.replaceState(null, "", path);
    },
  },
  SESSION,
  () => {
    host.textContent = "Signed out. Reload the page to sign in again.";
  },
  {
    api: () => port,
    way: plain,
    clock: systemClock,
    ownHost: location.hostname,
    identity: fakePorts().identity,
    leave: () => {},
  },
);
