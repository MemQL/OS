// A flow: the steps of a screen as a person moves through them, driven by
// the actions they press, with what it asks of the world going through the
// ports. Any way to draw can drive a flow, and a test can drive one alone.
import type { FlowState } from "../state";
import type { Clock, Failure } from "../ports";
import type { View } from "../view";
import type { Drawing, Mode, Shell, WayToDraw } from "../draw/way";
import { formProblems, submission } from "./forms";
import { createGate, type Gate } from "./gate";

export interface Flow {
  invalid?(missing:boolean):void;
  /** Release timers when the owning page leaves this flow. */
  dispose?():void;
  state(): FlowState;
  /**
   * Does what the action does, when it belongs to the current step; otherwise
   * nothing. item is the id of the item whose action was pressed, if any.
   */
  act(does: string, values?: Record<string, string>, item?: string): Promise<void>;
  /** Calls seen with each new state, until the returned function is called. */
  watch(seen: (state: FlowState) => void): () => void;
  /** Back to the first step, ending anything running. */
  reset(): void;
}

/** A page's title for the view at the state: the step's title, then the brand's name. */
export function titleOf(view: View, state: FlowState): string {
  const step = view.contents.steps.find((s) => s.id === state.step);
  return step ? `${step.title} · ${view.brand.name}` : view.brand.name;
}

/**
 * Mounts the way to draw on the flow and keeps the two in step. With title,
 * it is told the page's title at once and whenever the step changes. destroy()
 * also stops watching.
 */
export function show(
  way: WayToDraw,
  host: HTMLElement,
  view: View,
  flow: Flow,
  options?: { mode?: Mode; inert?: boolean; keepFocus?: boolean; title?: (text: string) => void; shell?: Shell },
): Drawing {
  const { title, ...drawn } = options ?? {};
  const drawing: Drawing = way.mount(host, view, flow.state(), (does, values, item) => {
    const current = flow.state();
    const step = view.contents.steps.find(s => s.id === current.step);
    if (item === undefined && step?.fields?.length && submission(step)?.does === does) {
      const issues = formProblems(step.fields, values, current.options, current.heldFields);
      if (issues.size) {
        flow.invalid?.(step.fields.some(f=>f.required&&issues.has(f.id)&&!values?.[f.id]?.trim()));
        drawing.fieldErrors?.(issues);
        return;
      }
    }
    void flow.act(does, values, item);
  }, drawn);
  let titled = "";
  const retitle = (state: FlowState) => {
    if (!title) return;
    const text = titleOf(view, state);
    if (text !== titled) title((titled = text));
  };
  retitle(flow.state());
  const stop = flow.watch((state) => {
    drawing.update(state);
    retitle(state);
  });
  return {
    update: (state) => drawing.update(state),
    surround: drawing.surround,
    destroy() {
      stop();
      drawing.destroy();
    },
  };
}

/** One run of a flow's action. */
export interface Run {
  /** Aborts when the person cancels or the flow is reset. */
  signal: AbortSignal;
  /** False once the flow has been reset: the run must then change nothing. */
  live(): boolean;
}

/** What a flow hands the drawing to show. */
export type Shown = Pick<FlowState, "facts" | "options" | "items" | "pieces" | "heldFields" | "off">;

/** What a flow's own steps work with. */
export interface Core {
  state(): FlowState;
  /** Moves to the step, with the notice or none, keeping what was typed unless values are given. */
  go(step: string, notice?: FlowState["notice"], values?: Record<string, string>): void;
  /**
   * Sets what the flow hands the drawing to show. What is not named is kept.
   * What is shown stays across steps until it is set again, and reset() clears it.
   */
  show(shown: Shown): void;
  /** Runs the work through the gate. A run that throws ends at the step problem, notice server. */
  run(work: (run: Run) => Promise<void>): Promise<void>;
  /** Aborts the signal of the run going, if any. */
  cancel(): void;
  /**
   * Signs out at the person's asking: the state is busy and every action
   * does nothing until end answers. end gives a notice id when the session
   * goes on; the flow then goes to the step at with that notice. A throw is
   * reported and taken as the server's notice.
   */
  leave(end: () => unknown, at: string): Promise<void>;
  gate: Gate;
}

