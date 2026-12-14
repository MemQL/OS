import { test, ok, same } from "./harness";
import { parseView, ROLES } from "../src/view";
import golden from "./data/view.sign-in.json";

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
