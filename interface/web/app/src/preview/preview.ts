// The preview's gallery: every version of a screen side by side, each drawn
// by plain in a host of the chosen size, inert and scaled to fit a column.
// It is a development tool: its own controls are ordinary elements, styled by
// preview.css, and are not drawn from a description.
import "./preview.css";
import { DENSITIES, parseView, type Arrangement, type Brand, type Collection, type Contents, type Density, type LookValues, type Options, type Palette, type Step, type View } from "../view";
import type { FlowState, Item } from "../state";
import type { Drawing } from "../draw/way";
import { plain } from "../draw/plain/plain";

/** A version as Go makes it (interface/generate). */
interface Made {
  id: string;
  arrangement: Arrangement;
  origin: { by: string; generator: string; seed: number; choices: Record<string, string> };
}

/** A screen of the gallery. An example's comes with the state it is drawn at. */
interface Screen {
  name: string;
  contents: Contents;
  versions: Made[];
  sample?: Partial<FlowState>;
}

/** What GET /_preview/state answers. */
interface State {
  screens: Screen[];
  looks: LookValues[];
  kits: { name: string; brand: Brand; colours: Record<string, { light: Palette; dark: Palette }> }[];
  examples: { id: string; contents: Contents; state: Partial<FlowState>; ways: { id: string; label: string; arrangement: Arrangement }[] }[];
}

/** The gallery's choices. They are also the address's query. */
interface Choices {
  screen: string;
  step: string;
  /** A notice id of the step, or "" for none. */
  notice: string;
  look: string;
  /** The room every version is drawn with. */
  room: Density;
  /** How every list is drawn, or "" for as each version says. */
  list: "" | Options["collection"];
  mode: "light" | "dark";
  kit: string;
  size: "320" | "1280";
}

/** The rooms, as the Screens page names them. */
const ROOMS: Record<Density, string> = { compact: "Tight", normal: "Balanced", roomy: "Airy" };

/** The ways a list can be drawn. */
const LISTS = ["cards", "tiles", "rows"] as const;

/** The size of a host, by the size choice: a phone, or a desktop. */
const SIZES = {
  "320": { width: 320, height: 640, label: "Phone (320)" },
  "1280": { width: 1280, height: 800, label: "Desktop (1280)" },
} as const;

/** The query keys, in the order the address writes them. */
const KEYS = ["screen", "step", "notice", "look", "room", "list", "mode", "kit", "size"] as const;

const MORE = 4;

let state: State;
let choices: Choices;
let cells: { drawing?: Drawing; frame: HTMLElement }[] = [];
let single: Drawing | undefined;

const controls = document.getElementById("controls") as HTMLFormElement;
const gallery = document.getElementById("gallery") as HTMLElement;
const alone = document.getElementById("single") as HTMLElement;

function el<K extends keyof HTMLElementTagNameMap>(tag: K, className?: string, text?: string): HTMLElementTagNameMap[K] {
  const e = document.createElement(tag);
  if (className) e.className = className;
  if (text !== undefined) e.textContent = text;
  return e;
}

function screenOf(c: Choices) {
  return state.screens.find((s) => s.name === c.screen) ?? state.screens[0]!;
}

function stepOf(c: Choices): Step {
  const steps = screenOf(c).contents.steps;
  return steps.find((s) => s.id === c.step) ?? steps[0]!;
}

/**
 * Makes the choices whole: each one a value the state has, the step one of
 * the screen's, the notice one of the step's or "".
 */
