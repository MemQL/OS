// A flow ends the same whether a test drives it or a person presses the
// buttons of a drawing: the drawing adds nothing and loses nothing.
import { test, ok, same } from "./harness";
import { fakePorts, settled, watched } from "./fakes";
import { stage, unstage, viewOf } from "./fixtures";
import type { Flow } from "../src/flow/flow";
import { show } from "../src/flow/flow";
import { signInFlow } from "../src/flow/signin";
import { addPasskeyFlow } from "../src/flow/addpasskey";
import { plain } from "../src/draw/plain/plain";

/** How one run went: the port calls, the steps seen, the last state and how the flow ended. */
interface Run {
  calls: string[];
  steps: string[];
  last: unknown;
  ends: string[];
}

/** A script: the screen, a new flow on fake ports, and what the person does. */
interface ScriptOf {
  screen: string;
  flow(ports: ReturnType<typeof fakePorts>, ends: string[]): Flow;
  /** Each press, with what is typed before it. */
  presses: { does: string; typed?: Record<string, string> }[];
}

const scripts: ScriptOf[] = [
  {
    screen: "sign-in",
    flow: (ports, ends) => signInFlow(ports, { signedIn: (s) => ends.push(`signedIn ${s.accessToken}`) }),
    presses: [{ does: "passkeySignIn" }],
  },
  {
    screen: "add-passkey",
    flow: (ports, ends) => addPasskeyFlow(ports, "abc", { goSignIn: () => ends.push("goSignIn") }),
    presses: [{ does: "passkeyCreate", typed: { label: "My Mac" } }, { does: "goSignIn" }],
  },
];

/** Runs the script by calling act. */
async function direct(script: ScriptOf): Promise<Run> {
  const ports = fakePorts();
  const ends: string[] = [];
  const flow = script.flow(ports, ends);
  const { steps } = watched(flow);
  for (const p of script.presses) await flow.act(p.does, p.typed ?? {});
  return { calls: ports.calls, steps, last: flow.state(), ends };
}

/** Runs the script by typing in and pressing the buttons of the starter drawn the plain way. */
async function drawn(script: ScriptOf, starter: number): Promise<Run> {
  const ports = fakePorts();
  const ends: string[] = [];
  const flow = script.flow(ports, ends);
  const { steps } = watched(flow);
  const host = stage(1280);
  const drawing = show(plain, host, viewOf(script.screen, starter, "quiet", "neutral"), flow);
  try {
    for (const p of script.presses) {
      for (const [id, value] of Object.entries(p.typed ?? {})) {
        const input = host.querySelector<HTMLInputElement>(`#${id}`);
        ok(input, `no field ${id} at ${flow.state().step}`);
        input.value = value;
        input.dispatchEvent(new Event("input", { bubbles: true }));
      }
      const button = host.querySelector<HTMLButtonElement>(`button[data-does="${p.does}"]`);
      ok(button, `no button for ${p.does} at ${flow.state().step}`);
      button.click();
      await settled();
    }
    return { calls: [...ports.calls], steps: [...steps], last: flow.state(), ends: [...ends] };
  } finally {
    drawing.destroy();
    flow.reset();
    same(host.childNodes.length, 0, "what the drawing left after destroy");
  }
}

test("the same script gives the same calls and the same end, with and without drawing", async () => {
  try {
    for (const script of scripts) {
      const want = await direct(script);
      ok(want.ends.length > 0, `${script.screen} did not end`);
      for (const starter of [0, 2, 6]) {
        same(await drawn(script, starter), want, `${script.screen}, starter ${starter}`);
      }
    }
  } finally {
    unstage();
  }
});
