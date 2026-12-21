// Run the real signed-in renderer and HTTP port against disposable nodes.
// Only the loopback test proxy has the per-test API session.
import "../src/page.css";
import { startSignedIn } from "../src/signedin";
import { httpApi } from "../src/http/api";
import { PAUSE_MS } from "../src/flow/gate";
import { systemClock } from "../src/http/clock";
import { plain } from "../src/draw/plain/plain";
import { fakePorts, SESSION } from "./fakes";

const host = document.getElementById("app")!;
// The frame names the width. Read it once: each screen's address replaces it.
const phone = new URLSearchParams(location.search).get("frame") === "phone";
const port = httpApi(
  "",
  () => undefined,
  async () => ({ ok: false, failure: { kind: "unreachable" } }),
);
let phase = "open";

async function wait(label: string, read: () => boolean) {
  phase = label;
  const end = performance.now() + 8000;
  while (!read()) {
    if (performance.now() > end) throw Error();
    await new Promise((resolve) => setTimeout(resolve, 25));
  }
}
async function press(name: string) {
  const button = () =>
    [...host.querySelectorAll("button")].find(
      (b) => !b.disabled && (b.getAttribute("aria-label")?.endsWith(": " + name) || b.textContent === name),
    );
  await wait(name, () => !!button());
  await new Promise((resolve) => setTimeout(resolve, PAUSE_MS + 25));
  button()!.click();
}
const at = (step: string) => wait(step, () => host.dataset.step === step);
function layout() {
  if (innerWidth !== (phone ? 390 : 1160) || innerHeight !== 844 || document.documentElement.scrollWidth > innerWidth) {
    phase = "layout";
    throw Error();
  }
}
async function verify() {
  const page = startSignedIn(host, { pathname: "/", hash: "", replace: () => {} }, SESSION, () => {}, {
    api: () => port,
    way: plain,
    clock: systemClock,
    ownHost: location.hostname,
    identity: fakePorts().identity,
    leave: () => {},
  });
  try {
    await press("Commerce");
    await press("Choose website");
    await at("inventory");
    layout();
    await press("Open");
    await at("details");
    await press("Store statistics");
    await at("report");
    layout();
    if (!host.textContent?.includes("Fixture") || host.textContent.includes("fixture-private")) throw Error();
    await press("Buyer breakdown");
    await at("reportbuyers");
    layout();
    await press("Back to store statistics");
    await at("report");
    await press("View product");
    await at("reportdetail");
    layout();
    if (!host.textContent?.includes("Fixture") || JSON.stringify(history.state).includes("Fixture")) throw Error();
    phase = "permission";
    if (!(await fetch("/revoke", { method: "POST" })).ok) throw Error();
    await press("Refresh");
    await at("problem");
    phase = "after revoke";
    if (/Fixture|myshopify|USD/.test(host.textContent ?? "")) throw Error();
    await press("Home");
    await press("Deployables");
    await at("inventory");
    await press("Open");
    await at("details");
    if (host.textContent?.includes("Store statistics")) throw Error();
    phase = "pass";
  } finally {
    page.stop();
  }
}
void verify()
  .catch(() => {})
  .then(() => fetch("/proof", { method: "POST", body: phase }));
