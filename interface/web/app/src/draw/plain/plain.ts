// The plain way to draw: a view as plain web elements, painted by plain.css
// from the custom properties tokens.ts sets.
import "./plain.css";
import type { Action, Field, Role, View } from "../../view";
import type { FlowState } from "../../state";
import type { Drawing, Mode, WayToDraw } from "../way";
import { makeList, type List } from "./collection";
import { FRAME_REGIONS, makeRegions } from "./regions";
import { PLAIN_ROLES, drawRole } from "./roles";
import { wearSkin } from "./skin";
import { brandArea, setTokens } from "./tokens";

/** The inert drawings mounted on the page so far. */
let inertMounted = 0;

/** The hosts a drawing a person can use has been mounted in: a later one there takes another's place. */
const hosted = new WeakSet<HTMLElement>();

/**
 * A selector that finds the control again once it is drawn anew: an action,
 * an item's action, a radio button, a text box or a select. null for
 * anything else.
 */
function focusKey(e: Element): string | null {
  if (!(e instanceof HTMLElement)) return null;
  const q = (s: string) => `"${CSS.escape(s)}"`;
  const item = e.closest<HTMLElement>("li[data-item]");
  if (e.dataset.itemAction && item) return `li[data-item=${q(item.dataset.item!)}] [data-item-action=${q(e.dataset.itemAction)}]`;
  if (e.dataset.action) return `[data-action=${q(e.dataset.action)}]`;
  if (e instanceof HTMLInputElement) {
    return e.type === "radio" ? `input[name=${q(e.name)}][value=${q(e.value)}]` : `input[name=${q(e.name)}]`;
  }
  if (e instanceof HTMLSelectElement) return `select[name=${q(e.name)}]`;
  return null;
}

/** Marks a field's control held, or not: aria-disabled, never disabled, so it keeps the focus. */
function heldMark(control: HTMLElement, held: boolean): void {
  if (held) control.setAttribute("aria-disabled", "true");
  else control.removeAttribute("aria-disabled");
}

/** Whether the two records hold the same values. */
function sameRecord(a: Record<string, string> = {}, b: Record<string, string> = {}): boolean {
  const keys = Object.keys(a);
  return keys.length === Object.keys(b).length && keys.every((k) => a[k] === b[k]);
}

/**
 * Draws the view in the host. The host is given the class mi, data-frame,
 * data-mode, data-step, data-look, data-density from the view's room,
 * data-area-l and data-area-d, whether the brand's large area is dark or
 * light in each mode, and one data-<option> for each option; destroy takes
 * them off again. The look's skin, when it has one, is linked and not waited
 * for: it applies when it arrives. A field's text box has the field's id, and
 * its hint the id with "-hint"; an inert drawing puts "mi<n>-" before both,
 * and before the name of a choice's radio buttons, n counting the inert
 * drawings mounted on the page from 1, so several repeat no id and share no
 * group.
 *
 * Within one step, a change of the notice, the facts, the options, the
 * items or the actions not offered draws again only the role it changes, and focus stays on the control
 * that has it; when that control is no longer drawn, focus goes to its item's
 * first action still drawn, else to the list, and for a control of no item to
 * the title. A radio button with the focus is the checked one of its group.
 * The controls of a field the state holds are marked aria-disabled, and keep
 * the focus; a pick in one is put back and not reported. A change of step, or a drawing that takes the place of another in the
 * host, moves the focus to the title, unless keepFocus. An item's preview is
 * drawn with this same way, inert.
 */
