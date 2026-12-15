// The page of make test-looks: it asks the server that serves it for a job,
// draws the job's views the plain way as the product does, measures each
// drawing, reports what it found, and asks again until no job is left.
// testdata/browser/looks_test.go makes the jobs and prints the findings.
import { parseView, type View } from "../src/view";
import type { FlowState } from "../src/state";
import type { Mode } from "../src/draw/way";
import { plain } from "../src/draw/plain/plain";
import { wearSkin } from "../src/draw/plain/skin";
import { stage, stateAt, supplied, unstage } from "./fixtures";
import { contrastFindings, fitFindings, focusFindings, glareFindings, type Finding } from "./measure";

/** One job, as looks_test.go makes it. */
interface Job {
  id: number;
  kind: "contrast" | "fit";
  look: string;
  kit: string;
  screen: string;
  modes: Exclude<Mode, "auto">[];
  widths: number[];
  views: unknown[];
  previews: unknown[];
  /** The state a gallery draws the screen with at its step, if it has one. */
  sample?: Partial<FlowState> & { step: string };
  /** Measure the focus ring of each control, in the first view at the widest width. */
  focus?: boolean;
}

/** A finding: where in the run, and what. */
interface Found {
  where: string;
  what: string;
  /** For glare, its cause apart from its numbers. */
  glare?: Finding["glare"];
}

interface Result {
  id: number;
  drawings: number;
  /** How many pieces of text were read, for contrast. */
  texts: number;
  findings: Found[];
  notMeasured: string[];
  error?: string;
}

/** Reads a view the way the page does, and refuses one the page would not draw as it is. */
function read(json: unknown): View {
  const { view, fellBack } = parseView(json);
  if (fellBack) throw new Error(`${view.screen} ${view.version.slice(0, 8)} fell back to the built-in arrangement`);
  return view;
}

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
function statesOf(view: View, previews: View[], mode: Exclude<Mode, "auto">, sample?: Job["sample"]): { name: string; state: FlowState }[] {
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

/** Wears the look's skin, and fails when a look that has one could not load it. */
async function wear(view: View): Promise<void> {
  await wearSkin(view.look);
  if (!view.look.skin) return;
  const href = `/skin/${encodeURIComponent(view.look.id)}.css`;
  const link = [...document.head.querySelectorAll<HTMLLinkElement>('link[rel="stylesheet"]')].find((l) => l.getAttribute("href") === href);
  if (!link?.sheet || link.sheet.cssRules.length === 0) throw new Error(`the skin ${href} did not load`);
}

/** Draws and measures every view of the job, and says what it found. */
async function run(job: Job): Promise<Result> {
  const views = job.views.map(read);
  const previews = job.previews.map(read);
  if (views[0]) await wear(views[0]);
  const findings = new Map<string, Found>();
  const notMeasured = new Set<string>();
  let drawings = 0;
  let texts = 0;
  const note = (where: string, fs: Finding[]) => {
    for (const f of fs) findings.set(`${where}\n${f.message}`, { where, what: f.message, ...(f.glare ? { glare: f.glare } : {}) });
  };
  const widest = Math.max(...job.widths);
  try {
    for (const [v, view] of views.entries()) {
      for (const mode of job.modes) {
        for (const { name, state } of statesOf(view, previews, mode, job.sample)) {
          for (const width of job.widths) {
            const host = stage(width);
            const drawing = plain.mount(host, view, state, () => {}, { mode });
            const room = job.kind === "fit" ? [`room ${view.density}`] : [];
            const where = [job.look, job.kit, mode, job.screen, view.version.slice(0, 8), name, ...room, `${width} pixels`].join(" / ");
            if (job.kind === "contrast") {
              const got = contrastFindings(host);
              texts += got.texts;
              note(where, got.findings);
              for (const n of got.notMeasured) notMeasured.add(`${job.screen}: ${n}`);
              if (mode === "dark") note(where, glareFindings(host));
              if (job.focus && v === 0 && width === widest) note(where, focusFindings(host));
            } else {
              note(where, fitFindings(host));
            }
            drawing.destroy();
            drawings++;
          }
        }
      }
    }
  } finally {
    unstage();
  }
  return { id: job.id, drawings, texts, findings: [...findings.values()], notMeasured: [...notMeasured] };
}

for (;;) {
  const answer = await fetch("/next");
  if (answer.status !== 200) break;
  const job = (await answer.json()) as Job;
  let result: Result;
  try {
    result = await run(job);
  } catch (e) {
    result = { id: job.id, drawings: 0, texts: 0, findings: [], notMeasured: [], error: e instanceof Error ? e.message : String(e) };
  }
  await fetch("/done", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(result) });
}
