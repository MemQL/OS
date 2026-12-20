// Run the real signed-in renderer and HTTP port against disposable nodes.
// Only the loopback test proxy has the per-test API session.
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
  button()!.click();
}
const at = (step: string) => wait(step, () => host.dataset.step === step);
const field = (name: string) => host.querySelector<HTMLInputElement | HTMLTextAreaElement>('[name="' + name + '"]')!;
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
    await press("Audience");
    await press("Create");
    await at("edit");
    const initial = 'Local "sample" · café';
    field("name").value = initial;
    field("description").value = "One\nTwo";
    await press("Review");
    await at("review");
    history.back();
    await at("edit");
    if (field("name").value !== initial) throw Error();
    await press("Review");
    await press("Confirm");
    await at("record");
    if (!host.querySelector('[role="status"]')) throw Error();
    await press("Edit");
    await at("edit");
    if (field("name").value !== initial || field("description").value !== "One\nTwo") throw Error();
    field("name").value = "Updated sample";
    await press("Review");
    await press("Confirm");
    await at("record");
    if (!host.textContent?.includes("Updated sample")) throw Error();
    await press("Back");
    await press("List audiences");
    await at("records");
    phase = "second writer";
    const saved = await port.call("campaignSaveAudience", {
      accountId: "self",
      audienceId: "external",
      name: "External update",
      confirmation: "required",
      status: "active",
      expectedVersion: "new",
    });
    if (saved.kind !== "rows") throw Error();
    await wait("live list update", () => !!host.textContent?.includes("External update"));
    await press("Updated sample");
    await press("Edit");
    await at("edit");
    field("name").value = "Discarded";
    await press("Cancel");
    await at("record");
    await press("Edit");
    await at("edit");
    if (field("name").value !== "Updated sample") throw Error();
    const rows = await port.query("audiences", { accountId: "self" });
    if (rows.kind !== "rows" || rows.rows.filter((r) => r.name === "Updated sample").length !== 1) throw Error();
    phase = "pass";
  } finally {
    page.stop();
  }
}
void verify()
  .catch(() => {})
  .then(() => fetch("/proof", { method: "POST", body: phase }));
