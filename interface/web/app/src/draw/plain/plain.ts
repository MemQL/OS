// The plain way to draw: a view as plain web elements, painted by plain.css
// from the custom properties tokens.ts sets.
import "./plain.css";
import { submission } from "../../flow/forms";
import { showFieldProblems } from "./validation";
import { PIECE_ROLES, type Action, type Field, type Piece, type PieceRole, type Role, type Step, type View } from "../../view";
import type { FlowState } from "../../state";
import type { PieceDrawing, PieceInput } from "../../pieces/types";
import type { Drawing, Mode, Shell, WayToDraw } from "../way";
import { makeList, type List } from "./collection";
import { loadPieces, pieces, reportOnce, type PiecesModule } from "./pieces";
import { FRAME_REGIONS, makeRegions } from "./regions";
import { PLAIN_ROLES, drawRole } from "./roles";
import { wearSkin } from "./skin";
import { framed, surround } from "./surround";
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
  if (e instanceof HTMLTextAreaElement) return `textarea[name=${q(e.name)}]`;
  if (e instanceof HTMLSelectElement) return `select[name=${q(e.name)}]`;
  return null;
}

/** Marks a field's control held, or not: aria-disabled, never disabled, so it keeps the focus. */
function heldMark(control: HTMLElement, held: boolean): void {
  if (held) control.setAttribute("aria-disabled", "true");
  else control.removeAttribute("aria-disabled");
}

/** Whether the role is a piece's. */
function isPiece(role: Role): role is PieceRole {
  return (PIECE_ROLES as readonly Role[]).includes(role);
}

