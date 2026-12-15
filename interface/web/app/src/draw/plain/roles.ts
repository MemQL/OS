// Each role the plain way draws, as one element marked with data-role. A role
// the step does not use gives null and is left out.
import type { Action, Brand, Contents, Options, Step } from "../../view";
import type { FlowState } from "../../state";

/** The roles the plain way draws. */
export const PLAIN_ROLES = ["brand", "title", "lead", "notices", "fields", "actions"] as const;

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

/** The brand: its mark, its name or both, as the option says. Without a mark, the name. */
function brand({ brand, options }: RoleInput): HTMLElement {
  const box = marked("brand", el("div"));
  const show = brand.mark ? options.brand : "name";
  if (show !== "name") {
    const img = el("img", "mi-mark");
    img.src = brand.mark!;
    img.alt = show === "mark" ? brand.name : "";
    box.append(img);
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
    n.append(el("p", "mi-reference", `${contents.words?.reference ?? "Reference"}: ${reference}`));
  }
  box.append(n);
  return box;
}

/** Each field with its label and hint; its value is what the state holds. */
function fields({ step, state, idPrefix }: RoleInput): HTMLElement | null {
  if (!step.fields?.length) return null;
  const box = marked("fields", el("div"));
  for (const f of step.fields) {
    const wrap = el("div", "mi-field");
    const label = el("label", undefined, f.label);
    label.htmlFor = idPrefix + f.id;
    const input = el("input");
    input.id = idPrefix + f.id;
    input.name = f.id;
    input.type = f.kind === "email" ? "email" : "text";
    if (f.kind === "code") {
      input.inputMode = "numeric";
      input.autocomplete = "one-time-code";
    }
    if (f.autofill) input.setAttribute("autocomplete", f.autofill);
    if (f.required) input.required = true;
    input.value = state.values[f.id] ?? "";
    wrap.append(label, input);
    if (f.hint) {
      const hint = el("p", "mi-hint", f.hint);
      hint.id = `${idPrefix}${f.id}-hint`;
      input.setAttribute("aria-describedby", hint.id);
      wrap.append(hint);
    }
    box.append(wrap);
  }
  return box;
}

/** Each action as a button. */
function actions({ step, press }: RoleInput): HTMLElement | null {
  if (!step.actions?.length) return null;
  const box = marked("actions", el("div"));
  for (const a of step.actions) {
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
};

/** The role's element, or null when the step does not use it or the plain way does not draw it. */
export function drawRole(role: string, input: RoleInput): HTMLElement | null {
  return DRAW[role]?.(input) ?? null;
}
