// Each role the plain way draws, as one element marked with data-role. A role
// the step does not use gives null and is left out. The collection is drawn
// by collection.ts, which keeps it from one state to the next.
import type { Action, Brand, Contents, Field, Options, Step } from "../../view";
import type { FlowState } from "../../state";

/** The roles the plain way draws; plain.ts draws the pieces, with the pieces' bundle. */
export const PLAIN_ROLES = [
  "brand", "title", "lead", "notices", "fields", "actions", "facts", "collection",
  "figures", "shares", "calendar", "links", "process", "groups",
] as const;

/** What drawing a role needs. */
export interface RoleInput {
  contents: Contents;
  step: Step;
  state: FlowState;
  brand: Brand;
  options: Options;
  /** Put before each id the drawing writes, so drawings on one page repeat none; "" keeps the field's own id. */
  idPrefix: string;
  /** Called when an action is pressed. */
  press: (action: Action) => void;
  /** Called when the pick of a choice changes. */
  pick: (field: Field) => void;
}

function el<K extends keyof HTMLElementTagNameMap>(tag: K, className?: string, text?: string): HTMLElementTagNameMap[K] {
  const e = document.createElement(tag);
  if (className) e.className = className;
  if (text !== undefined) e.textContent = text;
  return e;
}

function marked<T extends HTMLElement>(role: string, e: T): T {
  e.dataset.role = role;
  return e;
}

/**
 * The brand: its mark, its name or both, as the option says. Without a mark,
 * the name. With a mark for dark too, both marks are drawn, each marked with
 * its mode, and the style sheet shows the one of the mode in force. The marks
 * are decoration beside the name; alone, they carry the name as their one
 * text alternative.
 */
function brand({ brand, options }: RoleInput): HTMLElement {
  const box = marked("brand", el("div"));
  const show = brand.mark ? options.brand : "name";
  if (show !== "name") {
    const alt = show === "mark" ? brand.name : "";
    const image = (src: string, mode?: "light" | "dark"): HTMLImageElement => {
      const img = el("img", "mi-mark");
      img.src = src;
      img.alt = mode ? "" : alt;
      if (mode) img.dataset.for = mode;
      return img;
    };
    if (brand.markDark) {
      const marks = el("span", "mi-marks");
      if (alt) {
        marks.setAttribute("role", "img");
        marks.setAttribute("aria-label", alt);
      }
      marks.append(image(brand.mark!, "light"), image(brand.markDark, "dark"));
      box.append(marks);
    } else {
      box.append(image(brand.mark!));
    }
  }
  if (show !== "mark") {
    box.append(el("span", "mi-name", brand.name));
  }
  return box;
}

function title({ step }: RoleInput): HTMLElement {
  const h = marked("title", el("h1", undefined, step.title));
  h.tabIndex = -1;
  return h;
}

function lead({ step }: RoleInput): HTMLElement | null {
  return step.lead ? marked("lead", el("p", undefined, step.lead)) : null;
}

/** The notice the state names, if the step has it. */
function notices({ step, state, contents }: RoleInput): HTMLElement | null {
  const notice = state.notice && step.notices?.find((n) => n.id === state.notice?.id);
  if (!notice) return null;
  const box = marked("notices", el("div"));
  const n = el("div", "mi-notice");
  n.dataset.tone = notice.tone;
  n.setAttribute("role", notice.tone === "problem" ? "alert" : "status");
  n.append(el("p", undefined, notice.text));
  const reference = state.notice?.reference;
  if (reference) {
    const word = contents.words?.reference;
    n.append(el("p", "mi-reference", word ? `${word}: ${reference}` : reference));
  }
  box.append(n);
  return box;
}

/** The facts the state has a value for, each a label and its value, in the contents' order. */
function facts({ step, state }: RoleInput): HTMLElement | null {
  const shown = (step.facts ?? []).filter((f) => state.facts?.[f.id]);
  if (!shown.length) return null;
  const list = marked("facts", el("dl", "mi-facts"));
  for (const f of shown) {
    const row = el("div", "mi-fact");
    const value = el("dd");
    if (f.format === "code") {
      const digits = el("code", "mi-code", state.facts![f.id]);
      digits.dir = "ltr";
      value.append(digits);
    } else value.textContent = state.facts![f.id]!;
    row.append(el("dt", undefined, f.label), value);
    if (f.note) row.append(el("dd", "mi-note", f.note));
    list.append(row);
  }
  return list;
}

function guidance(box: HTMLElement, control: HTMLElement, field: Field, prefix: string) {
  if (!field.hint) return;
  const hint = el("p", "mi-hint", field.hint);
  hint.id = prefix + field.id + "-hint";
  control.setAttribute("aria-describedby", hint.id);
  box.append(hint);
}