/** A piece of the step drawn: its box and heading, and its kind's drawing once the bundle has come. */
interface Shown {
  role: PieceRole;
  piece: Piece;
  box: HTMLElement;
  /** What the kind puts before every id it writes. */
  prefix: string;
  drawing?: PieceDrawing;
  /** False once the step it was drawn for is gone. */
  live: boolean;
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
 *
 * A piece is a section labelled by its heading, its label as an h2 whose id
 * is the piece's id after the drawing's prefix, then ".heading". Its kind's
 * drawing comes from the pieces' bundle, loaded when a screen first has a
 * piece: until it comes the section is aria-busy and the host carries
 * data-pieces="loading". A kind the bundle lacks, a bundle that failed or a
 * kind that throws leaves the heading, reported once. Within a step a piece
 * is handed new data when its data changed, and nothing else: the kind
 * keeps the focus in it.
 */
function mount(
  host: HTMLElement,
  view: View,
  first: FlowState,
  act: (does: string, values: Record<string, string>, item?: string) => void,
  options: { mode?: Mode; inert?: boolean; keepFocus?: boolean; shell?: Shell } = {},
): Drawing {
  const shell = options.shell;
  const a = shell ? framed(view.arrangement) : view.arrangement;
  const { frame, elements } = makeRegions(a, !!shell);
  const main = elements.find((e) => e.region === "main")!.element;
  const attributes = ["data-frame", "data-mode", "data-step", "data-look", "data-density", "data-area-l", "data-area-d", "data-pieces", "data-shell"];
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
  const around =
    shell &&
    surround(
      shell,
      drawRole("brand", { contents: view.contents, step: view.contents.steps[0]!, state: first, brand: view.brand, options: a.options, idPrefix, press: () => {}, pick: () => {} }),
      frame,
      main,
      idPrefix,
    );
  if (around) host.dataset.shell = "";
  host.replaceChildren(...(around ? around.nodes : [frame]));

  let state = first;
  let drawn: FlowState | undefined;
  /** Each role the arrangement places, with its region's element and its own, if drawn. */
  const placed = new Map<Role, { holder: HTMLElement; roles: Role[]; element: HTMLElement | null }>();
  /** The step's collection, while the step has one. */
  let list: List | undefined;
  /** The step's pieces, by role. */
  const shown = new Map<PieceRole, Shown>();

  /** The elements of the selector that are this drawing's, not a preview's. */
  const own = <E extends Element>(selector: string): E[] =>
    [...host.querySelectorAll<E>(selector)].filter((e) => e.closest(".mi") === host);

  /** The elements of the selector that are the step's own: this drawing's, and in no piece. */
  const stepOwn = <E extends Element>(selector: string): E[] => own<E>(selector).filter((e) => !e.closest(".mi-piece"));

  /** What the person typed in the step's fields, and each choice's pick, by field id. */
  const values = (): Record<string, string> => {
    const out: Record<string, string> = {};
    for (const input of stepOwn<HTMLInputElement | HTMLTextAreaElement>("input, textarea")) {
      if (!(input instanceof HTMLInputElement) || input.type !== "radio") out[input.name] = input.value;
      else if (input.checked) out[input.name.slice(idPrefix.length)] = input.value;
    }
    for (const select of stepOwn<HTMLSelectElement>("select")) if (select.selectedIndex >= 0) out[select.name] = select.value;
    return out;
  };

  const press = (action: Action) => {
    if (options.inert) return;
    if ((state.held || state.busy) && (action.weight === "primary" || action.id === submission(stepOf(state))?.id)) return;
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

  /** Says on the host whether any piece of its waits for the bundle: is still aria-busy. */
  const loadingMark = () => {
    if (own(".mi-piece[aria-busy]").length) host.dataset.pieces = "loading";
    else delete host.dataset.pieces;
  };

  /** What the kind is handed: act goes through the plain way's guard, with what was typed in the step's fields. */
  const inputOf = (slot: Shown): PieceInput => ({
    role: slot.role,
    piece: slot.piece,
    words: view.contents.words ?? {},
    option: a.options[slot.role],
    data: state.pieces?.[slot.role],
    idPrefix: slot.prefix,
    inert: !!options.inert,
    act: options.inert ? () => {} : (does, given, item) => {
      if (!state.held && !state.busy) act(does, { ...given, ...values() }, item);
    },
  });

  /** Puts the kind's drawing under the heading, and tells it it is placed. */
  const fill = (slot: Shown, m: PiecesModule) => {
    slot.box.removeAttribute("aria-busy");
    const kind = m.draw[slot.role];
    // Once for the page's life for each role.
    if (!kind) return reportOnce((pieces.missing[slot.role] ??= new Error(`no kind draws ${slot.role}`)));
    try {
      slot.drawing = kind(inputOf(slot));
      slot.box.append(slot.drawing.element);
    } catch (e) {
      reportOnce(e);
      return;
    }
    slot.drawing.element.dispatchEvent(new Event("mi-placed"));
  };

  /** Draws the piece's kind now if the bundle is here, else when it comes. */
  const start = (slot: Shown) => {
    const m = pieces.loaded;
    if (m) return fill(slot, m);
    loadPieces().then((got) => {
      if (slot.live) fill(slot, got);
    }, (e: unknown) => {
      if (!slot.live) return;
      slot.box.removeAttribute("aria-busy");
      reportOnce(e);
    }).finally(loadingMark);
  };

  /** Takes the step's pieces down; a kind that throws is reported, and the step still changes. */
  const dropPieces = () => {
    for (const slot of shown.values()) {
      slot.live = false;
      try {
        slot.drawing?.destroy();
      } catch (e) {
        reportOnce(e);
      }
    }
    shown.clear();
  };

  /** The piece's box and heading; its kind's drawing comes once the box is in the page. */
  const makePiece = (role: PieceRole, step: Step): HTMLElement | null => {
    const piece = step[role];
    if (!piece) return null;
    const prefix = `${idPrefix}${piece.id}.`;
    const box = document.createElement("section");
    const heading = document.createElement("h2");
    box.className = "mi-piece";
    box.dataset.role = role;
    box.ariaBusy = "true";
    box.setAttribute("aria-labelledby", (heading.id = `${prefix}heading`));
    heading.className = "mi-piece-heading";
    heading.textContent = piece.label;
    box.append(heading);
    shown.set(role, { role, piece, box, prefix, live: true });
    return box;
  };

  /** The role's element at the state; the collection's is kept in list. */
  const make = (role: Role, at: FlowState): HTMLElement | null => {
    const step = stepOf(at);
    if (isPiece(role)) return makePiece(role, step);
    if (role === "collection") {
      if (!step.collection || at.off?.includes("collection." + step.collection.id)) return null;
      list = makeList(step.collection, pressItem, (h, shown) =>
        plain.mount(h, shown.view, shown.state, () => {}, { mode: shown.mode, inert: true, shell: shown.shell }));
      list.update(at.items ?? []);
      return list.element;
    }
    return drawRole(role, { contents: view.contents, step, state: at, brand: view.brand, options: a.options, idPrefix, press, pick });
  };

  /** Draws every role of the step again, in its region. */
  const drawAll = () => {
    list?.destroy();
    list = undefined;
    dropPieces();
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
    for (const slot of shown.values()) start(slot);
    loadingMark();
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
    const submit = submission(stepOf(state));
    for (const b of stepOwn<HTMLButtonElement>('button[data-action], button[data-item-action]')) {
      if (b.dataset.weight !== "primary" && !b.dataset.itemAction && b.dataset.action !== submit?.id) continue;
      if (state.held || state.busy) b.setAttribute("aria-disabled", "true");
      else b.removeAttribute("aria-disabled");
    }
    for (const input of stepOwn<HTMLInputElement | HTMLTextAreaElement>("input, textarea")) {
      if (input instanceof HTMLInputElement && input.type === "radio") {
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
    for (const select of stepOwn<HTMLSelectElement>("select")) {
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
      const visibleFields = (s: FlowState) => (s.off ?? []).filter(id=>id.startsWith("field.")).join(" ");
      if (visibleFields(before) !== visibleFields(next) || JSON.stringify(before.options ?? {}) !== JSON.stringify(next.options ?? {})) {
        // What was typed and not yet in the state stays in the fields.
        redraw("fields", { ...next, values: { ...values(), ...next.values } });
      }
      if (before.items !== next.items) list?.update(next.items ?? []);
      for (const slot of shown.values()) {
        const was = before.pieces?.[slot.role];
        const now = next.pieces?.[slot.role];
        // The same value, or the same JSON, is no change.
        if (!slot.drawing || was === now || JSON.stringify(was) === JSON.stringify(now)) continue;
        try {
          slot.drawing.update(now);
        } catch (e) {
          reportOnce(e);
        }
      }
    }
    drawn = next;
    mark();
    const title = () => own<HTMLElement>('[data-role="title"]')[0];
    if (!before || changed) around?.say(title()?.textContent ?? "");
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

  const enter = (e: KeyboardEvent) => {
    if (e.key !== "Enter" || e.defaultPrevented || e.isComposing || e.repeat || e.altKey || e.ctrlKey || e.metaKey || e.shiftKey) return;
    if (!(e.target instanceof HTMLInputElement) || e.target.type === "radio" || !stepOwn<HTMLInputElement>(".mi-field input").includes(e.target)) return;
    const submit = submission(stepOf(state));
    const button = stepOwn<HTMLButtonElement>('button[data-action]').find(b => b.dataset.action === submit?.id);
    if (!button) return;
    e.preventDefault();
    button.click();
  };
  if (!options.inert) host.addEventListener("keydown", enter);
  update(first);
  if (replaces && !options.keepFocus) own<HTMLElement>('[data-role="title"]')[0]?.focus();

  return {
    update,
    values,
    fieldErrors(issues) {
      showFieldProblems(stepOf(state).fields ?? [], stepOwn<HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement>("input, textarea, select"), idPrefix, issues);
    },
    surround: around && around.fill,
    destroy() {
      around?.destroy();
      host.removeEventListener("keydown", enter);
      list?.destroy();
      list = undefined;
      dropPieces();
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
