// A flow's core: what a flow hands the drawing to show, across steps and resets.
import { test, same } from "./harness";
import { fakePorts, watched } from "./fakes";
import { makeFlow, type Core } from "../src/flow/flow";

/** A flow whose act runs the test's own steps on its core. */
function flowWith(steps: (core: Core, does: string) => void) {
  return makeFlow(fakePorts().clock, "first", [], async (core, does) => steps(core, does));
}

test("a flow keeps what it shows from one step to the next", async () => {
  const flow = flowWith((core, does) => {
    if (does === "show") core.show({ facts: { name: "Ada" }, items: [{ id: "a", label: "A" }] });
    if (does === "more") core.show({ options: { pick: [{ id: "x", label: "X" }] } });
    if (does === "next") core.go("second");
  });
  await flow.act("show");
  await flow.act("next");
  same(flow.state().step, "second", "the step");
  same(flow.state().facts, { name: "Ada" }, "the facts after a step");
  same(flow.state().items, [{ id: "a", label: "A" }], "the items after a step");
  await flow.act("more");
  same(flow.state().facts, { name: "Ada" }, "facts not named are kept");
  same(flow.state().options, { pick: [{ id: "x", label: "X" }] }, "the options");
});

test("a flow's reset clears what it shows", async () => {
  const flow = flowWith((core, does) => {
    if (does === "show") core.show({ facts: { name: "Ada" }, options: { pick: [] }, items: [] });
  });
  await flow.act("show");
  flow.reset();
  const s = flow.state();
  same([s.step, s.facts, s.options, s.items], ["first", undefined, undefined, undefined], "after the reset");
});

test("showing facts tells the watchers once", async () => {
  const flow = flowWith((core, does) => {
    if (does === "show") core.show({ facts: { name: "Ada", role: "Owner" } });
  });
  const seen = watched(flow);
  await flow.act("show");
  same(seen.states.length, 1, "states seen");
  same(seen.states[0]!.facts, { name: "Ada", role: "Owner" }, "the facts seen");
  same(seen.states[0]!.step, "first", "the step seen");
});
