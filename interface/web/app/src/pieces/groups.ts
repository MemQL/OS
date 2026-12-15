// Groups: people and the groups they are in, as a board to drag people
// across, as panes to tick who is in a chosen group, or as a table with a
// picker for each person. A move is reported to the flow, never made here:
// every control shows what the data holds, and a person is drawn in their new
// place when the flow hands back the new data. The focus then follows them,
// and a live region says their name and their group's.
import "./groups.css";
import { el, picture, svg } from "./dom";
import { empty } from "./plainform";
import type { DrawPiece, PieceInput } from "./types";

interface Person {
  id: string;
  name: string;
  detail: string;
}

interface Group {
  id: string;
  name: string;
  members: string[];
}

interface Groups {
  people: Person[];
  groups: Group[];
  /** Each person's group by their id; a person in none is not in it. */
  of: Map<string, string>;
}

/** The type a person is dragged as: this piece's own, so nothing else dragged is taken. */
const DRAGGED = "application/x-mi-groups-person";

const isObject = (v: unknown): v is Record<string, unknown> => typeof v === "object" && v !== null && !Array.isArray(v);
const isText = (v: unknown): v is string => typeof v === "string" && v !== "";

/**
 * The groups, read defensively: null when they cannot be read. People and
 * groups share one space of ids; each member is one of the people, in one
 * group at most.
 */
function read(data: unknown): Groups | null {
  if (!isObject(data) || !Array.isArray(data.people) || !Array.isArray(data.groups)) return null;
  if (!data.people.length || !data.groups.length) return null;
  const ids = new Set<string>();
  const people: Person[] = [];
  for (const p of data.people) {
    if (!isObject(p) || !isText(p.id) || !isText(p.name) || ids.has(p.id)) return null;
    if (p.detail !== undefined && typeof p.detail !== "string") return null;
    ids.add(p.id);
    people.push({ id: p.id, name: p.name, detail: p.detail ?? "" });
  }
  const of = new Map<string, string>();
  const groups: Group[] = [];
  for (const g of data.groups) {
    if (!isObject(g) || !isText(g.id) || !isText(g.name) || ids.has(g.id)) return null;
    ids.add(g.id);
    const members = g.members ?? [];
    if (!Array.isArray(members)) return null;
    for (const m of members) {
      if (typeof m !== "string" || of.has(m) || !people.some((p) => p.id === m)) return null;
      of.set(m, g.id);
    }
    groups.push({ id: g.id, name: g.name, members: [...(members as string[])] });
  }
  return { people, groups, of };
}

/** A person's icon in their group's series colour, or lineStrong in none: a mark, hidden from a screen reader. */
function icon(series: number): SVGSVGElement {
  const p = picture(24, 24, "mi-person-icon");
  p.classList.add(series < 0 ? "mi-ungrouped" : `mi-series${(series % 8) + 1}`);
  p.append(
    svg("circle", { cx: 12, cy: 7.5, r: 4.5, "data-mark": "person" }),
    svg("path", { d: "M3.5 21.5a8.5 8.5 0 0 1 17 0z", "data-mark": "person" }),
  );
  return p;
}

/** The person's name and detail. */
function about(p: Person, name: HTMLElement = el("span", "mi-person-name", p.name)): HTMLElement {
  const text = el("span", "mi-person-text");
  text.append(name);
  if (p.detail) text.append(el("span", "mi-person-detail", p.detail));
  return text;
}

