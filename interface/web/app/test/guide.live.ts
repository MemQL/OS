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
    await press("Fleet");
    await press("Compare layouts");
    await press("Explore the app");
    await wait("guide ready", () => !!host.textContent?.includes("Suggested order"));
    layout();
    if (!host.textContent?.includes("Fleet suggests this order")) throw Error();
    await press("Use for this visit");
    await at("app");
    // The suggested settings take the machines' place, and the machines the next.
    const first = [...host.querySelectorAll("li[data-item]")].map((el) => el.textContent);
    if (!first[0]?.includes("Fleet settings") || !first[1]?.includes("Machines")) throw Error();
    await press("Restore original order");
    await wait("order restored", () => !host.textContent?.includes("Restore original order"));
    const defaultPage = host.textContent;
    await press("Compare layouts");
    await press("Explain and group actions");
    await wait("documentation ready", () => !!host.textContent?.includes("Suggested heading"));
    layout();
    if (!host.textContent?.includes("Reference list") || !host.textContent?.includes("model assignments and limits"))
      throw Error();
    await press("Use for this visit");
    await at("app");
    layout();
    if (
      !host.textContent?.includes("Machines and models") ||
      !host.textContent?.includes("model assignments and limits")
    )
      throw Error();
    await press("Restore original layout");
    await wait("documentation restored", () => host.textContent === defaultPage);
    await press("Back");
    await press("Identity");
    await at("app");
    layout();
    const style = () => [host.dataset.mode, host.dataset.density, host.dataset.look].join("/");
    const before = style();
    const labels = () => [...host.querySelectorAll("li[data-item]")].map((el) => el.textContent);
    const base = labels();
    // Profile leads, and Preferences is further down the same eight.
    const slot = (list: (string | null)[], name: string) => list.findIndex((s) => !!s?.includes(name));
    const profile = slot(base, "Profile"),
      preferences = slot(base, "Preferences");
    if (profile !== 0 || preferences <= profile) throw Error();
    await press("Compare layouts");
    await press("Check settings");
    await wait("guide ready", () => !!host.textContent?.includes("Suggested order"));
    layout();
    if (!host.textContent?.includes("Preferences") || style() !== before) throw Error();
    await press("Use for this visit");
    await at("app");
    layout();
    phase = "suggestion";
    const after = labels();
    // Preferences takes Profile's place and Profile its; nothing else moves.
    if (
      style() !== before ||
      slot(after, "Preferences") !== profile ||
      slot(after, "Profile") !== preferences ||
      base.some((v, i) => i !== profile && i !== preferences && v !== after[i])
    )
      throw Error();
    await press("Preferences");
    await at("actions");
    await press("Edit");
    await at("edit");
    layout();
    await press("Cancel");
    await at("actions");
    await press("Back");
    await at("app");
    await press("Restore original order");
    await wait("restore", () => JSON.stringify(labels()) === JSON.stringify(base));
    layout();
    if (style() !== before || /preferences|subject|ticket|goal/i.test(JSON.stringify(history.state))) throw Error();
    phase = "pass";
  } finally {
    page.stop();
  }
}
void verify()
  .catch(() => {})
  .then(() => fetch("/proof", { method: "POST", body: phase }));
