import { test, ok, same } from "./harness";
import { fallbackArrangement, parseView, PIECE_ROLES, ROLES, rolesOf, type Contents, type PieceRole } from "../src/view";
import golden from "./data/view.sign-in.json";
import builtin from "../src/builtin/views.json";

/** A fresh copy of the built-in view of the screen, to change. */
function builtinCopy(screen: string): any {
  return JSON.parse(JSON.stringify((builtin as Record<string, unknown>)[screen]));
}

/** A fresh copy of the golden view, to change. */
function copy(): any {
  return JSON.parse(JSON.stringify(golden));
}

test("the golden view parses", () => {
  const { view, fellBack } = parseView(copy());
  ok(!fellBack, "fell back");
  same(view.arrangement.frame, "split", "frame");
});

test("an unknown frame falls back to the built-in arrangement", () => {
  const raw = copy();
  raw.arrangement.frame = "spiral";
  const { view, fellBack } = parseView(raw);
  ok(fellBack, "did not fall back");
  same(view.arrangement.frame, "center", "frame");
  same(view.arrangement.regions.main?.[0], "brand", "first role in main");
});

test("an unknown option value falls back", () => {
  const raw = copy();
  raw.arrangement.options.collection = "huge";
  ok(parseView(raw).fellBack, "did not fall back");
});

test("a list is drawn as cards, tiles or rows, and the golden view as cards", () => {
  same(parseView(copy()).view.arrangement.options.collection, "cards", "the golden view's collection");
  for (const way of ["cards", "tiles", "rows"]) {
    const raw = copy();
    raw.arrangement.options.collection = way;
    const { view, fellBack } = parseView(raw);
    ok(!fellBack, `collection ${way} fell back`);
    same(view.arrangement.options.collection, way, "collection");
  }
  const raw = copy();
  delete raw.arrangement.options.collection;
  ok(parseView(raw).fellBack, "an arrangement without collection did not fall back");
});

test("room is the view's, not an option of the arrangement", () => {
  const raw = copy();
  raw.arrangement.options.density = "normal";
  ok(parseView(raw).fellBack, "an arrangement with density did not fall back");
  same(fallbackArrangement(parseView(copy()).view.contents).options.collection, "cards", "the built-in arrangement's collection");
  ok(!("density" in fallbackArrangement(parseView(copy()).view.contents).options), "the built-in arrangement has density");
});

test("a view carries its room, and one without a room it knows is refused", () => {
  same(parseView(copy()).view.density, "normal", "the golden view's room");
  for (const density of ["compact", "normal", "roomy"]) {
    const raw = copy();
    raw.density = density;
    same(parseView(raw).view.density, density, "the room");
  }
  for (const density of [undefined, "huge", "Roomy", "", 2]) {
    const raw = copy();
    if (density === undefined) delete raw.density;
    else raw.density = density;
    let threw = false;
    try {
      parseView(raw);
    } catch {
      threw = true;
    }
    ok(threw, `parseView read a view whose room is ${JSON.stringify(density)}`);
  }
});

test("a view with no contents is refused", () => {
  let threw = false;
  try {
    parseView({ format: 1 });
  } catch {
    threw = true;
  }
  ok(threw, "parseView did not throw");
});

test("the page knows the seventeen roles, the six pieces last", () => {
  same(
    ROLES,
    ["brand", "title", "lead", "notices", "fields", "actions", "alternatives", "facts", "progress", "legal", "collection",
      "figures", "shares", "calendar", "links", "process", "groups"],
    "roles",
  );
  same(PIECE_ROLES, ["figures", "shares", "calendar", "links", "process", "groups"], "the pieces' roles");
});

/** Each piece's option and its values, the first the one for a screen without the piece. */
const PIECE_OPTIONS: Record<PieceRole, string[]> = {
  figures: ["tiles", "hero", "grid", "table"],
  shares: ["pie", "bars", "parts", "table"],
  calendar: ["month", "week", "agenda", "line"],
  links: ["web", "layers", "outline", "table"],
  process: ["across", "down", "lanes", "steps"],
  groups: ["board", "panes", "table"],
};

/** The golden view with the piece of the role in its first step, placed last in main, its option the value. */
function withPiece(role: PieceRole, value: string): any {
  const raw = copy();
  raw.contents.steps[0][role] = { id: `the-${role}`, label: "Numbers", empty: "Nothing yet.", ...(role === "groups" ? { does: "movePerson" } : {}) };
  raw.arrangement.regions.main.push(role);
  raw.arrangement.options[role] = value;
  return raw;
}

