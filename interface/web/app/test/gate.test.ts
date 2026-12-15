// The gate in front of a flow's actions: one run at a time, a pause between
// starts, and a hold after a refusal for too many tries.
import { test, ok, same } from "./harness";
import { fakePorts } from "./fakes";
import { FIRST_HOLD_MS, LONGEST_HOLD_MS, PAUSE_MS, createGate } from "../src/flow/gate";

test("a burst starts one run", async () => {
  const { clock } = fakePorts();
  const gate = createGate(clock, () => {});
  let ran = 0;
  let finish = () => {};
  const work = () => {
    ran++;
    return new Promise<void>((resolve) => (finish = resolve));
  };
  const first = gate.run(work);
  const second = gate.run(work);
  finish();
  same([await first, await second], ["ran", "blocked"], "results");
  same(ran, 1, "runs of the work");
});

test("a fast finish keeps the pause", async () => {
  const { clock } = fakePorts();
  const gate = createGate(clock, () => {});
  const work = async () => {};
  same(await gate.run(work), "ran", "the first run");
  clock.advance(PAUSE_MS - 1);
  same(await gate.run(work), "blocked", "a run 499 ms after the first start");
  clock.advance(1);
  same(await gate.run(work), "ran", "a run 500 ms after the first start");
});

test("a hold blocks until it ends", async () => {
  const { clock } = fakePorts();
  let changed = 0;
  const gate = createGate(clock, () => changed++);
  same(gate.hold(), FIRST_HOLD_MS, "the hold");
  same(FIRST_HOLD_MS, 30000, "the first hold");
  ok(gate.held(), "held after hold()");
  same(await gate.run(async () => {}), "blocked", "a run while held");
  const before = changed;
  clock.advance(30000);
  ok(!gate.held(), "held after 30 seconds");
  ok(changed > before, "changed was not called when the hold ended");
});

test("holds double up to five minutes", () => {
  const { clock } = fakePorts();
  const gate = createGate(clock, () => {});
  const holds: number[] = [];
  for (let i = 0; i < 6; i++) holds.push(gate.hold());
  same(holds, [30000, 60000, 120000, 240000, 300000, 300000], "holds");
  same(LONGEST_HOLD_MS, 300000, "the longest hold");
});

test("a success resets the hold", () => {
  const { clock } = fakePorts();
  const gate = createGate(clock, () => {});
  gate.hold();
  gate.settle();
  same(gate.hold(), 30000, "the hold after a success");
});
