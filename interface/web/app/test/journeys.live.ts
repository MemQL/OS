// Run a journey's reviewed state changes and its run count against
// disposable nodes: turn the paused journey on, pause it again and count
// its runs. Only the loopback test proxy has the per-test API session.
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
// The journey's state as the instance holds it, read through the same port.
async function state() {
  const answer = await port.query("journeyById", { journeyId: "live-journey" });
  if (answer.kind !== "rows" || answer.rows.length !== 1) throw Error();
  return answer.rows[0]!.status;
}
async function confirm() {
  await at("review");
  await press("Confirm");
  await at("record");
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
    await press("Campaigns");
    await press("Journey");
    await press("List email journeys");
    await press("Welcome sequence");
    await press("Activate");
    await confirm();
    phase = "activated";
    if (!host.textContent?.includes("Welcome sequence activated.") || (await state()) !== "active") throw Error();
    await press("Changes with consequences");
    await press("Pause");
    await confirm();
    phase = "paused";
    if (!host.textContent?.includes("Welcome sequence paused.") || (await state()) !== "paused") throw Error();
    await press("Count");
    await at("details");
    phase = "count";
    if (!host.textContent?.includes("Count runs for this journey.")) throw Error();
    phase = "pass";
  } finally {
    page.stop();
  }
}
void verify()
  .catch(() => {})
  .then(() => fetch("/proof", { method: "POST", body: phase }));