test("a view whose contents use a piece parses, its arrangement kept, in each value of the piece's option", () => {
  for (const role of PIECE_ROLES) {
    for (const value of PIECE_OPTIONS[role]) {
      const { view, fellBack } = parseView(withPiece(role, value));
      ok(!fellBack, `${role} ${value} fell back`);
      same(view.arrangement.options[role], value, `the option ${role}`);
      ok(view.arrangement.regions.main?.includes(role), `${role} is not in main`);
      same(view.contents.steps[0]?.[role]?.label, "Numbers", `the ${role} piece's label`);
    }
  }
  const groups = parseView(withPiece("groups", "board")).view;
  same(groups.contents.steps[0]?.groups?.does, "movePerson", "what a move in groups does");
});

test("an arrangement that lacks a piece's option, or takes another value, falls back", () => {
  for (const role of PIECE_ROLES) {
    const raw = copy();
    delete raw.arrangement.options[role];
    ok(parseView(raw).fellBack, `an arrangement without ${role} did not fall back`);
    ok(parseView(withPiece(role, "spiral")).fellBack, `${role} spiral did not fall back`);
  }
  same(parseView(copy()).view.arrangement.options.figures, "tiles", "the golden view's figures");
});

test("a view that leaves out a piece its contents use falls back, and the built-in arrangement places it", () => {
  for (const role of PIECE_ROLES) {
    const raw = withPiece(role, PIECE_OPTIONS[role][0]!);
    raw.arrangement.regions.main = raw.arrangement.regions.main.filter((r: string) => r !== role);
    const { view, fellBack } = parseView(raw);
    ok(fellBack, `${role}: did not fall back`);
    ok(view.arrangement.regions.main?.includes(role), `${role}: the built-in arrangement does not place it`);
  }
});

test("the roles of contents with pieces, and the built-in arrangement of them", () => {
  const contents: Contents = {
    format: 1,
    screen: "test/pieces",
    steps: [
      { id: "one", title: "One", lead: "Lead.", fields: [{ id: "note", label: "Note", kind: "text", required: false }],
        figures: { id: "a", label: "A", empty: "None." }, groups: { id: "b", label: "B", empty: "None.", does: "movePerson" } },
      { id: "two", title: "Two", notices: [{ id: "n", tone: "info", text: "Note." }], actions: [{ id: "go", label: "Go", weight: "primary", does: "go" }],
        shares: { id: "c", label: "C", empty: "None." }, calendar: { id: "d", label: "D", empty: "None." },
        links: { id: "e", label: "E", empty: "None." }, process: { id: "f", label: "F", empty: "None." } },
    ],
  };
  same(rolesOf(contents), ["brand", "title", "lead", "notices", "fields", "actions",
    "figures", "shares", "calendar", "links", "process", "groups"], "the roles");
  const a = fallbackArrangement(contents);
  same(a.regions.main, ["brand", "title", "lead", "figures", "shares", "calendar", "links", "process", "groups",
    "notices", "fields", "actions"], "main of the built-in arrangement");
  for (const role of PIECE_ROLES) {
    same(a.options[role], PIECE_OPTIONS[role][0], `the built-in ${role}`);
  }
  // As the starters do: a screen with a piece takes the wide column, where a picture has room.
  same(a.options.width, "wide", "the built-in width of a screen with a piece");
  same(fallbackArrangement({ format: 1, screen: "test/none", steps: [{ id: "one", title: "One" }] }).options.width, "narrow",
    "the built-in width of a screen with no piece");
  const none = rolesOf({ format: 1, screen: "test/none", steps: [{ id: "one", title: "One" }] });
  same(none, ["brand", "title"], "the roles of contents with no piece");
  for (const role of PIECE_ROLES) {
    same(fallbackArrangement({ format: 1, screen: "test/none", steps: [{ id: "one", title: "One" }] }).options[role],
      PIECE_OPTIONS[role][0], `the built-in ${role} with no piece`);
  }
});

test("a view with facts, a collection and a choice parses", () => {
  const { view, fellBack } = parseView(builtinCopy("os/screens"));
  ok(!fellBack, "fell back");
  const manage = view.contents.steps.find((s) => s.id === "manage");
  ok(manage, "no step manage");
  same(manage.collection?.actions?.map((a) => [a.id, a.toggle ?? false]),
    [["like", true], ["dislike", true], ["use-mine", false], ["make-default", false]], "the collection's actions");
  same(manage.fields?.map((f) => [f.kind, f.does, f.options?.length ?? 0]),
    [["choice", "pickScreen", 0], ["choice", "pickLook", 0], ["choice", "pickRoom", 3], ["choice", "pickMode", 2]], "the choices");
  const home = parseView(builtinCopy("os/home")).view;
  same(home.contents.steps[1]?.facts?.map((f) => f.id), ["name", "account", "role", "recovery"], "home's facts");
});

test("a view whose choice has one option falls back", () => {
  const raw = builtinCopy("os/screens");
  const mode = raw.contents.steps.find((s: any) => s.id === "manage").fields.find((f: any) => f.id === "mode");
  mode.options = [mode.options[0]];
  let threw = false;
  try {
    parseView(raw);
  } catch {
    threw = true;
  }
  ok(threw, "parseView read a choice of one option, so the page would not draw its built-in view");
});