/** A text box with its label and hint. */
function textField(f: Field, { state, idPrefix }: RoleInput): HTMLElement {
  const wrap = el("div", "mi-field");
  const label = el("label", undefined, f.label);
  label.htmlFor = idPrefix + f.id;
  const input = f.multiline || f.kind === "multiline" ? el("textarea") : el("input");
  input.id = idPrefix + f.id;
  input.name = f.id;
  if (input instanceof HTMLInputElement) input.type = f.kind === "email" ? "email" : "text";
  else input.rows = 7;
  if (f.kind === "code") {
    input.inputMode = "numeric";
    input.autocomplete = "one-time-code";
  }
  if (["search", "passTime", "versionLabel", "document", "evidenceRef"].includes(f.validation ?? "")) {
    input.spellcheck = false;
    input.setAttribute("autocorrect", "off");
  }
  if (f.autofill) input.setAttribute("autocomplete", f.autofill);
  if (f.required) input.required = true;
  input.value = state.values[f.id] ?? "";
  const heading = el("div", "mi-field-heading");
  const requirement = el("span", "mi-field-requirement", f.required ? "Required" : "Optional");
  heading.append(label, requirement);
  wrap.append(heading, input);
  guidance(wrap, input, f, idPrefix);
  return wrap;
}

/** The most options a choice draws as radio buttons; with more it is a list to pick from. */
export const MOST_RADIOS = 8;

/**
 * A choice: a group of radio buttons named by the field's label, one for
 * each option, the field's own or else the state's. With no options it is
 * not drawn; with more than MOST_RADIOS it is a select (selectField). The
 * radio buttons' name is the field's id, with the drawing's prefix, so the
 * radio buttons of a preview make no group with the page's.
 */
function choiceField(f: Field, input: RoleInput): HTMLElement | null {
  const { state, idPrefix, pick } = input;
  const options = f.options?.length ? f.options : state.options?.[f.id] ?? [];
  if (!options.length) return null;
  if (options.length > MOST_RADIOS) return selectField(f, options, input);
  const set = el("fieldset", "mi-choice");
  set.append(el("legend", undefined, f.label));
  const box = el("div", "mi-options");
  for (const o of options) {
    const label = el("label", "mi-option");
    const input = el("input");
    input.type = "radio";
    input.name = idPrefix + f.id;
    input.value = o.id;
    input.checked = state.values[f.id] === o.id;
    label.append(input, el("span", undefined, o.label));
    box.append(label);
  }
  set.append(box);
  guidance(set, set, f, idPrefix);
  set.addEventListener("change", () => pick(f));
  return set;
}

/**
 * A long choice: a select in a field, as a text box is, with its label for
 * it, one option for each. It carries the class mi-select for what differs
 * from a text box: its arrow and the room at its end. Its name is the
 * field's id, as a text box's is; its id has the drawing's prefix. It is
 * never required: a choice always holds one of its options, and a required
 * select would take an option of empty id, such as "As the account", for a
 * placeholder and call itself invalid.
 */
function selectField(f: Field, options: readonly { id: string; label: string }[], { state, idPrefix, pick }: RoleInput): HTMLElement {
  const wrap = el("div", "mi-field");
  const label = el("label", undefined, f.label);
  label.htmlFor = idPrefix + f.id;
  const select = el("select", "mi-select");
  select.id = idPrefix + f.id;
  select.name = f.id;
  for (const o of options) {
    const option = el("option", undefined, o.label);
    option.value = o.id;
    select.append(option);
  }
  select.value = state.values[f.id] ?? "";
  if (!options.some((o) => o.id === select.value)) select.selectedIndex = -1;
  select.addEventListener("change", () => pick(f));
  wrap.append(label, select);
  guidance(wrap, select, f, idPrefix);
  return wrap;
}

/** Each field: a text box with its label and hint, or a choice. Its value is what the state holds. */
function fields(input: RoleInput): HTMLElement | null {
  const made = (input.step.fields ?? [])
    .filter(f => !input.state.off?.includes("field." + f.id))
    .map((f) => (f.kind === "choice" ? choiceField(f, input) : textField(f, input)))
    .filter((e): e is HTMLElement => e !== null);
  if (!made.length) return null;
  const box = marked("fields", el("div"));
  box.append(...made);
  return box;
}

/** Each action the state offers as a button. */
function actions({ step, state, press }: RoleInput): HTMLElement | null {
  const offered = (step.actions ?? []).filter((a) => !state.off?.includes(a.id));
  if (!offered.length) return null;
  const box = marked("actions", el("div"));
  for (const a of offered) {
    const b = el("button", "mi-action", a.label);
    b.type = "button";
    b.dataset.action = a.id;
    b.dataset.does = a.does;
    b.dataset.weight = a.weight;
    b.addEventListener("click", () => press(a));
    box.append(b);
  }
  return box;
}

const DRAW: Record<string, (input: RoleInput) => HTMLElement | null> = {
  brand,
  title,
  lead,
  notices,
  fields,
  actions,
  facts,
};

/**
 * The role's element, or null when the step does not use it or this file
 * does not draw it (the collection).
 */
export function drawRole(role: string, input: RoleInput): HTMLElement | null {
  return DRAW[role]?.(input) ?? null;
}
