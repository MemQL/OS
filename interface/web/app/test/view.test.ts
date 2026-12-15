import { test, ok, same } from "./harness";
import { parseView, ROLES } from "../src/view";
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
  raw.arrangement.options.density = "huge";
  ok(parseView(raw).fellBack, "did not fall back");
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

test("the page knows the eleven roles", () => {
  same(
    ROLES,
    ["brand", "title", "lead", "notices", "fields", "actions", "alternatives", "facts", "progress", "legal", "collection"],
    "roles",
  );
});

test("a view with facts, a collection and a choice parses", () => {
  const { view, fellBack } = parseView(builtinCopy("os/screens"));
  ok(!fellBack, "fell back");
  const manage = view.contents.steps.find((s) => s.id === "manage");
  ok(manage, "no step manage");
  same(manage.collection?.actions?.map((a) => [a.id, a.toggle ?? false]),
    [["like", true], ["dislike", true], ["make-default", false]], "the collection's actions");
  same(manage.fields?.map((f) => [f.kind, f.does, f.options?.length ?? 0]),
    [["choice", "pickScreen", 0], ["choice", "pickLook", 0], ["choice", "pickMode", 2]], "the choices");
  const home = parseView(builtinCopy("os/home")).view;
  same(home.contents.steps[1]?.facts?.map((f) => f.id), ["name", "account", "role"], "home's facts");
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

test("the golden view carries sixteen colours in each mode and the look's name, family and skin", () => {
  const { view } = parseView(copy());
  for (const mode of ["light", "dark"] as const) {
    same(Object.keys(view.colours[mode]).length, 16, `${mode}: colours`);
    for (const name of ["sunken", "wash", "accentText", "shade"] as const) {
      ok(/^#[0-9A-F]{6}$/.test(view.colours[mode][name]), `${mode}: ${name} is ${view.colours[mode][name]}`);
    }
  }
  same([view.look.name, view.look.family, view.look.skin], ["Quiet", "plain", false], "the look");
});

test("a palette that lacks one of the sixteen colours is refused", () => {
  for (const mode of ["light", "dark"]) {
    for (const name of ["sunken", "wash", "accentText", "shade", "background"]) {
      const raw = copy();
      delete raw.colours[mode][name];
      ok(refused(raw), `parseView read a ${mode} palette without ${name}`);
    }
  }
  const raw = copy();
  raw.colours.dark.wash = 7;
  ok(refused(raw), "parseView read a wash that is not a string");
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
