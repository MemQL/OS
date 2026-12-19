// Only bundled by the loopback development proof. The test server holds
// the disposable owner's session. No real identity is sent to the browser.
import "../src/page.css";
import { browserWelcome } from "../src/firstvisit";
import { startSignedIn } from "../src/signedin";
import { httpApi } from "../src/http/api";
import { systemClock } from "../src/http/clock";
import { plain } from "../src/draw/plain/plain";
import { fakePorts, SESSION } from "./fakes";

const host = document.getElementById("app")!;
let step = "open";
const button = (text: string) => [...host.querySelectorAll("button")].find((b) => b.textContent?.trim() === text && !b.disabled);
async function until(name: string, condition: () => boolean) {
  step = name;
  const deadline = performance.now() + 35000;
  while (!condition()) {
    if (performance.now() >= deadline) throw Error();
    await new Promise((resolve) => setTimeout(resolve, 50));
  }
}
async function verify() {
  const port = httpApi(
    "",
    () => undefined,
    async () => ({ ok: false, failure: { kind: "unreachable" } }),
  );
  const saved = async (look: string) => {
    const r = await port.call("interfaceLookRead", { accountId: "self" });
    if (r.kind !== "rows" || r.rows[0]?.["look"] !== look) throw Error();
  };
  const app = startSignedIn(host, { pathname: "/look", hash: "", replace: () => {} }, SESSION, () => {}, {
    api: () => port,
    way: plain,
    clock: systemClock,
    ownHost: location.hostname,
    identity: fakePorts().identity,
    leave: () => {},
    welcome: browserWelcome(),
  });
  try {
    await until("examples", () => !!button("Pick from examples"));
    button("Pick from examples")!.click();
    await until("editor", () => !!button("Edit look"));
    button("Edit look")!.click();
    await until("suggest", () => !!button("Suggest"));
    const field = host.querySelector<HTMLInputElement>(".mw-ask input")!;
    const style = host.querySelector<HTMLSelectElement>(".mw-editor select[name=look]")!;
    field.value = "Apply the MemQL Classic preset.";
    button("Suggest")!.click();
    if (location.search === "?slow") {
      await until("pending", () => host.textContent!.includes("Preparing a suggestion"));
      await new Promise((resolve) => setTimeout(resolve, 600));
      if (button("Use suggestion")) throw Error();
      style.value = "quiet";
      style.dispatchEvent(new Event("change", { bubbles: true }));
      await new Promise((resolve) => setTimeout(resolve, 1800));
      if (style.value !== "quiet" || button("Use suggestion")) throw Error();
      button("Cancel")!.click();
      await saved("tidy");
      return;
    }
    if (location.search === "?offline") {
      await until("fallback", () => host.textContent!.includes("No suggestion available"));
      button("MemQL Classic")!.click();
      if (style.value !== "classic") throw Error();
      button("Cancel")!.click();
      await saved("tidy");
      return;
    }
    await until("proposal", () => !!button("Use suggestion"));
    if (style.value !== "tidy") throw Error();
    await saved("tidy");
    button("Use suggestion")!.click();
    step = "selection";
    const choice = (name: string) => host.querySelector<HTMLSelectElement>(".mw-editor select[name=" + name + "]")?.value;
    if (choice("look") !== "classic" || choice("kit") !== "graphite" || choice("density") !== "compact") throw Error();
    await saved("tidy");
    button("Save changes")!.click();
    await until("save", () => host.textContent!.includes("Look saved"));
    await saved("classic");
  } finally {
    app.stop();
  }
}
void verify()
  .then(
    () => "pass",
    () => step,
  )
  .then((result) => fetch("/proof", { method: "POST", body: result }));
