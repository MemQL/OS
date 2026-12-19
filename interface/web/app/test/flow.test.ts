// A flow's core: what a flow hands the drawing to show, across steps and resets.
import { test, same } from "./harness";
import { fakePorts, settled, watched } from "./fakes";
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

test("a flow that starts with an action starts again after a reset, whatever its gate says", async () => {
  const clock = fakePorts().clock;
  const started: string[] = [];
  const answers: ((v: void) => void)[] = [];
  const flow = makeFlow(
    clock,
    "first",
    [],
    async (core, does) => {
      if (does !== "begin") return;
      await core.run(async ({ live }) => {
        started.push(core.state().step);
        await new Promise<void>((resolve) => answers.push(resolve));
        if (live()) core.go("arrived");
      });
    },
    "begin",
  );
  same(started.length, 1, "starts at once");
  // A reset while the first run is still going, at the same moment it started.
  flow.reset();
  same(started.length, 2, "starts again after a reset while a run is going, within the pause");
  answers[1]!();
  await settled();
  same(flow.state().step, "arrived", "the new run arrives");
  flow.reset();
  same([started.length, flow.state().step], [3, "first"], "starts again within the pause of the last start");
  answers[0]!();
  await settled();
  same(flow.state().step, "first", "the stopped run changes nothing");
});

test("the shared behavior checks a form before any drawing can send an action", async()=>{
  const {show}=await import("../src/flow/flow");
  const {viewOf,stateAt}=await import("./fixtures");
  const view=viewOf("email-sign-in",0,"quiet","neutral");
  const seen:string[]=[];
  let dispatch!:(does:string, values:Record<string,string>)=>void;
  const drawing=show({
    id:"test", roles:[], frames:[], canRun:()=>true,
    mount(_host,_view,_state,act){
      dispatch=act;
      return {update(){},destroy(){}};
    }
  },document.createElement("div"),view,{
    state:()=>stateAt("email"),watch:()=>()=>{},reset(){},
    act:async does=>{seen.push(does);}
  });
  dispatch("sendLink",{});
  dispatch("sendLink",{email:"invalid"});
  same(seen,[],"renderer cannot skip the shared check");
  dispatch("backEmail",{});
  dispatch("sendLink",{email:"user@example.org"});
  same(seen,["backEmail","sendLink"],"navigation and valid submission");
  drawing.destroy();
});
