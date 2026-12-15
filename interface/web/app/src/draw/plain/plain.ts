// The plain way to draw: a view as plain web elements, painted by plain.css
// from the custom properties tokens.ts sets.
import "./plain.css";
import type { Action, View } from "../../view";
import type { FlowState } from "../../state";
import type { Drawing, Mode, WayToDraw } from "../way";
import { FRAME_REGIONS, makeRegions } from "./regions";
import { PLAIN_ROLES, drawRole } from "./roles";
import { setTokens } from "./tokens";

/** The inert drawings mounted on the page so far. */
let inertMounted = 0;

/**
 * Draws the view in the host. The host is given the class mi, data-frame,
 * data-mode, data-step and one data-<option> for each option; destroy takes
 * them off again. A field's text box has the field's id, and its hint the
 * id with "-hint"; an inert drawing puts "mi<n>-" before both, n counting the
 * inert drawings mounted on the page from 1, so several repeat no id.
 */
function mount(
  host: HTMLElement,
  view: View,
  first: FlowState,
  act: (does: string, values: Record<string, string>) => void,
  options: { mode?: Mode; inert?: boolean } = {},
): Drawing {
  const a = view.arrangement;
  const { frame, elements } = makeRegions(a);
  const main = elements.find((e) => e.region === "main")!.element;
  const attributes = ["data-frame", "data-mode", "data-step"];
  const properties = setTokens(host, view);
  host.classList.add("mi");
  host.dataset.frame = a.frame;
  host.dataset.mode = options.mode ?? "auto";
  for (const [name, value] of Object.entries(a.options)) {
    host.dataset[name] = value;
    attributes.push(`data-${name.replace(/[A-Z]/g, (c) => "-" + c.toLowerCase())}`);
  }
  if (options.inert) host.inert = true;
  const idPrefix = options.inert ? `mi${++inertMounted}-` : "";
  host.replaceChildren(frame);

  let state = first;
  let mounted = false;
  let drawn: { step: string; notice?: string; reference?: string } | undefined;

  /** What the person typed in the step's fields, by field id. */
  const values = (): Record<string, string> => {
    const out: Record<string, string> = {};
    for (const input of main.querySelectorAll("input")) out[input.name] = input.value;
    return out;
  };

  const press = (action: Action) => {
    if (action.weight === "primary" && (state.held || state.busy)) return;
    act(action.does, values());
  };

  /** Draws every role of the step again, in its region. */
  const draw = () => {
    const step = view.contents.steps.find((s) => s.id === state.step);
    if (!step) throw new Error(`the screen has no step ${state.step}`);
    for (const { region, holder } of elements) {
      const roles = a.regions[region] ?? [];
      const made = roles.map((role) => drawRole(role, { contents: view.contents, step, state, brand: view.brand, options: a.options, idPrefix, press }));
      holder.replaceChildren(...made.filter((e): e is HTMLElement => e !== null));
    }
  };

  /** Marks busy and held, and puts what the state holds in the fields. */
  const mark = () => {
    host.dataset.step = state.step;
    if (state.busy) main.setAttribute("aria-busy", "true");
    else main.removeAttribute("aria-busy");
    for (const b of main.querySelectorAll<HTMLButtonElement>('button[data-weight="primary"]')) {
      if (state.held || state.busy) b.setAttribute("aria-disabled", "true");
      else b.removeAttribute("aria-disabled");
    }
    for (const input of main.querySelectorAll("input")) {
      const v = state.values[input.name];
      if (v !== undefined && v !== input.value) input.value = v;
    }
  };

  const update = (next: FlowState) => {
    const changed = drawn?.step !== next.step;
    state = next;
    if (changed || drawn?.notice !== next.notice?.id || drawn?.reference !== next.notice?.reference) {
      draw();
      drawn = { step: next.step, notice: next.notice?.id, reference: next.notice?.reference };
    }
    mark();
    if (changed && mounted) {
      host.querySelector<HTMLElement>('[data-role="title"]')?.focus();
    }
  };

  update(first);
  mounted = true;

  return {
    update,
    destroy() {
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
