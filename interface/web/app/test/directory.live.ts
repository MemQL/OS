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
const button = (name: string) =>
  [...host.querySelectorAll("button")].find(
    (b) => !b.disabled && (b.getAttribute("aria-label")?.endsWith(": " + name) || b.textContent === name),
  );
async function press(name: string) {
  await wait(name, () => !!button(name));
  await new Promise((resolve) => setTimeout(resolve, PAUSE_MS + 25));
  button(name)!.click();
}
// An app's screen lists its kinds and pages eight at a time: go on until
// the one named is listed, then open it. Each further eight are drawn anew.
async function reach(name: string) {
  for (let pages = 0; !button(name); pages++) {
    if (pages > 4) throw Error();
    const first = () => host.querySelector("li[data-item]")?.textContent;
    const shown = first();
    await press("Next");
    await wait(name, () => host.dataset.step === "app" && !!first() && first() !== shown);
  }
  await press(name);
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
    const measurement = async () => {
      await press("Usage measurement");
      await at("measurement");
      layout();
    };
    const appearance = () => {
      phase = "appearance";
      if (
        host.dataset.density !== (innerWidth === 390 ? "compact" : "roomy") ||
        host.dataset.mode !== (innerWidth === 390 ? "dark" : "light")
      )
        throw Error();
    };
    await measurement();
    appearance();
    await press("Turn on for this visit");
    await press("Back");
    await press("Pipelines");
    await press("Platform repositories");
    await press("List the linked platform repositories");
    await at("details");
    layout();
    appearance();
    if (!["Engine", "OS", "Project"].every((n) => host.textContent?.includes(n))) throw Error();
    for (let i = 0; i < 3; i++) await press("Back");
    await press("Email");
    await press("Delivery connection");
    await press("Manage the delivery connection");
    await at("workflow");
    layout();
    if (!host.textContent?.includes("email-connection") || host.querySelector("input")) throw Error();
    for (let i = 0; i < 3; i++) await press("Back");
    await press("Identity");
    await press("Profile");
    await press("View profile");
    await at("details");
    layout();
    await press("Back");
    await press("Edit");
    await at("edit");
    layout();
    const value = (name: string, v: string) => {
      const input = host.querySelector<HTMLInputElement>('[name="' + name + '"]');
      if (!input) throw Error();
      input.value = v;
    };
    const sample = innerWidth === 390 ? "Updated profile" : "Changed profile";
    value("firstName", "Sample");
    value("displayName", sample);
    await press("Review");
    await at("review");
    layout();
    await press("Confirm");
    await at("saved");
    await press("Back");
    await at("actions");
    await press("View profile");
    await at("details");
    if (!host.textContent?.includes(sample) || JSON.stringify(history.state).includes(sample)) throw Error();
    await press("Back");
    await press("Back");
    await at("app");
    await reach("Preferences");
    await press("Edit");
    await at("edit");
    appearance();
    value("language", innerWidth === 390 ? "es" : "de");
    value("timezone", innerWidth === 390 ? "America/Denver" : "Europe/Berlin");
    host.querySelector<HTMLInputElement>('input[name="notifications"][value="no"]')!.click();
    await press("Review");
    await at("review");
    layout();
    await press("Confirm");
    await at("saved");
    await press("Back");
    await at("actions");
    await press("Back");
    await press("Back");
    await measurement();
    appearance();
    phase = "counts";
    const totals = [...host.querySelectorAll("dt,dd")].map((e) => e.textContent).join(" ");
    if (!totals.includes("Completed 1")) throw Error();
    phase = "task label";
    if (!totals.includes("Personal preferences")) throw Error();
    // The independent brand header may carry a public kit label.
    phase = "private values";
    if (/profile|Denver|Berlin|sample|Pipeline|Email/i.test(totals)) throw Error();
    await press("Turn off and erase");
    await press("Back");
    await press("Branding");
    await press("Brand kits");
    await at("records");
    await press("Review sample");
    await press("View brand kit");
    await at("details");
    layout();
    await press("Back");
    await press("Default");
    await at("review");
    layout();
    await press("Confirm");
    await at("record");
    if (JSON.stringify(history.state).includes("Review sample")) throw Error();
    await press("Back");
    await press("Pending change");
    await press("Default");
    await at("review");
    if (!(await fetch("/revoke", { method: "POST" })).ok) throw Error();
    await press("Confirm");
    await at("home");
    layout();
    if (host.textContent?.includes("Pending change")) throw Error();
    await measurement();
    await press("Turn on for this visit");
    await press("Back");
    await press("Identity");
    await at("app");
    await reach("Your accounts");
    await press("Switch");
    await at("edit");
    const other = host.querySelector<HTMLInputElement>('input[name="accountId"][value="second"]');
    if (!other) throw Error();
    other.click();
    await press("Review");
    await at("review");
    layout();
    await press("Confirm");
    await at("home");
    phase = "scope";
    const membership = await port.call("myAccounts");
    if (membership.kind !== "rows" || membership.rows[0]?.sessionAccountId !== "second") throw Error();
    const members = membership.rows[0].accounts as { name: string; accountId: string }[];
    const member = members.find((a) => a.accountId === "second");
    const label = member?.name || "second";
    phase = "selection";
    if (!member) throw Error();
    await wait("resume", () => [...host.querySelectorAll("dd")].some((e) => e.textContent === label));
    phase = "stale";
    if (host.textContent?.includes("Review sample") || !host.textContent?.includes("Second look")) throw Error();
    phase = "permission";
    if (host.textContent?.includes("Manage the delivery connection")) throw Error();
    // Check the newly scoped profile. Membership alone does not guarantee
    // that every currentUser field from the primary account is visible.
    phase = "save result";
    const person = await port.query("currentUser");
    if (person.kind !== "rows") throw Error();
    const shown = person.rows[0]?.displayName;
    if (typeof shown === "string" && shown && !host.textContent?.includes(shown)) throw Error();
    if (!shown && host.textContent?.includes(sample)) throw Error();
    phase = "permission";
    const apps = await port.call("myApps");
    if (apps.kind !== "rows" || JSON.stringify(apps.rows).includes('"id":"email"')) throw Error();
    await measurement();
    if (!host.textContent?.includes("Turn on for this visit")) throw Error();
    phase = "pass";
  } finally {
    page.stop();
  }
}
void verify()
  .catch(() => {})
  .then(() => fetch("/proof", { method: "POST", body: phase }));
