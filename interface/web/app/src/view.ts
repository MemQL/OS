// The view: one screen as Go assembles it for the page (interface/view), and
// how the page reads it. An arrangement this page cannot draw is replaced by
// one built in, so a view from a newer instance still draws.

const ROLE_LIST = [
  "brand", "title", "lead", "notices", "fields", "actions",
  "alternatives", "facts", "progress", "legal", "collection",
  "figures", "shares", "calendar", "links", "process", "groups",
] as const;

/** A part of a screen an arrangement places. */
export type Role = (typeof ROLE_LIST)[number];

/** The seventeen roles, in order. */
export const ROLES: readonly Role[] = ROLE_LIST;

/**
 * The roles of the pieces a step may have, in order: each drawn from data the
 * flow hands it, each with an option of the arrangement of its own name.
 */
export const PIECE_ROLES = ["figures", "shares", "calendar", "links", "process", "groups"] as const satisfies readonly Role[];

/** The role of a piece. */
export type PieceRole = (typeof PIECE_ROLES)[number];

/** Each frame's regions, in reading order. */
const FRAMES = {
  center: ["main"],
  split: ["aside", "main"],
  top: ["bar", "main"],
  rail: ["rail", "main"],
  full: ["backdrop", "main"],
} as const;

/** How the page is divided. */
export type Frame = keyof typeof FRAMES;

/** A part of a frame that holds roles, in order. */
export type Region = (typeof FRAMES)[Frame][number];

/** Every option and the values it may take. */
const OPTIONS = {
  align: ["start", "center"],
  surface: ["plain", "panel"],
  width: ["narrow", "medium", "wide"],
  actions: ["full", "start", "end", "center"],
  alternatives: ["divider", "quiet"],
  notices: ["inline", "banner"],
  brand: ["mark", "name", "mark-and-name"],
  brandSize: ["small", "medium", "large"],
  progress: ["none", "dots", "bar", "steps"],
  asideSide: ["start", "end"],
  collection: ["cards", "tiles", "rows"],
  figures: ["tiles", "hero", "grid", "table"],
  shares: ["pie", "bars", "parts", "table"],
  calendar: ["month", "week", "agenda", "line"],
  links: ["web", "layers", "outline", "table"],
  process: ["across", "down", "lanes", "steps"],
  groups: ["board", "panes", "table"],
} as const;

/** The rooms a view may be drawn in, from the tightest. */
export const DENSITIES = ["compact", "normal", "roomy"] as const;

/** How much room a view is drawn with: the account's, or the person's. */
export type Density = (typeof DENSITIES)[number];

/** The modes a signed-in person's view may be drawn in: as the device says, light or dark. */
export const MODES = ["auto", "light", "dark"] as const;

/** Light, dark, or as the person's device says. */
export type ViewMode = (typeof MODES)[number];

/** The arrangement's choices, each one value from a closed list. */
export type Options = { -readonly [K in keyof typeof OPTIONS]: (typeof OPTIONS)[K][number] };

/** The order of roles in main, without notices: the pieces after the facts, before the fields. */
const MAIN_ORDER: readonly Role[] = [
  "brand", "progress", "title", "lead", "facts",
  "figures", "shares", "calendar", "links", "process", "groups",
  "fields", "collection", "actions", "alternatives", "legal",
];

export interface Notice {
  id: string;
  tone: "info" | "problem" | "success";
  text: string;
}

/** The kinds of field. A choice is one pick among options. */
const KINDS = ["text", "email", "code", "choice", "multiline"] as const;

/** One option of a choice. */
export interface FieldOption {
  id: string;
  label: string;
}

const VALIDATION = ["document", "passTime", "versionLabel", "evidenceRef", "settingName", "publicValue", "hostname", "storeId", "eightDigits", "search", "packageId", "repoUrl", "repoRef"] as const;
export interface Field {
  id: string;
  label: string;
  kind: (typeof KINDS)[number];
  required: boolean;
  validation?: (typeof VALIDATION)[number];
  multiline?: boolean;
  autofill?: string;
  hint?: string;
  /** A choice's options: none, when the flow supplies them, or 2 to 8. */
  options?: FieldOption[];
  /** What the flow does when a choice's pick changes. */
  does?: string;
}