/**
 * A flow that starts at the step first, is busy on the busy steps, and hands
 * each act to the flow's own steps. With start, it does that action at once,
 * and again after each reset, whatever run was going and whatever the gate's
 * pause says, so a reset flow arrives where a new one would.
 */
export function makeFlow(
  clock: Clock,
  first: string,
  busy: readonly string[],
  act: (core: Core, does: string, values: Record<string, string>, item?: string) => Promise<void>,
  start?: string,
): Flow {
  const watchers = new Set<(state: FlowState) => void>();
  let state: FlowState;
  const emit = () => {
    for (const seen of [...watchers]) seen(state);
  };
  const gate = createGate(clock, () => {
    state = { ...state, held: gate.held() };
    emit();
  });
  state = { step: first, busy: busy.includes(first), held: false, values: {} };

  /** Counts resets: a run started before the last one is no longer live. */
  let generation = 0;
  let going: { controller: AbortController; stop: () => void } | undefined;

  /** What is shown, kept across steps. */
  let shown: Shown = {};
  /** A sign-out the person asked for is waiting for its answer. */
  let leaving = false;

  const go: Core["go"] = (step, notice, values) => {
    state = {
      step,
      busy: busy.includes(step) || leaving,
      ...(notice ? { notice } : {}),
      held: gate.held(),
      values: values ?? state.values,
      ...shown,
    };
    emit();
  };

  const core: Core = {
    state: () => state,
    go,
    show(more) {
      shown = { ...shown, ...more };
      state = { ...state, ...shown };
      emit();
    },
    gate,
    cancel: () => going?.controller.abort(),
    async leave(end, at) {
      if (leaving) return;
      leaving = true;
      state = { ...state, busy: true };
      emit();
      let notice: unknown;
      try {
        notice = await end();
      } catch (e) {
        reportError(e);
        notice = "server";
      }
      leaving = false;
      if (typeof notice === "string") go(at, { id: notice });
      else go(state.step, state.notice);
    },
    async run(work) {
      await gate.run(() => {
        const mine = generation;
        const live = () => mine === generation;
        const controller = new AbortController();
        const stopped = new Promise<void>((resolve) => {
          going = { controller, stop: resolve };
        });
        const working = work({ signal: controller.signal, live }).catch(() => {
          if (live()) go("problem", { id: "server" });
        });
        return Promise.race([working, stopped]).finally(() => {
          if (going?.controller === controller) going = undefined;
        });
      });
    },
  };

  const flow: Flow = {
    state: () => state,
    act: async (does, values = {}, item) => {
      // While a sign-out waits, nothing is done: the drawing is told the
      // state again, so a choice picked meanwhile shows what the state holds.
      if (leaving) return emit();
      return act(core, does, values, item);
    },
    watch(seen) {
      watchers.add(seen);
      return () => watchers.delete(seen);
    },
    reset() {
      generation++;
      going?.controller.abort();
      going?.stop();
      going = undefined;
      shown = {};
      gate.reset();
      go(first, undefined, {});
      if (start !== undefined) void act(core, start, {});
    },
  };
  if (start !== undefined) void act(core, start, {});
  return flow;
}

/**
 * Calls an end the page gave the flow, and says whether it ran without a
 * throw. A throw is reported to the page, not handed back; the flow decides
 * where to go after it.
 */
export function callEnd(end: () => void): boolean {
  try {
    end();
    return true;
  } catch (e) {
    reportError(e);
    return false;
  }
}

/** The notice, with the refusal's reference when it has one. */
export function noticeOf(id: string, failure?: Failure): FlowState["notice"] {
  return failure?.kind === "refused" && failure.reference ? { id, reference: failure.reference } : { id };
}
