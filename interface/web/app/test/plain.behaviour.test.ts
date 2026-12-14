// How the plain way to draw answers a person and the flow.
import { test, ok, same } from "./harness";
import { drawAt, everyView, primaries, role, stateAt, unstage, viewOf } from "./fixtures";
import { plain } from "../src/draw/plain/plain";
import { parts } from "./fixtures";

test("plain reports a press once, with what was typed", () => {
  try {
    const { host, acts } = drawAt(viewOf("add-passkey", 0, "quiet", "neutral"), stateAt("start"), 1280);
    const input = host.querySelector<HTMLInputElement>("#label");
    ok(input, "no #label");
    input.value = "My Mac";
    input.dispatchEvent(new Event("input", { bubbles: true }));
    primaries(host)[0]!.click();
    same(acts, [{ does: "passkeyCreate", values: { label: "My Mac" } }], "calls of act");
  } finally {
    unstage();
  }
});

test("plain holds a held action", () => {
  try {
    const view = viewOf("sign-in", 0, "quiet", "neutral");
    const { host, acts, drawing } = drawAt(view, { ...stateAt("start"), held: true }, 1280);
    let button = primaries(host)[0]!;
    same(button.getAttribute("aria-disabled"), "true", "aria-disabled when held");
    button.click();
    same(acts.length, 0, "calls of act when held");
    drawing.update({ ...stateAt("start"), busy: true });
    button = primaries(host)[0]!;
    same(button.getAttribute("aria-disabled"), "true", "aria-disabled when busy");
    button.click();
    same(acts.length, 0, "calls of act when busy");
    drawing.update(stateAt("start"));
    button = primaries(host)[0]!;
    ok(!button.hasAttribute("aria-disabled"), "aria-disabled once released");
    button.click();
    same(acts.length, 1, "calls of act once released");
  } finally {
    unstage();
  }
});

test("plain marks a busy step and moves focus to the title", () => {
  try {
    const { host, drawing } = drawAt(viewOf("sign-in", 0, "quiet", "neutral"), stateAt("start"), 1280);
    ok(!host.querySelector("main")!.hasAttribute("aria-busy"), "main is busy at start");
    drawing.update({ ...stateAt("waiting"), busy: true });
    same(host.dataset.step, "waiting", "data-step");
    same(host.querySelector("main")!.getAttribute("aria-busy"), "true", "aria-busy");
    const title = role(host, "title")!;
    same(title.tagName, "H1", "the title's element");
    same(title.getAttribute("tabindex"), "-1", "the title's tabindex");
    ok(document.activeElement === title, `focus is on ${document.activeElement?.tagName}`);
  } finally {
    unstage();
  }
});

test("plain shows what the state holds in a field", () => {
  try {
    const view = viewOf("add-passkey", 0, "quiet", "neutral");
    const { host, drawing } = drawAt(view, { ...stateAt("start"), values: { label: "My Mac" } }, 1280);
    same(host.querySelector<HTMLInputElement>("#label")!.value, "My Mac", "value at mount");
    drawing.update({ ...stateAt("start"), values: { label: "Work laptop" } });
    same(host.querySelector<HTMLInputElement>("#label")!.value, "Work laptop", "value after update");
    const input = host.querySelector<HTMLInputElement>("#label")!;
    same(input.getAttribute("autocomplete"), "off", "autocomplete");
    const hint = document.getElementById(input.getAttribute("aria-describedby") ?? "");
    same(hint?.textContent, view.contents.steps[0]!.fields![0]!.hint, "the hint");
  } finally {
    unstage();
  }
});

test("plain draws an inert preview", () => {
  try {
    const { host } = drawAt(viewOf("sign-in", 0, "quiet", "neutral"), stateAt("start"), 1280, { inert: true });
    ok(host.hasAttribute("inert"), "the host is not inert");
  } finally {
    unstage();
  }
});

test("plain gives the host back when destroyed", () => {
  try {
    const { host, drawing } = drawAt(viewOf("sign-in", 0, "quiet", "neutral"), stateAt("start"), 1280, { inert: true });
    drawing.destroy();
    same(host.childNodes.length, 0, "children left");
    same([...host.attributes].map((a) => a.name), ["style"], "attributes left");
    same(host.style.length, 1, "properties left");
  } finally {
    unstage();
  }
});

test("plain works under the page's policy", async () => {
  const seen: string[] = [];
  const listen = (e: SecurityPolicyViolationEvent) => seen.push(`${e.violatedDirective} ${e.blockedURI}`);
  document.addEventListener("securitypolicyviolation", listen);
  try {
    for (const { view } of everyView()) {
      drawAt(view, stateAt(view.contents.steps[0]!.id), 1280);
    }
    drawAt(viewOf("sign-in", 0, "quiet", "marked"), stateAt("start"), 1280);
    await new Promise((resolve) => setTimeout(resolve, 100));
    same(seen, [], "policy violations");
  } finally {
    document.removeEventListener("securitypolicyviolation", listen);
    unstage();
  }
});

test("plain says what it can draw", () => {
  same(plain.id, "plain", "id");
  ok(plain.canRun(), "canRun");
  for (const c of parts.screens) {
    for (const s of c.steps) {
      const roles = ["brand", "title", ...(s.lead ? ["lead"] : []), ...(s.notices?.length ? ["notices"] : []),
        ...(s.fields?.length ? ["fields"] : []), ...(s.actions?.length ? ["actions"] : [])];
      for (const r of roles) ok(plain.roles.includes(r), `plain does not draw ${r}`);
    }
  }
  for (const list of Object.values(parts.versions)) {
    for (const m of list) ok(plain.frames.includes(m.arrangement.frame), `plain does not lay out ${m.arrangement.frame}`);
  }
  same([...plain.roles], ["brand", "title", "lead", "notices", "fields", "actions"], "roles");
  same([...plain.frames], ["center", "split", "top", "full"], "frames");
});