export interface Action {
  id: string;
  label: string;
  weight: "primary" | "secondary" | "quiet";
  does: string;
  /** An action that is on or off, such as a like. Only in a collection. */
  toggle?: boolean;
}

/** A labelled value. The flow supplies the value. */
export interface Fact {
  format?: "code";
  id: string;
  label: string;
  /** A short explanation drawn after the value, never part of it. */
  note?: string;
}

/** A list of items the flow supplies, with what an empty one reads and each item's actions. */
export interface Collection {
  /** Make the list label visible when it introduces a new group. */
  heading?: boolean;
  id: string;
  label: string;
  empty: string;
  actions?: Action[];
}

/**
 * A part of a step drawn from data the flow hands it (FlowState.pieces): figures,
 * shares, a calendar, links, a process or groups. The contents name it and say
 * what it reads with no data.
 */
export interface Piece {
  id: string;
  /** Its heading. */
  label: string;
  /** What it reads with no data. */
  empty: string;
  /** Groups only: what the flow does when a person is moved. */
  does?: string;
}

export interface Step {
  id: string;
  busy?: boolean;
  title: string;
  lead?: string;
  facts?: Fact[];
  notices?: Notice[];
  fields?: Field[];
  /** The action that submits these fields. Defaults to the primary action. */
  submit?: string;
  actions?: Action[];
  collection?: Collection;
  /** The step's pieces: at most one of each role. */
  figures?: Piece;
  shares?: Piece;
  calendar?: Piece;
  links?: Piece;
  process?: Piece;
  groups?: Piece;
}

/** What a screen says and offers, step by step. */
export interface Contents {
  format: number;
  screen: string;
  beforeSignIn?: boolean;
  words?: Record<string, string>;
  steps: Step[];
}

/** Where each role sits, and how the screen is drawn. */
export interface Arrangement {
  format: number;
  screen: string;
  shape: string;
  frame: Frame;
  regions: Partial<Record<Region, Role[]>>;
  options: Options;
}

type Sizes = Record<"small" | "medium" | "large", number>;

/** A look's values: its name, family and whether it has a skin; type, brand sizes, space, shape, controls and motion. */
export interface LookValues {
  id: string;
  name: string;
  family: string;
  skin: boolean;
  type: {
    text: string;
    display: string;
    size: Record<"small" | "body" | "lead" | "title", number>;
    weight: Record<"regular" | "strong", number>;
    leading: Record<"tight" | "body", number>;
    tracking: Record<"title" | "body", number>;
  };
  brandSizes: { mark: Sizes; name: Sizes };
  space: number[];
  shape: { control: number; panel: number; line: number };
  control: { height: Record<Density, number>; pad: number };
  motion: { fast: number; base: number; curve: string };
}

/** The names of a palette's colours, in the order Go writes them. */
export const PALETTE = [
  "background", "surface", "text", "textQuiet", "line", "lineStrong", "accent", "accentEdge",
  "onAccent", "focus", "problem", "success", "sunken", "wash", "accentText", "shade",
  "brand", "onBrand", "series1", "series2", "series3", "series4", "series5", "series6",
  "series7", "series8",
] as const;

/** Every colour a screen is painted with, in one mode: the twenty-six of PALETTE, each "#RRGGBB". */
export type Palette = Record<(typeof PALETTE)[number], string>;

/** Whom a screen belongs to: a name, and the kit worn with its label and its marks. */
export interface Brand {
  name: string;
  /** The id of the kit worn. */
  kit?: string;
  /** The kit's label, such as "Evergreen". */
  label?: string;
  /** The mark for light, or for both modes when there is no markDark. */
  mark?: string;
  /** The mark for dark. */
  markDark?: string;
}

