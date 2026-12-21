// The page of make test-looks: it asks the server that serves it for a job,
// draws the job's views the plain way as the product does, measures each
// drawing, reports what it found, and asks again until no job is left.
// testdata/browser/looks_test.go makes the jobs and prints the findings.
import { parseView, type View } from "../src/view";
import type { FlowState } from "../src/state";
import type { Mode, Shell } from "../src/draw/way";
import { plain } from "../src/draw/plain/plain";
import { withDirectory } from "../src/flow/navigation";
import { wearSkin } from "../src/draw/plain/skin";
import { mountToMeasure, stage, unstage } from "./fixtures";
import { statesOf } from "./looks.states";
import { contrastFindings, fitFindings, focusFindings, glareFindings, markFindings, type Finding } from "./measure";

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
  /** The shell the signed-in page draws around the screen, if it draws one. */
  shell?: Shell;
}

/** A finding: where in the run, and what. */
interface Found {
  where: string;
  what: string;
  /** The rule. */
  kind: Finding["kind"];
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

/** How long the measurement waits for a skin's file, whatever the page waits. */
const SKIN_LOAD_LIMIT_MS = 30_000;

/** Wears the look's skin, and fails when a look that has one could not load it. */
async function wear(view: View): Promise<void> {
  await wearSkin(view.look);
  if (!view.look.skin) return;
  const href = `/skin/${encodeURIComponent(view.look.id)}.css`;
  const link = [...document.head.querySelectorAll<HTMLLinkElement>('link[rel="stylesheet"]')].find((l) => l.getAttribute("href") === href);
  // The page's own wait is short; a slow machine may need longer to fetch the file.
  if (link && !link.sheet) {
    await new Promise<void>((done) => {
      const timer = setTimeout(done, SKIN_LOAD_LIMIT_MS);
      const end = () => {
        clearTimeout(timer);
        done();
      };
      link.addEventListener("load", end, { once: true });
      link.addEventListener("error", end, { once: true });
      if (link.sheet) end();
    });
  }
  if (!link?.sheet || link.sheet.cssRules.length === 0) throw new Error(`the skin ${href} did not load`);
}

/**
 * Draws and measures every view of the job, and says what it found. A
 * screen of the workspace is drawn inside its shell, Home with the list of
 * apps the page adds to it; at its sample it is drawn again with the shell's
 * menus open: the person's menu, and the navigation where it is folded.
 */
async function run(job: Job): Promise<Result> {
  const views = job.views.map(read).map((v) => (job.shell && v.screen === "os/home" ? withDirectory(v) : v));
  const previews = job.previews.map(read);
  if (views[0]) await wear(views[0]);
  const findings = new Map<string, Found>();
  const notMeasured = new Set<string>();
  let drawings = 0;
  let texts = 0;
  const note = (where: string, fs: Finding[]) => {
    for (const f of fs) findings.set(`${where}\n${f.message}`, { where, what: f.message, kind: f.kind, ...(f.glare ? { glare: f.glare } : {}) });
  };
  const widest = Math.max(...job.widths);
  try {
    for (const [v, view] of views.entries()) {
      for (const mode of job.modes) {
        for (const { name, state } of statesOf(view, previews, mode, job.sample)) {
          for (const [width, open] of job.widths.flatMap((w) => (job.shell && name.endsWith(", sample") ? [[w, false], [w, true]] as const : [[w, false]] as const))) {
            const host = stage(width);
            const room = job.kind === "fit" ? [`room ${view.density}`] : [];
            const menus = open ? ["menus open"] : [];
            const where = [job.look, job.kit, mode, job.screen, view.version.slice(0, 8), name, ...menus, ...room, `${width} pixels`].join(" / ");
            // What a person sees: every piece drawn, not a heading waiting for its bundle; a piece that failed cannot be measured.
            const { drawing, cannot } = await mountToMeasure(host, () => plain.mount(host, view, state, () => {}, { mode, shell: job.shell }));
            if (job.shell && !host.querySelector("header")) throw new Error(`${job.screen}: the shell was not drawn`);
            if (open)
              for (const b of host.querySelectorAll<HTMLButtonElement>("button[aria-expanded]"))
                if (b.checkVisibility() && b.getAttribute("aria-expanded") === "false") b.click();
            note(where, cannot.map((message) => ({ kind: "cannot", message })));
            if (job.kind === "contrast") {
              const got = contrastFindings(host);
              texts += got.texts;
              note(where, got.findings);
              for (const n of got.notMeasured) notMeasured.add(`${job.screen}: ${n}`);
              note(where, markFindings(host));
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
