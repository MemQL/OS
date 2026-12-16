// The groups piece: people and the groups they are in, as a board, panes or
// a table. A move is reported to a stand-in flow, which answers it with new
// data; the drawing moves no one until the data does.
import { test, ok, same } from "./harness";
import { drawAt, exampleState, noSideways, parts, piecesSettled, targets, unstage, viewWith, type ExampleKind, type LookId } from "./fixtures";
import { contrastFindings, fitFindings, focusFindings, glareFindings, markFindings } from "./measure";
import { table } from "../src/pieces/plainform";
import { wearSkin } from "../src/draw/plain/skin";
import type { View } from "../src/view";
import type { FlowState } from "../src/state";

interface Person { id: string; name: string; detail?: string }
interface Group { id: string; name: string; members: string[] }
interface Groups { people: Person[]; groups: Group[] }

const WAYS = ["board", "panes", "table"] as const;
type Way = (typeof WAYS)[number];

const kind = (): ExampleKind => {
  const k = parts.examples.find((x) => x.id === "groups");
  if (!k) throw new Error("no example groups in parts.json");
  return k;
};

/** The step's piece: its id, label, empty sentence and what a move does. */
const piece = () => kind().contents.steps.find((s) => s.id === kind().state.step)!.groups!;

/** The sample's data, a fresh copy. */
const sample = (): Groups => JSON.parse(JSON.stringify((kind().state as FlowState).pieces!.groups)) as Groups;

/** The example in the way, in the look. */
function groupsView(way: Way, look: LookId = "quiet"): View {
  const k = kind();
  const w = k.ways.find((x) => x.id === way)!;
  return viewWith(w.arrangement, w.id, look, "neutral", `example groups ${way}`, "normal", k.contents);
}

/** The state with the data given, or the sample's, and anything else changed. */
function stateWith(data?: unknown, change: Partial<FlowState> = {}): FlowState {
  const s = exampleState(kind());
  return { ...(data === undefined ? s : { ...s, pieces: { groups: data } }), ...change };
}

/** The data with the person moved into the group, at the end of its members, or into none for "". */
function moved(data: Groups, person: string, to: string): Groups {
  const next = JSON.parse(JSON.stringify(data)) as Groups;
  for (const g of next.groups) g.members = g.members.filter((m) => m !== person);
  if (to) next.groups.find((g) => g.id === to)!.members.push(person);
  return next;
}

/**
 * Draws the example in the way at the width, beside a stand-in flow: answer
 * takes the last move reported, moves the person in the flow's data and
 * hands the drawing the new data, as a flow does.
 */
function drawGroups(way: Way, width: number, data?: Groups, options: { inert?: boolean; state?: Partial<FlowState>; look?: LookId } = {}) {
  let now = data ?? sample();
  const drawn = drawAt(groupsView(way, options.look), stateWith(now, options.state), width, { inert: options.inert });
  const box = drawn.host.querySelector<HTMLElement>('.mi-piece[data-role="groups"]');
  ok(box, `${way}: no groups piece`);
  const answer = () => {
    const last = drawn.acts.at(-1);
    ok(last, `${way}: no move to answer`);
    now = moved(now, last.item!, last.values[piece().id]!);
    drawn.drawing.update(stateWith(now, options.state));
  };
  return { ...drawn, box, answer, data: (): Groups => JSON.parse(JSON.stringify(now)) };
}

const texts = (root: ParentNode, selector: string) => [...root.querySelectorAll(selector)].map((e) => e.textContent ?? "");

