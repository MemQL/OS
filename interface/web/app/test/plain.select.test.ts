// A long choice: more than eight options are a list to pick from (a select)
// in the same field, eight or fewer stay radio buttons. A field the flow
// holds while it saves keeps the focus and puts a change back.
import { test, ok, same } from "./harness";
import { SIXTEEN, drawAt, noSideways, own, stateAt, supplied, targets, unstage, viewOf, LOOKS } from "./fixtures";
import type { FlowState } from "../src/state";
import type { View } from "../src/view";

/** os/look's starter, in the look, at its step look, with the options given for its field look. */
function lookAt(look: (typeof LOOKS)[number], count: number, values: Record<string, string> = {}): { view: View; state: FlowState } {
  const view = viewOf("os/look", 0, look, "neutral");
  const given = supplied(view, "look");
  const state: FlowState = { ...stateAt("look"), ...given, values, options: { ...given.options, look: SIXTEEN.slice(0, count).map((o) => ({ ...o })) } };
  return { view, state };
}

test("a choice of nine options is a select in its field, with its label, and reports a pick as radio buttons do", () => {
  try {
    const { view, state } = lookAt("quiet", 9, { look: "look-2" });
    const { host, acts } = drawAt(view, state, 1280);
    const select = own<HTMLSelectElement>(host, "select")[0];
    ok(select, "no select");
    same(own(host, 'input[type="radio"][name="look"]').length, 0, "radio buttons for the field look");
    same([...select.options].map((o) => [o.value, o.text]), SIXTEEN.slice(0, 9).map((o) => [o.id, o.label]), "the options");
    same(select.value, "look-2", "the pick the state holds");
    same(select.name, "look", "the name");
    ok(select.classList.contains("mi-select"), "the select has no class mi-select");
    const field = select.closest(".mi-field");
    ok(field, "the select is not in a field");
    same(field.querySelector("label")?.htmlFor, select.id, "the label names the select");
    same(field.querySelector("label")?.textContent, "Style", "the label");
    select.value = "look-7";
    select.dispatchEvent(new Event("change", { bubbles: true }));
    same(acts.length, 1, "calls of act");
    same(acts[0]!.does, "pickLook", "what the pick does");
    same(acts[0]!.values["look"], "look-7", "the value reported");
  } finally {
    unstage();
  }
});

test("the Screens page's Look is a select with sixteen looks, within the house rules at 320 pixels", () => {
  try {
    for (let starter = 0; starter < 8; starter++) {
      for (const step of ["manage", "browse"]) {
        const view = viewOf("os/screens", starter, "quiet", "neutral");
        const given = supplied(view, step);
        const state: FlowState = { ...stateAt(step), ...given, values: { look: "look-3" }, options: { ...given.options, look: SIXTEEN.map((o) => ({ ...o })) } };
        const { host } = drawAt(view, state, 320);
        const name = `os/screens starter ${starter} at ${step}`;
        const select = own<HTMLSelectElement>(host, 'select[name="look"]')[0];
        ok(select, `${name}: no select for sixteen looks`);
        same(select.value, "look-3", `${name}: the look chosen`);
        same(select.closest(".mi-field")?.querySelector("label")?.textContent, "Look", `${name}: the label`);
        targets(name, host);
        noSideways(name, host, 320);
      }
    }
  } finally {
    unstage();
  }
});

test("a choice of eight options stays radio buttons", () => {
  try {
    const { view, state } = lookAt("quiet", 8);
    const { host } = drawAt(view, state, 1280);
    same(own(host, "select").length, 0, "selects");
    same(own(host, 'input[type="radio"][name="look"]').length, 8, "radio buttons for the field look");
  } finally {
    unstage();
  }
});

test("a select is at least 44 pixels high in every look and room, at 320 pixels and at 200% text", () => {
  try {
    for (const look of LOOKS) {
      for (const width of [320, 1280]) {
        const { view, state } = lookAt(look, 16, { look: "look-16" });
        const name = `${look} at ${width}`;
        const { host } = drawAt(view, state, width);
        const select = own<HTMLSelectElement>(host, "select")[0]!;
        ok(select.getBoundingClientRect().height >= 44, `${name}: the select is ${select.getBoundingClientRect().height} high`);
        targets(name, host);
        noSideways(name, host, width);
        host.style.setProperty("font-size", "200%");
        ok(select.getBoundingClientRect().height >= 44, `${name} at 200%: the select is ${select.getBoundingClientRect().height} high`);
        noSideways(`${name} at 200%`, host, width);
        ok(select.getBoundingClientRect().right <= host.getBoundingClientRect().right + 0.5, `${name} at 200%: the select sticks out`);
      }
    }
  } finally {
    unstage();
  }
});