function settle(c: Partial<Choices>): Choices {
  const screen = state.screens.find((s) => s.name === c.screen) ?? state.screens[0]!;
  const step = screen.contents.steps.find((s) => s.id === c.step) ?? screen.contents.steps[0]!;
  const notices = step.notices ?? [];
  const notice = c.notice === "" || notices.some((n) => n.id === c.notice) ? c.notice! : (notices[0]?.id ?? "");
  return {
    screen: screen.name,
    step: step.id,
    notice,
    look: state.looks.some((l) => l.id === c.look) ? c.look! : state.looks[0]!.id,
    room: (DENSITIES as readonly unknown[]).includes(c.room) ? c.room! : "normal",
    list: (LISTS as readonly unknown[]).includes(c.list) ? c.list! : "",
    mode: c.mode === "dark" ? "dark" : "light",
    kit: state.kits.some((k) => k.name === c.kit) ? c.kit! : state.kits[0]!.name,
    size: c.size === "1280" ? "1280" : "320",
  };
}

/** The choices the address's query names; an unknown value is left out. */
function fromAddress(): Partial<Choices> {
  const q = new URLSearchParams(location.search);
  const out: Partial<Record<(typeof KEYS)[number], string>> = {};
  for (const k of KEYS) {
    const v = q.get(k);
    if (v !== null) out[k] = v;
  }
  if (out.mode !== undefined && out.mode !== "light" && out.mode !== "dark") delete out.mode;
  if (out.size !== undefined && out.size !== "320" && out.size !== "1280") delete out.size;
  return out as Partial<Choices>;
}

function toAddress(c: Choices): void {
  const q = new URLSearchParams();
  for (const k of KEYS) q.set(k, c[k]);
  history.replaceState(null, "", `${location.pathname}?${q}`);
}

/** A labelled list of choices; change is called with the value picked. */
function select(label: string, options: [string, string][], value: string, change: (v: string) => void): HTMLElement {
  const wrap = el("label", "pv-control");
  wrap.append(el("span", undefined, label));
  const s = el("select");
  for (const [v, text] of options) {
    const o = el("option", undefined, text);
    o.value = v;
    s.append(o);
  }
  s.value = value;
  s.addEventListener("change", () => change(s.value));
  wrap.append(s);
  return wrap;
}

/** Draws the controls for the choices. */
function drawControls(): void {
  const set = (k: keyof Choices) => (v: string) => choose({ ...choices, [k]: v });
  const step = stepOf(choices);
  const parts: HTMLElement[] = [
    select("Screen", state.screens.map((s) => [s.name, s.name]), choices.screen, (v) => choose({ ...choices, screen: v, step: undefined, notice: undefined })),
    select("Step", screenOf(choices).contents.steps.map((s) => [s.id, s.id]), choices.step, (v) => choose({ ...choices, step: v, notice: undefined })),
  ];
  if (step.notices?.length) {
    parts.push(select("Notice", [["", "None"], ...step.notices.map((n): [string, string] => [n.id, n.id])], choices.notice, set("notice")));
  }
  if (step.collection) {
    parts.push(select("List", [["", "As the version"], ...LISTS.map((l): [string, string] => [l, l])], choices.list, set("list")));
  }
  parts.push(
    select("Look", state.looks.map((l) => [l.id, l.id]), choices.look, set("look")),
    select("Room", DENSITIES.map((d) => [d, ROOMS[d]]), choices.room, set("room")),
    select("Mode", [["light", "Light"], ["dark", "Dark"]], choices.mode, set("mode")),
    select("Kit", state.kits.map((k) => [k.name, k.name]), choices.kit, set("kit")),
    select("Size", Object.entries(SIZES).map(([v, s]) => [v, s.label]), choices.size, set("size")),
  );
  const more = el("button", "pv-more", "Generate more");
  more.type = "button";
  more.disabled = isExample(choices);
  more.addEventListener("click", () => void generateMore(more));
  const enrol = el("button", "pv-more", "Add a passkey");
  enrol.type = "button";
  enrol.addEventListener("click", () => void addPasskey(enrol));
  const status = el("p", "pv-status");
  status.id = "status";
  status.setAttribute("role", "status");
  parts.push(more, enrol, status);
  controls.replaceChildren(...parts);
}

