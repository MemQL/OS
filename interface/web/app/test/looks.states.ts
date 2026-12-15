// The states make test-looks draws each screen at: test/looks.ts draws
// them, test/measure.test.ts pins them.
import type { View } from "../src/view";
import type { FlowState } from "../src/state";
import type { Mode } from "../src/draw/way";
import { stateAt, supplied } from "./fixtures";

/**
 * Every state the view's screen can be drawn at:
 * - each step as first seen: its text boxes empty, no option chosen;
 * - each step filled: a value in each text box, the first option chosen;
 * - each step once with each of its notices showing, a problem's with a
 *   reference;
 * - the first step busy;
 * - the sample a gallery draws the screen with, at its step.
 * Each is given what a flow supplies, so nothing that can show words is
 * empty: a value for each fact, options for a choice, and three items for a
 * list, each with a preview in the same mode.
 */
export function statesOf(view: View, previews: View[], mode: Exclude<Mode, "auto">, sample?: Partial<FlowState> & { step: string }): { name: string; state: FlowState }[] {
  const out: { name: string; state: FlowState }[] = [];
  const at = (step: string, filled: boolean, notice?: { id: string; reference?: string }): FlowState => {
    const s = view.contents.steps.find((x) => x.id === step)!;
    const given = supplied(view, step);
    const values: Record<string, string> = {};
    if (filled) {
      for (const f of s.fields ?? []) {
        if (f.kind === "choice") {
          const first = f.options?.[0]?.id ?? given.options?.[f.id]?.[0]?.id;
          if (first) values[f.id] = first;
        } else values[f.id] = f.kind === "email" ? "someone@example.com" : f.kind === "code" ? "123456" : "Some words";
      }
    }
    const items = given.items?.map((item, i) => {
      const shown = previews[i % Math.max(1, previews.length)];
      if (!shown) return item;
      const first = shown.contents.steps[0]!.id;
      return { ...item, preview: { view: shown, state: { ...stateAt(first), ...supplied(shown, first) }, mode } };
    });
    return { ...stateAt(step), ...given, ...(items ? { items } : {}), values, ...(notice ? { notice } : {}) };
  };
  for (const s of view.contents.steps) {
    out.push({ name: `step ${s.id}, as first seen`, state: at(s.id, false) });
    out.push({ name: `step ${s.id}, filled`, state: at(s.id, true) });
  }
  for (const s of view.contents.steps) {
    for (const n of s.notices ?? []) {
      const reference = n.tone === "problem" ? "A1B2C3D4" : undefined;
      out.push({ name: `step ${s.id}, notice ${n.id}`, state: at(s.id, true, reference ? { id: n.id, reference } : { id: n.id }) });
    }
  }
  const first = view.contents.steps[0];
  if (first) out.push({ name: `step ${first.id}, busy`, state: { ...at(first.id, true), busy: true } });
  if (sample && view.contents.steps.some((s) => s.id === sample.step)) {
    out.push({ name: `step ${sample.step}, sample`, state: { ...stateAt(sample.step), busy: false, held: false, values: {}, ...sample } });
  }
  return out;
}