function mount(
  host: HTMLElement,
  view: View,
  first: FlowState,
  act: (does: string, values: Record<string, string>, item?: string) => void,
  options: { mode?: Mode; inert?: boolean; keepFocus?: boolean } = {},
): Drawing {
  const a = view.arrangement;
  const { frame, elements } = makeRegions(a);
  const main = elements.find((e) => e.region === "main")!.element;
  const attributes = ["data-frame", "data-mode", "data-step", "data-look", "data-density", "data-area-l", "data-area-d"];
  const properties = setTokens(host, view);
  host.dataset.areaL = brandArea(view.colours.light);
  host.dataset.areaD = brandArea(view.colours.dark);
  void wearSkin(view.look);
  host.classList.add("mi");
  host.dataset.look = view.look.id;
  host.dataset.frame = a.frame;
  host.dataset.mode = options.mode ?? "auto";
  host.dataset.density = view.density;
  for (const [name, value] of Object.entries(a.options)) {
    host.dataset[name] = value;
    attributes.push(`data-${name.replace(/[A-Z]/g, (c) => "-" + c.toLowerCase())}`);
  }
  if (options.inert) host.inert = true;
  const replaces = !options.inert && hosted.has(host);
  if (!options.inert) hosted.add(host);
  const idPrefix = options.inert ? `mi${++inertMounted}-` : "";
  host.replaceChildren(frame);

  let state = first;
  let drawn: FlowState | undefined;
  /** Each role the arrangement places, with its region's element and its own, if drawn. */
  const placed = new Map<Role, { holder: HTMLElement; roles: Role[]; element: HTMLElement | null }>();
  /** The step's collection, while the step has one. */
  let list: List | undefined;

  /** The elements of the selector that are this drawing's, not a preview's. */
  const own = <E extends Element>(selector: string): E[] =>
    [...host.querySelectorAll<E>(selector)].filter((e) => e.closest(".mi") === host);

  /** What the person typed in the step's fields, and each choice's pick, by field id. */
  const values = (): Record<string, string> => {
    const out: Record<string, string> = {};
    for (const input of own<HTMLInputElement>("input")) {
      if (input.type !== "radio") out[input.name] = input.value;
      else if (input.checked) out[input.name.slice(idPrefix.length)] = input.value;
    }
    for (const select of own<HTMLSelectElement>("select")) out[select.name] = select.value;
    return out;
  };

  const press = (action: Action) => {
    if (action.weight === "primary" && (state.held || state.busy)) return;
    act(action.does, values());
  };

  const pressItem = (action: Action, item: string) => {
    if (state.held || state.busy) return;
    act(action.does, values(), item);
  };

  /** A pick in a held field is put back and not reported. */
  const pick = (field: Field) => {
    if (state.heldFields?.includes(field.id)) return mark();
    if (field.does) act(field.does, values());
  };

  const stepOf = (s: FlowState) => {
    const step = view.contents.steps.find((x) => x.id === s.step);
    if (!step) throw new Error(`the screen has no step ${s.step}`);
    return step;
  };

  /** The role's element at the state; the collection's is kept in list. */
  const make = (role: Role, at: FlowState): HTMLElement | null => {
    const step = stepOf(at);
    if (role === "collection") {
      if (!step.collection) return null;
      list = makeList(step.collection, pressItem, (h, shown) =>
        plain.mount(h, shown.view, shown.state, () => {}, { mode: shown.mode, inert: true }));
      list.update(at.items ?? []);
      return list.element;
    }
    return drawRole(role, { contents: view.contents, step, state: at, brand: view.brand, options: a.options, idPrefix, press, pick });
  };

  /** Draws every role of the step again, in its region. */
  const drawAll = () => {
    list?.destroy();
    list = undefined;
    placed.clear();
    for (const { region, holder } of elements) {
      const roles = (a.regions[region] ?? []) as Role[];
      const made: HTMLElement[] = [];
      for (const role of roles) {
        const element = make(role, state);
        placed.set(role, { holder, roles, element });
        if (element) made.push(element);
      }
      holder.replaceChildren(...made);
    }
  };

  /** Draws the role again in its place, at the state. */
  const redraw = (role: Role, at: FlowState) => {
    const slot = placed.get(role);
    if (!slot) return;
    const element = make(role, at);
    if (slot.element && element) slot.element.replaceWith(element);
    else if (slot.element) slot.element.remove();
    else if (element) {
      const after = slot.roles.slice(slot.roles.indexOf(role) + 1).map((r) => placed.get(r)?.element).find((e) => e);
      slot.holder.insertBefore(element, after ?? null);
    }
    slot.element = element;
  };

  /** Marks busy and held, the fields held too, and puts what the state holds in the fields. */
  const mark = () => {
    const held = (name: string) => state.heldFields?.includes(name) ?? false;
    host.dataset.step = state.step;
    if (state.busy) main.setAttribute("aria-busy", "true");
    else main.removeAttribute("aria-busy");
    for (const b of own<HTMLButtonElement>('button[data-weight="primary"], button[data-item-action]')) {
      if (state.held || state.busy) b.setAttribute("aria-disabled", "true");
      else b.removeAttribute("aria-disabled");
    }
    for (const input of own<HTMLInputElement>("input")) {
      if (input.type === "radio") {
        const name = input.name.slice(idPrefix.length);
        const v = state.values[name];
        if (v !== undefined) input.checked = v === input.value;
        heldMark(input, held(name));
        continue;
      }
      const v = state.values[input.name];
      if (v !== undefined && v !== input.value) input.value = v;
      heldMark(input, held(input.name));
    }
    for (const select of own<HTMLSelectElement>("select")) {
      const v = state.values[select.name];
      if (v !== undefined && v !== select.value) {
        select.value = v;
        if (select.value !== v) select.selectedIndex = -1;
      }
      heldMark(select, held(select.name));
    }
  };

  const update = (next: FlowState) => {
    const before = drawn;
    const changed = before?.step !== next.step;
    const active = document.activeElement;
    const mine = active && host.contains(active) && active.closest(".mi") === host ? active : null;
    const key = mine ? focusKey(mine) : null;
    const item = mine?.closest<HTMLElement>("li[data-item]")?.dataset.item;
    state = next;
    if (!before || changed) {
      drawAll();
    } else {
      if (before.notice?.id !== next.notice?.id || before.notice?.reference !== next.notice?.reference) {
        redraw("notices", next);
      }
      if (!sameRecord(before.facts, next.facts)) redraw("facts", next);
      if ((before.off ?? []).join("\n") !== (next.off ?? []).join("\n")) redraw("actions", next);
      if (JSON.stringify(before.options ?? {}) !== JSON.stringify(next.options ?? {})) {
        // What was typed and not yet in the state stays in the fields.
        redraw("fields", { ...next, values: { ...values(), ...next.values } });
      }
      if (before.items !== next.items) list?.update(next.items ?? []);
    }
    drawn = next;
    mark();
    const title = () => own<HTMLElement>('[data-role="title"]')[0];
    if (changed && before) {
      title()?.focus();
    } else if (key && before && !host.contains(document.activeElement)) {
      const q = item === undefined ? "" : `li[data-item="${CSS.escape(item)}"]`;
      const again = own<HTMLElement>(key)[0] ?? (q ? own<HTMLElement>(`${q} [data-item-action]`)[0] : undefined);
      const fallback = item === undefined ? title() : list?.element;
      (again ?? fallback)?.focus();
    }
    const radio = document.activeElement;
    if (radio instanceof HTMLInputElement && radio.type === "radio" && !radio.checked && radio.closest(".mi") === host) {
      own<HTMLInputElement>(`input[name="${CSS.escape(radio.name)}"]:checked`)[0]?.focus();
    }
  };

  update(first);
  if (replaces && !options.keepFocus) own<HTMLElement>('[data-role="title"]')[0]?.focus();

  return {
    update,
    destroy() {
      list?.destroy();
      list = undefined;
      host.replaceChildren();
      host.classList.remove("mi");
      if (host.classList.length === 0) host.removeAttribute("class");
      for (const name of attributes) host.removeAttribute(name);
      for (const p of properties) host.style.removeProperty(p);
      if (options.inert) host.inert = false;
    },
  };
}

export const plain: WayToDraw = {
  id: "plain",
  roles: PLAIN_ROLES,
  frames: Object.keys(FRAME_REGIONS),
  canRun: () => true,
  mount,
};