/** Takes new choices: settles them, writes the address, and draws again. */
function choose(next: Partial<Choices>): void {
  closeAlone();
  choices = settle(next);
  toAddress(choices);
  drawControls();
  drawGallery();
}

/** Sixteen sample looks to pick from, each named as Your look names one. */
function sixteenLooks(): { id: string; label: string }[] {
  return Array.from({ length: 16 }, (_, i) => ({ id: `look-${i + 1}`, label: `Look ${i + 1} · Rounded and tinted` }));
}

/**
 * The flow's state at the chosen step: busy as the step says, with the chosen
 * notice, and what a flow would hand the drawing: an example's sample data at
 * the example's step; otherwise a value for each fact, three options for a
 * choice with none of its own (sixteen for a choice of a look, as many as the
 * looks, so it is drawn as a list to pick from), six items for a list.
 */
function flowState(c: Choices): FlowState {
  const step = stepOf(c);
  const sample = screenOf(c).sample;
  const state: FlowState = {
    step: step.id, busy: step.busy ?? false, held: false, values: {},
    ...(sample?.step === step.id ? sample : {}),
    ...(c.notice ? { notice: { id: c.notice } } : {}),
  };
  if (sample) return state;
  if (step.facts?.length) state.facts = Object.fromEntries(step.facts.map((f) => [f.id, `The ${f.label.toLowerCase()}`]));
  for (const f of step.fields ?? []) {
    if (f.kind === "choice" && !f.options?.length) {
      state.options = { ...state.options, [f.id]: f.id === "look" ? sixteenLooks() : [{ id: "first", label: "First" }, { id: "second", label: "Second" }, { id: "third", label: "Third" }] };
      if (f.id === "look") state.values = { ...state.values, look: "look-2" };
    }
  }
  if (step.collection) state.items = sampleItems(step.collection);
  return state;
}

/**
 * Six items for a list, enough for a second row of tiles: each with a
 * preview of a version of the first screen in the chosen look, kit and mode,
 * the versions taken in turn; the first marked "Default", the second with its
 * first toggle on, the third without its last action.
 */
function sampleItems(c: Collection): Item[] {
  const first = state.screens[0]!;
  const toggle = c.actions?.find((a) => a.toggle);
  const last = c.actions?.[c.actions.length - 1];
  return Array.from({ length: 6 }, (_, i): Item => {
    const made = first.versions[i % first.versions.length]!;
    const view = viewOf(first, made);
    return {
      id: `${made.id}-${i + 1}`,
      label: `${nameOf(made)} ${i + 1}`,
      ...(typeof view === "string" ? {} : { preview: { view, state: { step: first.contents.steps[0]!.id, busy: false, held: false, values: {} }, mode: choices.mode } }),
      ...(i === 0 ? { marks: ["Default"], note: "Starter" } : {}),
      ...(i === 1 && toggle ? { on: [toggle.id] } : {}),
      ...(i === 2 && last ? { off: [last.id] } : {}),
    };
  });
}

/** The version of the screen as a view in the chosen look and kit, or why it cannot be one. */
function viewOf(screen: State["screens"][number], made: Made): View | string {
  const kit = state.kits.find((k) => k.name === choices.kit)!;
  try {
    const { view, fellBack } = parseView({
      format: 1,
      screen: screen.name,
      version: made.id,
      contents: screen.contents,
      arrangement: choices.list ? { ...made.arrangement, options: { ...made.arrangement.options, collection: choices.list } } : made.arrangement,
      look: state.looks.find((l) => l.id === choices.look),
      density: choices.room,
      brand: kit.brand,
      colours: kit.colours[choices.look],
      draw: "plain",
    });
    return fellBack ? "Not drawn by plain" : view;
  } catch {
    return "Not drawn by plain";
  }
}

/** Whether the screen is an example: drawn in its ways only, never live. */
function isExample(c: Choices): boolean {
  return screenOf(c).sample !== undefined;
}