test("a select takes the field's look: the text's ink on the field's fill, an edge, an arrow of its own, room at its end, and a visible focus", () => {
  try {
    for (const look of LOOKS) {
      const { view, state } = lookAt(look, 16, { look: "look-1" });
      const { host } = drawAt(view, state, 1280);
      const select = own<HTMLSelectElement>(host, "select")[0]!;
      const s = getComputedStyle(select);
      same(s.appearance, "none", `${look}: the select's own arrow is drawn`);
      ok(s.backgroundImage.includes("gradient"), `${look}: no arrow drawn: ${s.backgroundImage}`);
      ok(!s.backgroundImage.includes("url("), `${look}: the arrow is a picture`);
      ok(parseFloat(s.paddingInlineEnd) > parseFloat(s.paddingInlineStart), `${look}: no room at the end for the arrow`);
      const text = getComputedStyle(host).getPropertyValue("--mi-c-text").trim().toLowerCase();
      same(rgbHex(s.color), text, `${look}: the select's words are not in the text's ink`);
      const input = document.createElement("input");
      select.closest(".mi-field")!.append(input);
      const t = getComputedStyle(input);
      for (const p of ["background-color", "border-block-end-color", "border-block-end-width", "border-start-start-radius", "font-size"]) {
        same(s.getPropertyValue(p), t.getPropertyValue(p), `${look}: the select's ${p} is not a text box's`);
      }
      input.remove();
      select.focus();
      const f = getComputedStyle(select);
      ok(f.outlineStyle !== "none" || f.borderBlockEndColor !== s.borderBlockEndColor || f.boxShadow !== "none", `${look}: the focus does not show`);
    }
  } finally {
    unstage();
  }
});

test("a radio button in a field keeps the radio rule over the field rule", () => {
  try {
    const { view, state } = lookAt("quiet", 3);
    const { host } = drawAt(view, state, 1280);
    const radio = own<HTMLInputElement>(host, 'input[type="radio"]')[0]!;
    const field = document.createElement("div");
    field.className = "mi-field";
    radio.closest(".mi-option")!.before(field);
    field.append(radio.closest(".mi-option")!);
    // What the radio rule sets wins; what it leaves, such as the least width, the field rule gives, as before.
    const s = getComputedStyle(radio);
    same(s.borderStartStartRadius, "50%", "the radio button's corners");
    same(s.backgroundColor, "rgba(0, 0, 0, 0)", "the radio button's fill");
    same(s.appearance, "none", "the radio button's appearance");
  } finally {
    unstage();
  }
});

test("a held field keeps the focus, says it is held, and puts a change back", () => {
  try {
    for (const count of [3, 16]) {
      const { view, state } = lookAt("quiet", count, { look: "look-1" });
      const { host, acts, drawing } = drawAt(view, state, 1280);
      const held: FlowState = { ...state, heldFields: ["look"] };
      const control = (): HTMLElement =>
        count > 8 ? own<HTMLSelectElement>(host, "select")[0]! : own<HTMLInputElement>(host, 'input[name="look"]:checked')[0]!;
      control().focus();
      drawing.update(held);
      same(document.activeElement, control(), `${count}: the focus left the field`);
      const marks = count > 8 ? [control()] : own<HTMLInputElement>(host, 'input[name="look"]');
      ok(marks.every((e) => e.getAttribute("aria-disabled") === "true"), `${count}: the field is not marked held`);
      ok(marks.every((e) => !(e as HTMLInputElement).disabled), `${count}: the field is disabled, so it would lose the focus`);
      if (count > 8) {
        const select = control() as HTMLSelectElement;
        select.value = "look-3";
        select.dispatchEvent(new Event("change", { bubbles: true }));
        same(select.value, "look-1", "the select's change was not put back");
      } else {
        const other = own<HTMLInputElement>(host, 'input[name="look"][value="look-3"]')[0]!;
        other.click();
        same(own<HTMLInputElement>(host, 'input[name="look"]:checked')[0]?.value, "look-1", "the radio's change was not put back");
      }
      same(acts.length, 0, `${count}: a held field reported a pick`);
      drawing.update({ ...state, values: { look: "look-2" } });
      ok(marks.every((e) => !e.hasAttribute("aria-disabled")), `${count}: the field is still marked held`);
      same(count > 8 ? (control() as HTMLSelectElement).value : own<HTMLInputElement>(host, 'input[name="look"]:checked')[0]?.value, "look-2", `${count}: the value the state holds`);
    }
  } finally {
    unstage();
  }
});

/** The colour "rgb(r, g, b)" as "#rrggbb". */
function rgbHex(rgb: string): string {
  const m = rgb.match(/\d+/g) ?? [];
  return "#" + m.slice(0, 3).map((n) => Number(n).toString(16).padStart(2, "0")).join("");
}

test("a select holding the empty option, As the account, is valid and not marked invalid", () => {
  try {
    const view = viewOf("os/look", 0, "quiet", "neutral");
    const given = supplied(view, "look");
    const options = [{ id: "", label: "As the account" }, ...SIXTEEN.slice(0, 8).map((o) => ({ ...o }))];
    const { host } = drawAt(view, { ...stateAt("look"), ...given, values: { look: "" }, options: { ...given.options, look: options } }, 1280);
    const select = own<HTMLSelectElement>(host, 'select[name="look"]')[0]!;
    same(select.value, "", "the value");
    ok(!select.matches(":invalid"), "the select is :invalid on As the account");
    ok(!select.hasAttribute("aria-invalid"), "the select has aria-invalid");
    ok(!select.required, "the select is required, so its empty option is a placeholder");
  } finally {
    unstage();
  }
});