/** The board's boxes, in order. */
const boxes = (root: ParentNode) => [...root.querySelectorAll<HTMLElement>(".mi-group")];
/** The board's box of the group of the name ("No group" for none). */
const boxNamed = (root: ParentNode, name: string) => {
  const b = boxes(root).find((x) => x.querySelector(".mi-group-name")?.textContent === name);
  ok(b, `no box ${name}`);
  return b;
};
/** The board's card of the person of the name. */
const cardOf = (root: ParentNode, name: string) => {
  const c = [...root.querySelectorAll<HTMLElement>(".mi-person")].find((x) => x.querySelector(".mi-person-name")?.textContent === name);
  ok(c, `no card ${name}`);
  return c;
};
/** The name of the box the card is in. */
const boxOfCard = (card: HTMLElement) => card.closest(".mi-group")?.querySelector(".mi-group-name")?.textContent;
/** The person's picker, on the board or in the table. */
const pickerOf = (root: ParentNode, name: string) => {
  const s = [...root.querySelectorAll<HTMLSelectElement>("select")].find((x) => x.getAttribute("aria-label") === `Group: ${name}`);
  ok(s, `no picker for ${name}`);
  return s;
};
/** The person's tick box in the panes. */
const tickOf = (root: ParentNode, name: string) => {
  const t = [...root.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')].find((x) => x.labels?.[0]?.textContent === name);
  ok(t, `no tick box for ${name}`);
  return t;
};
/** The panes' radio button of the group of the name. */
const radioOf = (root: ParentNode, name: string) => {
  const r = [...root.querySelectorAll<HTMLInputElement>('input[type="radio"]')].find((x) => x.closest("label")?.textContent === name);
  ok(r, `no radio button ${name}`);
  return r;
};
/** The names of the people ticked in the panes, in order. */
const ticked = (root: ParentNode) => [...root.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')].filter((x) => x.checked).map((x) => x.labels?.[0]?.textContent);
/** What the live region says. */
const spoken = (root: HTMLElement) => {
  const live = root.querySelector('[aria-live="polite"]');
  ok(live, "no polite live region in the piece");
  return live.textContent;
};

/** Picks the value in the select as a person does: its value, then the change. */
function pick(select: HTMLSelectElement, value: string): void {
  select.value = value;
  select.dispatchEvent(new Event("input", { bubbles: true }));
  select.dispatchEvent(new Event("change", { bubbles: true }));
}

/** Starts a drag of the card, as a pointer does: the drawing writes what it drags. */
function dragStart(card: HTMLElement): { data: DataTransfer; handle: HTMLElement } {
  const data = new DataTransfer();
  const handle = card.querySelector<HTMLElement>('[draggable="true"]');
  ok(handle, "nothing on the card is draggable");
  handle.dispatchEvent(new DragEvent("dragstart", { bubbles: true, cancelable: true, dataTransfer: data }));
  return { data, handle };
}

/** Fires a drag event at the element, with the data dragged. */
function dragEvent(type: string, at: Element, data: DataTransfer, relatedTarget: EventTarget | null = null): DragEvent {
  const e = new DragEvent(type, { bubbles: true, cancelable: true, dataTransfer: data, relatedTarget });
  at.dispatchEvent(e);
  return e;
}

/** Drags the card onto the box and drops it there. */
function dropOn(card: HTMLElement, box: HTMLElement): void {
  const { data, handle } = dragStart(card);
  dragEvent("dragenter", box, data);
  dragEvent("dragover", box, data);
  dragEvent("drop", box, data);
  dragEvent("dragend", handle, data);
}

/** The colour the palette's name has in the piece, as the page computes it. */
function colour(box: HTMLElement, name: string): string {
  const probe = document.createElement("span");
  probe.style.setProperty("color", `var(--mi-c-${name})`);
  box.append(probe);
  const c = getComputedStyle(probe).color;
  probe.remove();
  return c;
}

/** The outline's style and colour. */
const outline = (e: Element) => {
  const s = getComputedStyle(e);
  return [s.outlineStyle, s.outlineColor];
};

/** Whether a person sees the element: a box of its own, not hidden. */
const seen = (e: Element) => {
  const r = e.getBoundingClientRect();
  return e.isConnected && r.width > 1 && r.height > 1 && e.checkVisibility({ visibilityProperty: true, opacityProperty: true });
};

/** The controls of the piece the Tab key stops at, in the order it does: no element has a tabindex, so the order is the document's. */
const tabStops = (root: ParentNode) => [...root.querySelectorAll<HTMLElement>("a[href], button, input, select, textarea, summary, [tabindex], [contenteditable]")];

test("groups: the example is in parts.json with its three ways", () => {
  same(kind().ways.map((w) => [w.id, w.label]), [["board", "A board"], ["panes", "Panes"], ["table", "A table"]], "the ways");
  same([piece().does, kind().contents.words?.none, kind().contents.words?.group, kind().contents.words?.person], ["movePerson", "No group", "Group", "Person"], "what a move does and the words");
});

test("groups: the board draws a box for no group first, then one for each group, each headed by its name and count, a card for each person in it", () => {
  try {
    const { box } = drawGroups("board", 1280);
    same(texts(box, ".mi-group .mi-group-name"), ["No group", "Owners", "Editors", "Viewers"], "the boxes");
    same(texts(box, ".mi-group .mi-group-count"), ["2", "2", "3", "1"], "the counts");
    same(boxes(box).map((b) => texts(b, ".mi-person-name")), [["Photographer", "Designer"], ["Project lead", "Accounts"], ["Copy editor", "Writer", "Proofreader"], ["Print buyer"]], "the cards");
    const card = cardOf(box, "Copy editor");
    same(card.querySelector(".mi-person-detail")?.textContent, "Joined in March", "a card's detail");
    const icon = card.querySelector("svg")!;
    ok(icon, "a card has no icon");
    same([icon.getAttribute("aria-hidden"), icon.querySelectorAll("text").length], ["true", 0], "the icon is hidden and holds no text");
    ok(icon.querySelectorAll("[data-mark]").length > 0, "the icon's shapes are not marks");
    const select = pickerOf(box, "Copy editor");
    ok(card.contains(select), "the picker is not on the card");
    same([...select.options].map((o) => [o.value, o.text]), [["", "No group"], ["owners", "Owners"], ["editors", "Editors"], ["viewers", "Viewers"]], "the picker's options");
    same(select.value, "editors", "the picker shows the person's group");
    same(select.labels?.[0]?.textContent, "Group", "the picker's visible label");
    same(pickerOf(box, "Designer").value, "", "the picker of a person in no group");
  } finally {
    unstage();
  }
});

test("groups: every id and radio group in the piece carries the drawing's prefix", () => {
  try {
    for (const way of WAYS) {
      const { box } = drawGroups(way, 1280);
      const prefix = box.getAttribute("aria-labelledby")!.replace(/heading$/, "");
      ok(prefix.length > 0, `${way}: no prefix`);
      const ids = [...box.querySelectorAll("[id]")].map((e) => e.id);
      ok(ids.length > 1, `${way}: ids ${ids}`);
      for (const id of ids) ok(id.startsWith(prefix), `${way}: the id ${id} lacks the prefix ${prefix}`);
      for (const r of box.querySelectorAll<HTMLInputElement>('input[type="radio"]')) ok(r.name.startsWith(prefix), `${way}: the radio group ${r.name}`);
      same(new Set(ids).size, ids.length, `${way}: an id twice`);
    }
  } finally {
    unstage();
  }
});

test("groups: the same move made each way reports one act: the move's does, the person as the item, the group under the piece's id, or none as empty", () => {
  try {
    const into = { does: "movePerson", values: { [piece().id]: "editors" }, item: "photographer" };
    const out = { does: "movePerson", values: { [piece().id]: "" }, item: "writer" };
    // A drop on the board.
    let g = drawGroups("board", 1280);
    dropOn(cardOf(g.box, "Photographer"), boxNamed(g.box, "Editors"));
    same(g.acts, [into], "a drop on the board");
    dropOn(cardOf(g.box, "Writer"), boxNamed(g.box, "No group"));
    same(g.acts, [into, out], "a drop on no group");
    // A pick on the board.
    g = drawGroups("board", 1280);
    pick(pickerOf(g.box, "Photographer"), "editors");
    pick(pickerOf(g.box, "Writer"), "");
    same(g.acts, [into, out], "a pick on the board");
    // A pick in the table.
    g = drawGroups("table", 1280);
    pick(pickerOf(g.box, "Photographer"), "editors");
    pick(pickerOf(g.box, "Writer"), "");
    same(g.acts, [into, out], "a pick in the table");
    // A tick and an untick in the panes, with Editors chosen.
    g = drawGroups("panes", 1280);
    radioOf(g.box, "Editors").click();
    same(g.acts, [], "a choice of group is no move");
    tickOf(g.box, "Photographer").click();
    tickOf(g.box, "Writer").click();
    same(g.acts, [into, out], "a tick and an untick in the panes");
  } finally {
    unstage();
  }
});

test("groups: a pick moves no one until the data does; then the person is in the new box, the focus on their picker there, and the live region names them and the group", async () => {
  try {
    const g = drawGroups("board", 1280);
    await piecesSettled(g.host);
    same(spoken(g.box), "", "the live region before any move");
    const select = pickerOf(g.box, "Photographer");
    select.focus();
    pick(select, "editors");
    same(g.acts.length, 1, "moves reported");
    same(boxOfCard(cardOf(g.box, "Photographer")), "No group", "before the data: the card's box");
    same(pickerOf(g.box, "Photographer").value, "", "before the data: the picker shows the data's group");
    same(texts(g.box, ".mi-group .mi-group-count"), ["2", "2", "3", "1"], "before the data: the counts");
    g.answer();
    same(boxOfCard(cardOf(g.box, "Photographer")), "Editors", "after the data: the card's box");
    same(boxNamed(g.box, "Editors").querySelectorAll(".mi-person-name")[3]?.textContent, "Photographer", "the card where the data puts it");
    same(texts(g.box, ".mi-group .mi-group-count"), ["1", "2", "4", "1"], "after the data: the counts");
    const focused = document.activeElement;
    ok(focused === pickerOf(g.box, "Photographer"), `the focus is on ${focused?.tagName} ${focused?.getAttribute("aria-label")}, not the person's picker`);
    ok(seen(focused!), "the focus is on something not drawn");
    same(pickerOf(g.box, "Photographer").value, "editors", "the picker shows the new group");
    same(spoken(g.box), "Photographer, Editors", "the live region");
  } finally {
    unstage();
  }
});

test("groups: in the table and in the panes too, the focus follows the person, and the live region names them and the group", async () => {
  try {
    const t = drawGroups("table", 1280);
    await piecesSettled(t.host);
    pickerOf(t.box, "Writer").focus();
    pick(pickerOf(t.box, "Writer"), "viewers");
    same(pickerOf(t.box, "Writer").value, "editors", "the table before the data");
    t.answer();
    ok(document.activeElement === pickerOf(t.box, "Writer"), "the focus is not on the person's picker in the table");
    same(pickerOf(t.box, "Writer").value, "viewers", "the table after the data");
    same(spoken(t.box), "Writer, Viewers", "the table's live region");
    unstage();
    const p = drawGroups("panes", 1280);
    await piecesSettled(p.host);
    const tick = tickOf(p.box, "Project lead");
    tick.focus();
    tick.click();
    same(p.acts.at(-1)?.values, { [piece().id]: "" }, "an untick in Owners");
    ok(tickOf(p.box, "Project lead").checked, "before the data: the tick box shows the data");
    p.answer();
    ok(!tickOf(p.box, "Project lead").checked, "after the data: the tick box");
    ok(document.activeElement === tickOf(p.box, "Project lead"), "the focus is not on the person's tick box");
    ok(seen(document.activeElement!), "the focus is on something not drawn");
    same(spoken(p.box), "Project lead, No group", "the panes' live region");
  } finally {
    unstage();
  }
});

test("groups: a drop of text or a file from elsewhere is not taken and reports nothing, nor a drop on the person's own group", () => {
  try {
    const g = drawGroups("board", 1280);
    const target = boxNamed(g.box, "Editors");
    const text = new DataTransfer();
    text.setData("text/plain", "photographer");
    const file = new DataTransfer();
    file.items.add(new File(["Photographer"], "people.csv", { type: "text/csv" }));
    for (const data of [text, file]) {
      for (const type of ["dragenter", "dragover"]) ok(!dragEvent(type, target, data).defaultPrevented, `${type} of ${data.types} is taken`);
      same(outline(target)[0], "none", `the box under ${data.types}`);
      dragEvent("drop", target, data);
    }
    dropOn(cardOf(g.box, "Writer"), boxNamed(g.box, "Editors"));
    dropOn(cardOf(g.box, "Designer"), boxNamed(g.box, "No group"));
    same(g.acts, [], "moves reported");
    same(boxes(g.box).map((b) => texts(b, ".mi-person-name")), [["Photographer", "Designer"], ["Project lead", "Accounts"], ["Copy editor", "Writer", "Proofreader"], ["Print buyer"]], "the cards");
  } finally {
    unstage();
  }
});

test("groups: dragging shows a dashed outline in accentEdge on the box under the drag, and takes it away after", () => {
  try {
    const g = drawGroups("board", 1280);
    const editors = boxNamed(g.box, "Editors");
    const owners = boxNamed(g.box, "Owners");
    const edge = colour(g.box, "accentEdge");
    same(boxes(g.box).map((b) => outline(b)[0]), ["none", "none", "none", "none"], "before the drag");
    const { data, handle } = dragStart(cardOf(g.box, "Photographer"));
    ok(dragEvent("dragenter", editors.querySelector(".mi-person")!, data).defaultPrevented, "the drag is not taken over a card in a box");
    ok(dragEvent("dragover", editors.querySelector(".mi-person-name")!, data).defaultPrevented, "the drag is not taken over a name");
    same(outline(editors), ["dashed", edge], "the box under the drag");
    same(outline(owners)[0], "none", "another box");
    dragEvent("dragleave", editors, data, g.box);
    same(outline(editors)[0], "none", "the box the drag left");
    dragEvent("dragenter", owners, data);
    dragEvent("dragover", owners, data);
    same(boxes(g.box).map((b) => outline(b)[0]), ["none", "dashed", "none", "none"], "over Owners");
    dragEvent("drop", owners, data);
    dragEvent("dragend", handle, data);
    same(boxes(g.box).map((b) => outline(b)[0]), ["none", "none", "none", "none"], "after the drop");
    same(g.acts, [{ does: "movePerson", values: { [piece().id]: "owners" }, item: "photographer" }], "the move");
    // A drag that ends with no drop leaves no outline either.
    const again = dragStart(cardOf(g.box, "Designer"));
    dragEvent("dragover", editors, again.data);
    dragEvent("dragend", again.handle, again.data);
    same(boxes(g.box).map((b) => outline(b)[0]), ["none", "none", "none", "none"], "after a drag with no drop");
    same(g.acts.length, 1, "moves reported");
  } finally {
    unstage();
  }
});

test("groups: keyboard alone makes every move: the pickers, tick boxes and radio buttons are the piece's only stops, seen, in reading order", () => {
  try {
    for (const way of WAYS) {
      for (const width of [1280, 390]) {
        const g = drawGroups(way, width);
        const at = `${way} at ${width}`;
        same(g.box.querySelectorAll("[tabindex]").length, 0, `${at}: elements with a tabindex`);
        const stops = tabStops(g.box);
        for (const s of stops) {
          const what = s instanceof HTMLInputElement ? s.type : s.tagName.toLowerCase();
          ok(["select", "checkbox", "radio"].includes(what), `${at}: a stop that moves no one: ${what}`);
          ok(seen(s), `${at}: a stop not drawn: ${what} ${s.id}`);
        }
        const people = sample().people.map((p) => p.name);
        if (way === "panes") {
          same(stops.filter((s) => (s as HTMLInputElement).type === "checkbox").map((s) => (s as HTMLInputElement).labels?.[0]?.textContent), people, `${at}: the tick boxes`);
          same(stops.filter((s) => (s as HTMLInputElement).type === "radio").map((s) => s.closest("label")?.textContent), ["Owners", "Editors", "Viewers"], `${at}: the radio buttons`);
        } else {
          same(stops.map((s) => s.getAttribute("aria-label")!.replace("Group: ", "")).sort(), [...people].sort(), `${at}: the pickers`);
        }
        // Reading order: each stop is below the one before, or in a column to its right.
        for (let i = 1; i < stops.length; i++) {
          const a = stops[i - 1]!.getBoundingClientRect();
          const b = stops[i]!.getBoundingClientRect();
          ok(b.top >= a.top - 1 || b.left >= a.right - 1, `${at}: stop ${i} is above and before stop ${i - 1}`);
        }
        // The keys change a control's value and fire change, as these do: no pointer needed.
        if (way === "panes") {
          const viewers = radioOf(g.box, "Viewers");
          viewers.checked = true;
          viewers.dispatchEvent(new Event("change", { bubbles: true }));
          same(ticked(g.box), ["Print buyer"], `${at}: the tick boxes once Viewers is chosen by its key`);
          const tick = tickOf(g.box, "Accounts");
          tick.checked = true;
          tick.dispatchEvent(new Event("change", { bubbles: true }));
          same(g.acts.at(-1), { does: "movePerson", values: { [piece().id]: "viewers" }, item: "accounts" }, `${at}: Space on a tick box`);
        } else {
          pick(pickerOf(g.box, "Accounts"), "viewers");
          same(g.acts.at(-1), { does: "movePerson", values: { [piece().id]: "viewers" }, item: "accounts" }, `${at}: arrow keys on a picker`);
        }
      }
    }
  } finally {
    unstage();
  }
});

test("groups: the panes keep the chosen group from one state to the next; a tick moves into it, an untick to no group", () => {
  try {
    const g = drawGroups("panes", 1280);
    ok(radioOf(g.box, "Owners").checked, "the first group is not chosen first");
    same(ticked(g.box), ["Project lead", "Accounts"], "the people in Owners");
    radioOf(g.box, "Viewers").click();
    same(ticked(g.box), ["Print buyer"], "the people in Viewers");
    same(g.box.querySelector(".mi-members legend")?.textContent, "Viewers", "the people's legend");
    tickOf(g.box, "Designer").click();
    same(g.acts.at(-1), { does: "movePerson", values: { [piece().id]: "viewers" }, item: "designer" }, "a tick");
    same(ticked(g.box), ["Print buyer"], "before the data");
    g.answer();
    ok(radioOf(g.box, "Viewers").checked, "the chosen group after new data");
    same(ticked(g.box), ["Designer", "Print buyer"], "the people in Viewers after the data, in the people's order");
    tickOf(g.box, "Print buyer").click();
    same(g.acts.at(-1), { does: "movePerson", values: { [piece().id]: "" }, item: "print-buyer" }, "an untick");
    g.answer();
    ok(radioOf(g.box, "Viewers").checked, "the chosen group after the second data");
    same(ticked(g.box), ["Designer"], "the people in Viewers at the end");
    const row = tickOf(g.box, "Print buyer").closest("li")!;
    same(texts(row, ".mi-tag"), ["No group"], "the group a person is in, beside them");
    same(texts(tickOf(g.box, "Writer").closest("li")!, ".mi-tag"), ["Editors"], "another person's group");
    same(texts(row, ".mi-person-detail"), ["Joined in June"], "the person's detail");
    // A chosen group the data drops: the first group is chosen.
    const without = g.data();
    without.groups = without.groups.filter((x) => x.id !== "viewers");
    g.drawing.update(stateWith(without));
    ok(radioOf(g.box, "Owners").checked, "the first group once the chosen one went");
  } finally {
    unstage();
  }
});

test("groups: the box for no group is drawn when no one is in it, and the counts follow the data", () => {
  try {
    const data = sample();
    data.groups[2]!.members.push(...data.people.filter((p) => !data.groups.some((x) => x.members.includes(p.id))).map((p) => p.id));
    const g = drawGroups("board", 1280, data);
    same(texts(g.box, ".mi-group .mi-group-name"), ["No group", "Owners", "Editors", "Viewers"], "the boxes");
    same(texts(g.box, ".mi-group .mi-group-count"), ["0", "2", "3", "3"], "the counts");
    same(boxNamed(g.box, "No group").querySelectorAll(".mi-person").length, 0, "cards with no group");
    ok(boxNamed(g.box, "No group").getBoundingClientRect().height >= 44, "the empty box is no place to drop on");
    g.drawing.update(stateWith(moved(moved(data, "accounts", ""), "writer", "owners")));
    same(texts(g.box, ".mi-group .mi-group-count"), ["1", "2", "2", "3"], "the counts after new data");
    same(texts(boxNamed(g.box, "No group"), ".mi-person-name"), ["Accounts"], "the box for no group after new data");
  } finally {
    unstage();
  }
});

test("groups: an inert drawing is drawn whole, has nothing draggable, and reports nothing", () => {
  try {
    for (const way of WAYS) {
      const g = drawGroups(way, 1280, undefined, { inert: true });
      ok(g.box.querySelectorAll("select, input").length > 0, `${way}: not drawn`);
      same(g.box.querySelectorAll('[draggable="true"]').length, 0, `${way}: draggable elements`);
      for (const s of g.box.querySelectorAll("select")) pick(s, "viewers");
      for (const t of g.box.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')) t.click();
      for (const b of boxes(g.box)) {
        const data = new DataTransfer();
        data.setData("text/plain", "accounts");
        dragEvent("dragover", b, data);
        dragEvent("drop", b, data);
      }
      same(g.acts, [], `${way}: moves reported`);
    }
  } finally {
    unstage();
  }
});

test("groups: while the step is busy or held, a move reports nothing", () => {
  try {
    for (const state of [{ busy: true }, { held: true }]) {
      const at = JSON.stringify(state);
      let g = drawGroups("board", 1280, undefined, { state });
      dropOn(cardOf(g.box, "Photographer"), boxNamed(g.box, "Editors"));
      pick(pickerOf(g.box, "Writer"), "");
      same(g.acts, [], `${at}: the board`);
      same(pickerOf(g.box, "Writer").value, "editors", `${at}: the picker shows the data`);
      g = drawGroups("table", 1280, undefined, { state });
      pick(pickerOf(g.box, "Writer"), "");
      same(g.acts, [], `${at}: the table`);
      g = drawGroups("panes", 1280, undefined, { state });
      tickOf(g.box, "Designer").click();
      same(g.acts, [], `${at}: the panes`);
      ok(!tickOf(g.box, "Designer").checked, `${at}: the tick box shows the data`);
    }
  } finally {
    unstage();
  }
});

test("groups: data that cannot be read draws the piece's empty sentence", () => {
  try {
    const one = (change: (g: Groups) => void) => {
      const g = sample();
      change(g);
      return g;
    };
    const bad: unknown[] = [
      undefined, null, 3, "people", {}, { people: [] }, { groups: [] },
      one((g) => (g.people = [])),
      one((g) => (g.groups = [])),
      one((g) => g.groups[2]!.members.push("writer")),
      one((g) => g.groups[1]!.members.push("copy-editor")),
      one((g) => g.groups[2]!.members.push("printer")),
      one((g) => g.groups[2]!.members.push("owners")),
      one((g) => (g.people[1]!.id = g.people[0]!.id)),
      one((g) => (g.groups[0]!.id = g.people[0]!.id)),
      one((g) => (g.people[0]!.name = "")),
      one((g) => ((g.people[0] as unknown as Record<string, unknown>).detail = 3)),
      one((g) => ((g.groups[0] as unknown as Record<string, unknown>).members = "accounts")),
      one((g) => ((g.groups[0] as unknown as Record<string, unknown>).name = 7)),
    ];
    for (const data of bad) {
      for (const way of WAYS) {
        const state = data === undefined ? { ...stateWith(), pieces: {} } : stateWith(data);
        const drawn = drawAt(groupsView(way), state, 1280);
        const box = drawn.host.querySelector<HTMLElement>(".mi-piece")!;
        same(texts(box, ".mi-empty"), [piece().empty], `${way}, ${JSON.stringify(data)}: the empty sentence`);
        same(box.querySelectorAll("select, input, table, .mi-group, svg").length, 0, `${way}, ${JSON.stringify(data)}: drawn`);
      }
    }
  } finally {
    unstage();
  }
});

test("groups: the board's boxes and the panes stand side by side from 560 pixels, one under another below", () => {
  try {
    for (const width of [1280, 600, 390, 320]) {
      const b = drawGroups("board", width);
      const wide = b.box.clientWidth >= 560;
      const rects = boxes(b.box).map((x) => x.getBoundingClientRect());
      const groupRects = rects.slice(1);
      if (wide) {
        ok(groupRects.some((r, i) => i > 0 && Math.abs(r.top - groupRects[i - 1]!.top) < 1), `board at ${width} (${b.box.clientWidth}): no two boxes side by side`);
      } else {
        rects.forEach((r, i) => ok(i === 0 || r.top >= rects[i - 1]!.bottom - 1, `board at ${width}: box ${i} is not under the one before`));
      }
      noSideways(`board at ${width}`, b.host, width);
      targets(`board at ${width}`, b.host);
      const p = drawGroups("panes", width);
      const choice = p.box.querySelector(".mi-choice")!.getBoundingClientRect();
      const people = p.box.querySelector(".mi-members")!.getBoundingClientRect();
      if (p.box.clientWidth >= 560) ok(people.left >= choice.right - 1 && people.top < choice.bottom, `panes at ${width}: the people are not beside the choice`);
      else ok(people.top >= choice.bottom - 1, `panes at ${width}: the people are not under the choice`);
      noSideways(`panes at ${width}`, p.host, width);
      targets(`panes at ${width}`, p.host);
      const t = drawGroups("table", width);
      same(texts(t.box, "thead th"), ["Person", "Group"], `table at ${width}: the columns`);
      same(t.box.querySelectorAll("tbody tr").length, 8, `table at ${width}: a row a person`);
      noSideways(`table at ${width}`, t.host, width);
      targets(`table at ${width}`, t.host);
    }
  } finally {
    unstage();
  }
});

/** Whether the element's words are on one line: every box of its text at one height. */
function oneLine(e: Element): boolean {
  const range = document.createRange();
  range.selectNodeContents(e);
  const rects = [...range.getClientRects()].filter((r) => r.width > 0);
  return rects.length > 0 && rects.every((r) => Math.abs(r.top - rects[0]!.top) < 1);
}

/** Sixty people in six groups of ten, each group's name as long as a name may be: unbroken, or in words. */
function crowded(): Groups {
  const names = ["W".repeat(40), "Photographers, designers and the printer", "Editors, writers and proofreaders of all"];
  const people = Array.from({ length: 60 }, (_, i) => ({ id: `p${i}`, name: `Person ${i + 1}`, detail: "Joined in March" }));
  const groups = Array.from({ length: 6 }, (_, g) => ({ id: `g${g}`, name: names[g % 3]!, members: people.slice(g * 10, g * 10 + 10).map((p) => p.id) }));
  return { people, groups };
}

test("groups: a count of ten or more stays on one line beside the longest group names allowed, in swiss and editorial, at 320, 390 and 1280, at 100% and 200% text", async () => {
  const root = document.documentElement;
  const before = root.style.getPropertyValue("font-size");
  try {
    for (const look of ["swiss", "editorial"] as const) {
      await wearSkin(groupsView("board", look).look);
      for (const size of ["", "200%"]) {
        if (size) root.style.setProperty("font-size", size);
        for (const width of [320, 390, 1280]) {
          const { host, box } = drawGroups("board", width, crowded(), { look });
          const n = `${look} at ${width}${size ? ", text at 200%" : ""}`;
          same(host.dataset.look, look, `${n}: the look`);
          const headings = [...box.querySelectorAll<HTMLElement>(".mi-group-heading")].slice(1);
          ok(headings.some((h) => !oneLine(h.querySelector(".mi-group-name")!)), `${n}: no group's name takes two lines`);
          for (const h of headings) {
            const count = h.querySelector<HTMLElement>(".mi-group-count")!;
            same(count.textContent, "10", `${n}: a count`);
            ok(oneLine(count), `${n}: the count of ${h.querySelector(".mi-group-name")!.textContent} breaks across lines`);
            ok(count.scrollWidth <= count.clientWidth + 1, `${n}: the count overflows its box`);
          }
          noSideways(n, host, width);
          unstage();
        }
      }
      root.style.removeProperty("font-size");
    }
  } finally {
    unstage();
    if (before) root.style.setProperty("font-size", before);
    else root.style.removeProperty("font-size");
  }
});

test("groups: a detail of null is read as no detail, as the check reads it: the person is drawn with none, in each way", () => {
  try {
    const data = sample() as unknown as { people: { name: string; detail?: string | null }[] };
    data.people.find((p) => p.name === "Photographer")!.detail = null;
    for (const way of WAYS) {
      const { box } = drawGroups(way, 1280, data as unknown as Groups);
      same(box.querySelector(".mi-empty"), null, `${way}: the empty sentence`);
      const who = [...box.querySelectorAll(".mi-person-text")].find((t) => t.querySelector(".mi-person-name")?.textContent === "Photographer");
      ok(who, `${way}: no Photographer`);
      same(who.querySelector(".mi-person-detail"), null, `${way}: Photographer's detail`);
      same(box.querySelectorAll(".mi-person-detail").length, 7, `${way}: the others' details`);
      unstage();
    }
  } finally {
    unstage();
  }
});

/** The tags and classes of the element and what is in it, down to a cell's value: what a table is built of, the words and the parts in its cells aside. */
function skeleton(e: Element): string {
  const inside = e.matches(".mi-cell-value") ? "" : [...e.children].map(skeleton).join("");
  const scope = e.getAttribute("scope");
  return `<${e.tagName.toLowerCase()}${e.className ? `.${e.className.split(" ").join(".")}` : ""}${scope ? `[${scope}]` : ""}>${inside}</>`;
}

test("groups: the table is the plain way's shared table, its caption the piece's label, there for a screen reader and not shown twice", () => {
  try {
    for (const width of [1280, 390]) {
      const { box } = drawGroups("table", width);
      const drawn = box.querySelector<HTMLTableElement>("table.mi-table")!;
      same(drawn.caption?.textContent, piece().label, `${width}: the caption`);
      const shared = table([{ label: "Person" }, { label: "Group" }], sample().people.map(() => ["", ""]), piece().label);
      same([...drawn.children].map(skeleton), [...shared.children].map(skeleton), `${width}: the table's parts`);
      const r = drawn.caption!.getBoundingClientRect();
      ok(r.width <= 1 && r.height <= 1, `${width}: the caption is shown under the piece's heading of the same words: ${r.width} by ${r.height}`);
      unstage();
    }
  } finally {
    unstage();
  }
});

// The quick measurement of make test-web draws an example in its first way
// only; this measures all three, as it does: contrast, marks, glare in dark,
// the focus ring at the widest, and fit.
test("groups: the measurement finds nothing in any of the three ways, in a kit made to be hard as well, light and dark, at 320, 768 and 1280 pixels", () => {
  try {
    const found: string[] = [];
    const k = kind();
    for (const way of WAYS) {
      const w = k.ways.find((x) => x.id === way)!;
      for (const kit of ["neutral", "hard"] as const) {
        const view = viewWith(w.arrangement, w.id, "quiet", kit, `example groups ${way}`, "normal", k.contents);
        for (const mode of ["light", "dark"] as const) {
          for (const width of [320, 768, 1280]) {
            const where = `${way} ${kit} ${mode} ${width}`;
            const { host, drawing } = drawAt(view, stateWith(), width, { mode });
            const contrast = contrastFindings(host);
            ok(contrast.texts > 0, `${where}: no text read`);
            const findings = [
              ...contrast.findings,
              ...markFindings(host),
              ...(mode === "dark" ? glareFindings(host) : []),
              ...(width === 1280 ? focusFindings(host) : []),
              ...fitFindings(host),
            ];
            for (const f of findings) found.push(`${where}: ${f.message}`);
            for (const n of contrast.notMeasured) found.push(`${where}: not measured: ${n}`);
            drawing.destroy();
          }
        }
      }
    }
    same(found, [], "what the measurement found");
  } finally {
    unstage();
  }
});

test("groups: the longest words allowed, sixty people and eight groups fit at 320 pixels, and at twice the text size", () => {
  const w = (n: number) => "W".repeat(n);
  const root = document.documentElement;
  const before = root.style.getPropertyValue("font-size");
  try {
    const data: Groups = { people: [], groups: [] };
    for (let i = 0; i < 60; i++) data.people.push({ id: `p${i}`, name: w(40), detail: w(60) });
    for (let i = 0; i < 8; i++) data.groups.push({ id: `g${i}`, name: w(40), members: [`p${i}`, `p${i + 8}`] });
    for (const size of ["", "200%"]) {
      if (size) root.style.setProperty("font-size", size);
      for (const way of WAYS) {
        for (const width of size ? [320] : [320, 1280]) {
          const { host, box } = drawGroups(way, width, data);
          const n = `${way} at ${width}${size ? ", text at 200%" : ""}`;
          noSideways(n, host, width);
          targets(n, host);
          ok(box.scrollHeight <= box.clientHeight + 1 && box.scrollWidth <= box.clientWidth + 1, `${n}: the piece clips`);
        }
      }
    }
  } finally {
    unstage();
    if (before) root.style.setProperty("font-size", before);
    else root.style.removeProperty("font-size");
  }
});