/** Why plain cannot draw the version, or "" when it can. */
function cannotDraw(a: Arrangement): string {
  if (!plain.frames.includes(a.frame)) return "Not drawn by plain";
  // The arrangement places exactly the roles the contents use.
  for (const roles of Object.values(a.regions)) {
    if ((roles ?? []).some((r) => !plain.roles.includes(r))) return "Not drawn by plain";
  }
  return "";
}

/**
 * Draws the version in the host, at the choices. It gives the drawing, or a
 * sentence saying why there is none; it never throws.
 */
function drawVersion(host: HTMLElement, made: Made, inert: boolean): Drawing | string {
  const why = cannotDraw(made.arrangement);
  if (why) return why;
  const view = viewOf(screenOf(choices), made);
  if (typeof view === "string") return view;
  try {
    return plain.mount(host, view, flowState(choices), () => {}, { mode: choices.mode, inert });
  } catch {
    return "Not drawn by plain";
  }
}

/** The version's name, or the first eight characters of its id. */
function nameOf(made: Made): string {
  return made.origin.choices.name ?? made.id.slice(0, 8);
}

/** Where the version came from. */
function originOf(made: Made): string {
  if (made.origin.choices.source === "example") return `Way ${made.id}`;
  return made.origin.choices.source === "starter" ? "Starter" : `Made by ${made.origin.generator}, seed ${made.origin.seed}`;
}

/** Fits each cell's host to its column, keeping the whole screen in view. */
const fit = new ResizeObserver((entries) => {
  const size = SIZES[choices.size];
  for (const e of entries) {
    const frame = e.target as HTMLElement;
    const scale = frame.clientWidth / size.width;
    frame.style.setProperty("block-size", `${size.height * scale}px`);
    const host = frame.querySelector<HTMLElement>(".pv-host");
    host?.style.setProperty("transform", `scale(${scale})`);
  }
});

function addCell(made: Made): void {
  const size = SIZES[choices.size];
  const cell = el("figure", "pv-cell");
  const frame = el("div", "pv-frame");
  const host = el("div", "pv-host");
  host.style.setProperty("inline-size", `${size.width}px`);
  host.style.setProperty("block-size", `${size.height}px`);
  frame.append(host);
  const caption = el("figcaption");
  const open = el("button", "pv-name", nameOf(made));
  open.type = "button";
  open.title = `Open ${nameOf(made)} alone`;
  caption.append(open, el("span", "pv-origin", originOf(made)));
  cell.append(frame, caption);
  gallery.append(cell);

  open.addEventListener("click", () => openAlone(made));
  fit.observe(frame);
  const drawn = drawVersion(host, made, true);
  if (typeof drawn === "string") {
    // The same frame as a drawn cell, with why it is empty inside.
    frame.replaceChildren(el("p", "pv-note pv-undrawn", drawn));
    cells.push({ frame });
    return;
  }
  cells.push({ drawing: drawn, frame });
  if (isExample(choices)) return;
  frame.title = `Open ${nameOf(made)} live`;
  frame.addEventListener("click", () => void openLive(made));
  const live = el("button", "pv-name", "Open live");
  live.type = "button";
  live.addEventListener("click", () => void openLive(made));
  caption.append(live);
}

/** Tells the preview what the live page shows, then opens it. */
async function openLive(made: Made): Promise<void> {
  const status = document.getElementById("status")!;
  try {
    const res = await fetch("/_preview/choose", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ screen: choices.screen, version: made.id, look: choices.look, kit: choices.kit, density: choices.room }),
    });
    if (!res.ok) throw new Error(`status ${res.status}`);
    location.assign("/live/");
  } catch (e) {
    status.textContent = `Could not open the live page: ${e instanceof Error ? e.message : String(e)}`;
  }
}