/** One screen, ready to draw. */
export interface View {
  format: number;
  screen: string;
  version: string;
  contents: Contents;
  arrangement: Arrangement;
  look: LookValues;
  /** The room the view is drawn with. */
  density: Density;
  /** The person's light or dark, in a view read after sign-in; none before. */
  mode?: ViewMode;
  brand: Brand;
  colours: { light: Palette; dark: Palette };
  draw: string;
}

type Loose = Record<string, unknown>;

function isObject(value: unknown): value is Loose {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function has<T extends object>(o: T, key: PropertyKey): key is keyof T {
  return Object.prototype.hasOwnProperty.call(o, key);
}

/**
 * Reads a view. It throws when the view or its contents are missing or not
 * format 1, its room is not one of DENSITIES, it has a mode that is not one
 * of MODES, a field is of a kind this page
 * does not know or is a choice whose options are neither none nor 2 to 8, the
 * look lacks its name, family or skin, or a palette lacks one of its twenty-six
 * colours. An arrangement with a frame, region, role or option this page does
 * not know is replaced by fallbackArrangement, and fellBack is set.
 */
export function parseView(json: unknown): { view: View; fellBack: boolean } {
  if (!isObject(json) || json.format !== 1) {
    throw new Error("the view is not format 1");
  }
  if (!(DENSITIES as readonly unknown[]).includes(json.density)) {
    throw new Error("the view has no room this page knows");
  }
  if (Object.hasOwn(json, "mode") && !(MODES as readonly unknown[]).includes(json.mode)) {
    throw new Error("the view has a mode this page does not know");
  }
  const contents = json.contents;
  if (!isObject(contents) || contents.format !== 1) {
    throw new Error("the view has no contents of format 1");
  }
  if (!Array.isArray(contents.steps) || contents.steps.length === 0) {
    throw new Error("the view's contents have no step");
  }
  for (const step of contents.steps as unknown[]) {
    const fields = isObject(step) ? step.fields : undefined;
    if (isObject(step) && step.submit !== undefined && (
      typeof step.submit !== "string" || !step.submit || !Array.isArray(fields) || !fields.length ||
      !Array.isArray(step.actions) || !step.actions.some(a => isObject(a) && a.id === step.submit)
    )) throw new Error("the view has an invalid submit action");
    for (const field of Array.isArray(fields) ? (fields as unknown[]) : []) {
      if (!isObject(field) || !readableField(field)) {
        throw new Error("the view's contents have a field this page cannot read");
      }
    }
  }
  const look = json.look;
  if (!isObject(look) || typeof look.name !== "string" || typeof look.family !== "string" || typeof look.skin !== "boolean") {
    throw new Error("the view's look has no name, family or skin");
  }
  const colours = json.colours;
  if (!isObject(colours) || !wholePalette(colours.light) || !wholePalette(colours.dark)) {
    throw new Error("the view's colours lack a palette or a colour of one");
  }
  const c = contents as unknown as Contents;
  const known = knownArrangement(json.arrangement, c);
  const view = { ...json, brand: brandOf(json.brand), contents: c, arrangement: known ?? fallbackArrangement(c) } as unknown as View;
  return { view, fellBack: known === undefined };
}

/** The brand with its name and those of its kit, label and marks that are texts; the rest is left out. */
function brandOf(b: unknown): unknown {
  if (!isObject(b)) return b;
  const brand: Loose = { name: b.name };
  for (const key of ["kit", "label", "mark", "markDark"] as const) {
    if (typeof b[key] === "string") brand[key] = b[key];
  }
  return brand;
}

/** Whether the palette has each of the twenty-six colours, as a string. */
function wholePalette(p: unknown): boolean {
  return isObject(p) && PALETTE.every((name) => typeof p[name] === "string");
}

/** Whether the field is of a known kind, and only a choice has options: none, or 2 to 8. */
function readableField(f: Loose): boolean {
  if (!(KINDS as readonly unknown[]).includes(f.kind)) return false;
  if (f.validation !== undefined && (f.kind !== (f.validation === "eightDigits" ? "code" : f.validation === "document" ? "multiline" : "text") || !(VALIDATION as readonly unknown[]).includes(f.validation))) return false;
  if (f.options === undefined) return true;
  return f.kind === "choice" && Array.isArray(f.options) && f.options.length >= 2 && f.options.length <= 8;
}

/**
 * Returns the arrangement when this page knows every part of it and it places
 * every role the contents use, or undefined.
 */
function knownArrangement(a: unknown, c: Contents): Arrangement | undefined {
  if (!isObject(a) || a.format !== 1 || typeof a.frame !== "string" || !has(FRAMES, a.frame)) {
    return undefined;
  }
  const inFrame: readonly string[] = FRAMES[a.frame];
  const regions = a.regions;
  if (!isObject(regions)) {
    return undefined;
  }
  const placed = new Set<string>();
  for (const [region, roles] of Object.entries(regions)) {
    if (!inFrame.includes(region) || !Array.isArray(roles)) {
      return undefined;
    }
    for (const role of roles) {
      if (typeof role !== "string" || !(ROLES as readonly string[]).includes(role)) {
        return undefined;
      }
      placed.add(role);
    }
  }
  if (!rolesOf(c).every((role) => placed.has(role))) {
    return undefined;
  }
  const options = a.options;
  if (!isObject(options)) {
    return undefined;
  }
  for (const name of Object.keys(options)) {
    if (!has(OPTIONS, name)) {
      return undefined;
    }
  }
  for (const [name, values] of Object.entries(OPTIONS)) {
    if (!(values as readonly unknown[]).includes(options[name])) {
      return undefined;
    }
  }
  return a as unknown as Arrangement;
}

/** The roles the contents use: brand and title always, the rest when a step uses them. */
export function rolesOf(c: Contents): Role[] {
  const used = new Set<Role>(["brand", "title"]);
  for (const s of c.steps) {
    if (s.lead) used.add("lead");
    if (s.notices?.length) used.add("notices");
    if (s.fields?.length) used.add("fields");
    if (s.actions?.length) used.add("actions");
    if (s.facts?.length) used.add("facts");
    if (s.collection) used.add("collection");
    for (const role of PIECE_ROLES) if (s[role]) used.add(role);
  }
  return ROLES.filter((r) => used.has(r));
}

/**
 * The arrangement the page draws when it cannot draw the view's own: the
 * frame center, every role the contents use in main in reading order, notices
 * directly before the first of fields and actions (before the title when
 * there is neither), and the options of the starter centered-plain, each
 * piece drawn its first way; as the starters do, a screen with a piece takes
 * the wide column, where its picture has room. The shape is left empty: the
 * page does not need it.
 */
export function fallbackArrangement(contents: Contents): Arrangement {
  const used = rolesOf(contents);
  const piece = used.some((r) => (PIECE_ROLES as readonly Role[]).includes(r));
  const main = MAIN_ORDER.filter((r) => used.includes(r));
  if (used.includes("notices")) {
    let at = main.findIndex((r) => r === "fields" || r === "actions");
    if (at < 0) {
      at = main.indexOf("title");
    }
    main.splice(at, 0, "notices");
  }
  return {
    format: 1,
    screen: contents.screen,
    shape: "",
    frame: "center",
    regions: { main },
    options: {
      align: "start",
      surface: "plain",
      width: piece ? "wide" : "narrow",
      actions: "full",
      alternatives: "divider",
      notices: "inline",
      brand: "mark-and-name",
      brandSize: "small",
      progress: "none",
      asideSide: "start",
      collection: "cards",
      figures: "tiles",
      shares: "pie",
      calendar: "month",
      links: "web",
      process: "across",
      groups: "board",
    },
  };
}