test("a field of a kind the page does not know falls back", () => {
  const raw = copy();
  raw.contents.steps[0].fields = [{ id: "pick", label: "Pick", kind: "slider", required: true }];
  let threw = false;
  try {
    parseView(raw);
  } catch {
    threw = true;
  }
  ok(threw, "parseView read a field of kind slider");
});

test("the built-in arrangement places a list screen's facts and collection", () => {
  for (const screen of ["os/home", "os/screens"]) {
    const raw = builtinCopy(screen);
    raw.arrangement.frame = "spiral";
    const { view, fellBack } = parseView(raw);
    ok(fellBack, `${screen}: did not fall back`);
    const want = screen === "os/home" ? "facts" : "collection";
    ok(view.arrangement.regions.main?.includes(want), `${screen}: main has no ${want}`);
  }
});

test("a view that leaves out its collection's role falls back", () => {
  const raw = builtinCopy("os/screens");
  raw.arrangement.regions.main = raw.arrangement.regions.main.filter((r: string) => r !== "collection");
  ok(parseView(raw).fellBack, "did not fall back");
});

/** Whether parseView throws on the view. */
function refused(raw: unknown): boolean {
  try {
    parseView(raw);
  } catch {
    return true;
  }
  return false;
}

test("the golden view carries twenty-six colours in each mode and the look's name, family and skin", () => {
  const { view } = parseView(copy());
  for (const mode of ["light", "dark"] as const) {
    same(Object.keys(view.colours[mode]).length, 26, `${mode}: colours`);
    for (const name of ["sunken", "wash", "accentText", "shade", "brand", "onBrand", "series1", "series8"] as const) {
      ok(/^#[0-9A-F]{6}$/.test(view.colours[mode][name]), `${mode}: ${name} is ${view.colours[mode][name]}`);
    }
  }
  same([view.look.name, view.look.family, view.look.skin], ["Quiet", "plain", false], "the look");
});

test("a palette that lacks one of the twenty-six colours is refused", () => {
  for (const mode of ["light", "dark"]) {
    for (const name of ["sunken", "wash", "accentText", "shade", "brand", "onBrand", "background", "series1", "series8"]) {
      const raw = copy();
      delete raw.colours[mode][name];
      ok(refused(raw), `parseView read a ${mode} palette without ${name}`);
    }
  }
  const raw = copy();
  raw.colours.dark.wash = 7;
  ok(refused(raw), "parseView read a wash that is not a string");
  const brand = copy();
  brand.colours.light.onBrand = null;
  ok(refused(brand), "parseView read an onBrand that is not a string");
  const none = copy();
  delete none.colours.light;
  ok(refused(none), "parseView read a view without a light palette");
});

test("a look without its name, family or skin is refused", () => {
  for (const key of ["name", "family", "skin"]) {
    const raw = copy();
    delete raw.look[key];
    ok(refused(raw), `parseView read a look without ${key}`);
  }
  const raw = copy();
  raw.look.skin = "no";
  ok(refused(raw), "parseView read a skin that is not true or false");
});

test("a brand carries its kit, its label and its marks for light and dark, each a text", () => {
  const raw = copy();
  raw.brand = { name: "Example", kit: "evergreen", label: "Evergreen", mark: "data:image/svg+xml,a", markDark: "data:image/svg+xml,b" };
  same(parseView(raw).view.brand, { name: "Example", kit: "evergreen", label: "Evergreen", mark: "data:image/svg+xml,a", markDark: "data:image/svg+xml,b" }, "the brand");
  const odd = copy();
  odd.brand = { name: "Example", kit: 7, label: null, mark: "data:image/svg+xml,a", markDark: { href: "x" } };
  same(parseView(odd).view.brand, { name: "Example", mark: "data:image/svg+xml,a" }, "a brand whose kit, label and dark mark are not texts");
  const none = copy();
  none.brand = { name: "Example" };
  same(parseView(none).view.brand, { name: "Example" }, "a brand with a name alone");
});

test("a view carries the person's mode, none before sign-in, and one with another mode is refused", () => {
  same(parseView(copy()).view.mode, undefined, "the mode of a view before sign-in");
  for (const mode of ["auto", "light", "dark"]) {
    const raw = copy();
    raw.mode = mode;
    same(parseView(raw).view.mode, mode, `the mode ${mode}`);
  }
  for (const mode of ["dim", "Dark", "", 1, null]) {
    const raw = copy();
    raw.mode = mode;
    let threw = false;
    try {
      parseView(raw);
    } catch {
      threw = true;
    }
    ok(threw, `the mode ${JSON.stringify(mode)} was taken`);
  }
});
