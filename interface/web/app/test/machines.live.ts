// Run Fleet's reviewed steps against disposable nodes and a paired worker:
// a one-use code, then pause and resume, and at the desk width revoke.
// Only the loopback test proxy has the per-test API session.
import "../src/page.css";
import { startSignedIn } from "../src/signedin";
import { httpApi } from "../src/http/api";
import { PAUSE_MS } from "../src/flow/gate";
import { systemClock } from "../src/http/clock";
import { plain } from "../src/draw/plain/plain";
import { fakePorts, SESSION } from "./fakes";

const host = document.getElementById("app")!;
const port = httpApi(
  "",
  () => undefined,
  async () => ({ ok: false, failure: { kind: "unreachable" } }),
);
const phone = new URLSearchParams(location.search).get("frame") === "phone";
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
// The worker's state as the instance holds it, read through the same port.
async function paused() {
  const answer = await port.call("fleetMachines");
  const machines = answer.kind === "rows" ? answer.rows[0]?.machines : undefined;
  if (!Array.isArray(machines) || machines.length !== 1) throw Error();
  return machines[0].paused === true;
}
async function confirm(after: string) {
  await at("review");
  await press("Confirm");
  await at(after);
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
    await press("Fleet");
    // The page of the pairing workflow, then the workflow on it.
    await press("Pair a machine with a one-use code");
    await at("actions");
    await press("Pair a machine with a one-use code");
    await at("pair");
    await press("Get a code");
    await at("code");
    phase = "code";
    // The code is the value of a fact, drawn apart from its label.
    const code = [...host.querySelectorAll("dd")].map((d) => d.textContent ?? "").find((v) => /^[A-Z2-7]{8}$/.test(v));
    if (!code) throw Error();
    await press("Done");
    await at("actions");
    phase = "code kept";
    if (host.textContent?.includes(code)) throw Error();
    await press("Back");
    await press("Fleet settings");
    await press("View fleet settings");
    await at("details");
    phase = "settings";
    if (!host.textContent?.includes("Small models") || !host.textContent?.includes("Per person")) throw Error();
    await press("Back");
    await press("Back");
    await press("Machines");
    await at("records");
    await press("test worker");
    await press("Changes with consequences");
    await press("Pause");
    await confirm("record");
    phase = "paused";
    if (!host.textContent?.includes("test worker paused.") || !(await paused())) throw Error();
    await press("Resume");
    await confirm("record");
    phase = "resumed";
    if (!host.textContent?.includes("test worker resumed.") || (await paused())) throw Error();
    if (!phone) {
      await press("Changes with consequences");
      await press("Revoke");
      await confirm("records");
      phase = "revoked";
      if (!host.textContent?.includes("test worker revoked.")) throw Error();
    }
    phase = "pass";
  } finally {
    page.stop();
  }
}
void verify()
  .catch(() => {})
  .then(() => fetch("/proof", { method: "POST", body: phase }));