export const groups: DrawPiece = (input: PieceInput) => {
  const { piece, words, idPrefix, inert } = input;
  const way = input.option === "panes" || input.option === "table" ? input.option : "board";
  const none = words.none ?? "";
  const groupWord = words.group ?? "";
  const root = el("div", "mi-groups");
  // Present from the first drawing, empty, so a screen reader hears what it says later.
  const spoken = el("p", "mi-spoken");
  spoken.setAttribute("aria-live", "polite");
  let data = read(input.data);
  /** The panes' chosen group: the drawing's own, kept from one state to the next. */
  let chosen = "";
  /** The person dragged from this drawing, while a drag is on. */
  let dragging = "";
  /** Each control drawn, by what it moves: "pick" or "tick" and a person's id, or "choose" and a group's. */
  let controls = new Map<string, HTMLSelectElement | HTMLInputElement>();
  const keys = new WeakMap<Element, string>();
  const keep = (key: string, control: HTMLSelectElement | HTMLInputElement) => {
    controls.set(key, control);
    keys.set(control, key);
  };

  const groupOf = (person: string) => data?.of.get(person) ?? "";
  const nameOf = (d: Groups, group: string) => d.groups.find((g) => g.id === group)?.name ?? none;

  /** Reports the move of the person into the group ("" for none), unless they are in it already. */
  const move = (person: string, to: string) => {
    if (!data || !piece.does || !data.people.some((p) => p.id === person) || groupOf(person) === to) return;
    input.act(piece.does, { [piece.id]: to }, person);
  };

  /** Puts what the data holds back in every control: a move shows once the data does. */
  const sync = () => {
    for (const [key, control] of controls) {
      const [kind, id] = [key.slice(0, 4), key.slice(5)];
      if (kind === "pick") control.value = groupOf(id);
      if (kind === "tick") (control as HTMLInputElement).checked = groupOf(id) === chosen;
    }
  };

  /** The person's picker: every group and none, theirs chosen; with the word group shown over it on the board. */
  const picker = (p: Person, n: number, shown: boolean): HTMLElement => {
    const field = el("div", "mi-field");
    const select = el("select", "mi-select");
    select.id = `${idPrefix}pick-${n}`;
    select.setAttribute("aria-label", `${groupWord}: ${p.name}`);
    const choices: [string, string][] = [["", none], ...data!.groups.map((g): [string, string] => [g.id, g.name])];
    for (const [id, name] of choices) {
      const option = el("option", undefined, name);
      option.value = id;
      select.append(option);
    }
    select.value = groupOf(p.id);
    if (shown) {
      const label = el("label", undefined, groupWord);
      label.htmlFor = select.id;
      field.append(label);
    }
    field.append(select);
    keep(`pick:${p.id}`, select);
    if (!inert) {
      select.addEventListener("change", () => {
        move(p.id, select.value);
        sync();
      });
    }
    return field;
  };

  /** A person's card on the board: their icon, name and detail to drag by, and their picker. */
  const card = (p: Person, n: number, series: number): HTMLElement => {
    const li = el("li", "mi-person");
    const who = el("div", "mi-person-who");
    who.append(icon(series), about(p));
    li.append(who, picker(p, n, true));
    if (!inert) {
      who.draggable = true;
      who.addEventListener("dragstart", (e) => {
        if (!e.dataTransfer) return;
        e.dataTransfer.setData(DRAGGED, p.id);
        e.dataTransfer.effectAllowed = "move";
        const r = li.getBoundingClientRect();
        e.dataTransfer.setDragImage(li, e.clientX - r.left, e.clientY - r.top);
        dragging = p.id;
        // Faded once the browser has its picture of the card to drag.
        requestAnimationFrame(() => li.toggleAttribute("data-dragging", dragging === p.id));
      });
      who.addEventListener("dragend", () => {
        dragging = "";
        li.removeAttribute("data-dragging");
        for (const b of root.querySelectorAll(".mi-group[data-over]")) b.removeAttribute("data-over");
      });
    }
    return li;
  };

  /** The board: a box for no group, then one for each group, each person's card in the box of their group. */
  const board = (d: Groups): HTMLElement => {
    const out = el("div", "mi-groups-board");
    const place = new Map<HTMLElement, string>();
    const index = new Map(d.people.map((p, n) => [p.id, n]));
    const boxes: [string, string, string[]][] = [
      ["", none, d.people.filter((p) => !d.of.has(p.id)).map((p) => p.id)],
      ...d.groups.map((g): [string, string, string[]] => [g.id, g.name, g.members]),
    ];
    boxes.forEach(([id, name, members], i) => {
      const box = el("section", id ? "mi-group" : "mi-group mi-group-none");
      const heading = el("h3", "mi-group-heading");
      heading.append(el("span", "mi-group-name", name), el("span", "mi-group-count", String(members.length)));
      const list = el("ul", "mi-group-people");
      for (const m of members) list.append(card(d.people[index.get(m)!]!, index.get(m)!, i - 1));
      box.append(heading, list);
      place.set(box, id);
      out.append(box);
    });
    if (inert) return out;
    const boxAt = (t: EventTarget | null) => (t instanceof Element ? t.closest<HTMLElement>(".mi-group") : null);
    const ours = (e: DragEvent) => dragging !== "" && !!e.dataTransfer && [...e.dataTransfer.types].includes(DRAGGED);
    const mark = (box: HTMLElement | null) => {
      for (const b of place.keys()) b.toggleAttribute("data-over", b === box);
    };
    const over = (e: DragEvent) => {
      const box = boxAt(e.target);
      if (!box || !place.has(box) || !ours(e)) return;
      e.preventDefault();
      e.dataTransfer!.dropEffect = "move";
      mark(box);
    };
    out.addEventListener("dragenter", over);
    out.addEventListener("dragover", over);
    out.addEventListener("dragleave", (e) => {
      const box = boxAt(e.target);
      if (box && !(e.relatedTarget instanceof Node && box.contains(e.relatedTarget))) box.removeAttribute("data-over");
    });
    out.addEventListener("drop", (e) => {
      const box = boxAt(e.target);
      mark(null);
      if (!box || !place.has(box) || !ours(e)) return;
      e.preventDefault();
      const person = e.dataTransfer!.getData(DRAGGED);
      if (person === dragging) move(person, place.get(box)!);
      sync();
    });
    return out;
  };

  /** The panes: a choice of group, and beside it everyone with a tick box, ticked when in the chosen group. */
  const panes = (d: Groups): HTMLElement => {
    const out = el("div", "mi-groups-panes");
    if (!d.groups.some((g) => g.id === chosen)) chosen = d.groups[0]!.id;
    const choice = el("fieldset", "mi-choice");
    const options = el("div", "mi-options");
    for (const g of d.groups) {
      const label = el("label", "mi-option");
      const radio = el("input");
      radio.type = "radio";
      radio.name = `${idPrefix}group`;
      radio.value = g.id;
      radio.checked = g.id === chosen;
      label.append(radio, el("span", undefined, g.name));
      options.append(label);
      keep(`choose:${g.id}`, radio);
      if (!inert) {
        radio.addEventListener("change", () => {
          if (!radio.checked) return;
          chosen = g.id;
          redraw();
        });
      }
    }
    choice.append(el("legend", undefined, groupWord), options);
    const ticks = el("fieldset", "mi-members");
    ticks.append(el("legend", undefined, nameOf(d, chosen)));
    const list = el("ul", "mi-member-list");
    d.people.forEach((p, n) => {
      const row = el("li", "mi-member-row");
      const box = el("input", "mi-tick-box");
      box.type = "checkbox";
      box.id = `${idPrefix}tick-${n}`;
      box.checked = groupOf(p.id) === chosen;
      const name = el("label", "mi-person-name", p.name);
      name.htmlFor = box.id;
      const text = about(p, name);
      const tags = el("p", "mi-tags");
      const tag = el("span", "mi-tag", nameOf(d, groupOf(p.id)));
      tag.id = `${idPrefix}in-${n}`;
      tags.append(tag);
      const detail = text.querySelector(".mi-person-detail");
      if (detail) detail.id = `${idPrefix}detail-${n}`;
      box.setAttribute("aria-describedby", detail ? `${detail.id} ${tag.id}` : tag.id);
      const group = d.groups.findIndex((g) => g.id === groupOf(p.id));
      row.append(box, icon(group), text, tags);
      list.append(row);
      keep(`tick:${p.id}`, box);
      if (!inert) {
        box.addEventListener("change", () => {
          move(p.id, box.checked ? chosen : "");
          sync();
        });
      }
    });
    ticks.append(list);
    out.append(choice, ticks);
    return out;
  };

  /** The table: a row a person, their name and detail, then their picker. */
  const table = (d: Groups): HTMLElement => {
    const t = el("table", "mi-table mi-groups-table");
    const head = el("tr");
    for (const word of [words.person ?? "", groupWord]) {
      const th = el("th", undefined, word);
      th.scope = "col";
      head.append(th);
    }
    t.append(el("thead"), el("tbody"));
    t.tHead!.append(head);
    d.people.forEach((p, n) => {
      const row = el("tr");
      const who = el("th");
      who.scope = "row";
      const name = el("span", "mi-cell-value");
      name.append(about(p));
      who.append(el("span", "mi-cell-name", words.person ?? ""), name);
      const cell = el("td");
      const value = el("div", "mi-cell-value");
      value.append(picker(p, n, false));
      cell.append(el("span", "mi-cell-name", groupWord), value);
      row.append(who, cell);
      t.tBodies[0]!.append(row);
    });
    return t;
  };

  let shown: HTMLElement = el("div");
  /** Draws the data in the way, in place of what was drawn; the focus stays on the same control of the same person, if it had it. */
  const redraw = () => {
    const active = document.activeElement;
    const key = active && root.contains(active) ? keys.get(active) : undefined;
    controls = new Map();
    dragging = "";
    const next = !data ? empty(piece.empty) : way === "panes" ? panes(data) : way === "table" ? table(data) : board(data);
    shown.replaceWith(next);
    shown = next;
    if (key) controls.get(key)?.focus();
  };

  root.append(shown, spoken);
  redraw();

  return {
    element: root,
    update(next) {
      const before = data;
      data = read(next);
      redraw();
      // Each person the new data moves, with the name of their group now: data only, no word of the drawing's own.
      const after = data;
      if (!before || !after) return;
      spoken.textContent = after.people
        .filter((p) => before.people.some((q) => q.id === p.id) && (before.of.get(p.id) ?? "") !== (after.of.get(p.id) ?? ""))
        .map((p) => `${p.name}, ${nameOf(after, after.of.get(p.id) ?? "")}`)
        .join(". ");
    },
    destroy() {
      root.replaceChildren();
    },
  };
};