/** Asks the preview for a link to add a passkey, and opens it. */
async function addPasskey(button: HTMLButtonElement): Promise<void> {
  const status = document.getElementById("status")!;
  button.disabled = true;
  try {
    const res = await fetch("/_preview/enrol", { method: "POST" });
    if (!res.ok) throw new Error(`status ${res.status}`);
    const { address } = (await res.json()) as { address: string };
    location.assign(address);
  } catch (e) {
    status.textContent = `Could not make a link to add a passkey: ${e instanceof Error ? e.message : String(e)}`;
    button.disabled = false;
  }
}

/** Draws one cell for each version of the chosen screen. */
function drawGallery(): void {
  for (const c of cells) {
    c.drawing?.destroy();
    fit.unobserve(c.frame);
  }
  cells = [];
  gallery.replaceChildren();
  gallery.dataset.size = choices.size;
  for (const made of screenOf(choices).versions) addCell(made);
}

/** Asks for more versions of the chosen screen and adds a cell for each. */
async function generateMore(button: HTMLButtonElement): Promise<void> {
  const status = document.getElementById("status")!;
  button.disabled = true;
  status.textContent = "Generating…";
  try {
    const res = await fetch("/_preview/more", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ screen: choices.screen, count: MORE }),
    });
    if (!res.ok) throw new Error(`status ${res.status}`);
    const { versions } = (await res.json()) as { versions: Made[] };
    screenOf(choices).versions.push(...versions);
    for (const made of versions) addCell(made);
    status.textContent = versions.length ? `${versions.length} more` : "No more versions to make";
  } catch (e) {
    status.textContent = `Could not generate more: ${e instanceof Error ? e.message : String(e)}`;
  } finally {
    button.disabled = false;
  }
}

/**
 * Shows the version alone, at full size and not inert: at least the size's
 * height, and taller to show all it holds. Its buttons do nothing yet.
 */
function openAlone(made: Made): void {
  closeAlone();
  const size = SIZES[choices.size];
  const back = el("button", "pv-back", "Back to the gallery");
  back.type = "button";
  back.addEventListener("click", closeAlone);
  const host = el("div", "pv-host");
  host.style.setProperty("inline-size", `${size.width}px`);
  host.style.setProperty("min-block-size", `${size.height}px`);
  alone.replaceChildren(back, el("p", "pv-origin", `${nameOf(made)}. ${originOf(made)}`), host);
  const drawn = drawVersion(host, made, false);
  if (typeof drawn === "string") {
    host.append(el("p", "pv-note", drawn));
  } else {
    single = drawn;
  }
  alone.hidden = false;
  gallery.hidden = true;
  back.focus();
}

function closeAlone(): void {
  if (alone.hidden) return;
  single?.destroy();
  single = undefined;
  alone.replaceChildren();
  alone.hidden = true;
  gallery.hidden = false;
}

document.addEventListener("keydown", (e) => {
  if (e.key === "Escape") closeAlone();
});
controls.addEventListener("submit", (e) => e.preventDefault());

try {
  const res = await fetch("/_preview/state");
  if (!res.ok) throw new Error(`status ${res.status}`);
  state = (await res.json()) as State;
  for (const k of state.examples ?? []) {
    state.screens.push({
      name: `example/${k.id}`,
      contents: k.contents,
      versions: k.ways.map((w) => ({ id: w.id, arrangement: w.arrangement, origin: { by: "example", generator: "", seed: 0, choices: { source: "example", name: w.label } } })),
      sample: k.state,
    });
  }
  // ?open=<name> opens that version alone, so an address can show one
  // version. It is read before choose writes the address again.
  const open = new URLSearchParams(location.search).get("open");
  choose(fromAddress());
  const made = screenOf(settle(fromAddress())).versions.find((m) => nameOf(m) === open);
  if (made) openAlone(made);
} catch (e) {
  gallery.replaceChildren(el("p", "pv-note", `The preview's state could not be read: ${e instanceof Error ? e.message : String(e)}`));
}
