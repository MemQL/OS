// A flow: the steps of a screen as a person moves through them, driven by
// the actions they press, with what it asks of the world going through the
// ports. Any way to draw can drive a flow, and a test can drive one alone.
import type { FlowState } from "../state";
import type { Clock, Failure } from "../ports";
import type { View } from "../view";
import type { Drawing, Mode, WayToDraw } from "../draw/way";
import { createGate, type Gate } from "./gate";

export interface Flow {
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

/**
 * Mounts the way to draw on the flow and keeps the two in step. destroy()
 * also stops watching.
 */
export function show(
  way: WayToDraw,
  host: HTMLElement,
  view: View,
  flow: Flow,
  options?: { mode?: Mode; inert?: boolean },
): Drawing {
  const drawing = way.mount(host, view, flow.state(), (does, values, item) => void flow.act(does, values, item), options);
  const stop = flow.watch((state) => drawing.update(state));
  return {
    update: (state) => drawing.update(state),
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

/** What a flow's own steps work with. */
export interface Core {
  state(): FlowState;
  /** Moves to the step, with the notice or none, keeping what was typed unless values are given. */
  go(step: string, notice?: FlowState["notice"], values?: Record<string, string>): void;
  /** Runs the work through the gate. A run that throws ends at the step problem, notice server. */
  run(work: (run: Run) => Promise<void>): Promise<void>;
  /** Aborts the signal of the run going, if any. */
  cancel(): void;
  gate: Gate;
}

/**
 * A flow that starts at the step first, is busy on the busy steps, and hands
 * each act to the flow's own steps.
 */
export function makeFlow(
  clock: Clock,
  first: string,
  busy: readonly string[],
  act: (core: Core, does: string, values: Record<string, string>, item?: string) => Promise<void>,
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

  const go: Core["go"] = (step, notice, values) => {
    state = {
      step,
      busy: busy.includes(step),
      ...(notice ? { notice } : {}),
      held: gate.held(),
      values: values ?? state.values,
    };
    emit();
  };

  const core: Core = {
    state: () => state,
    go,
    gate,
    cancel: () => going?.controller.abort(),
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

  return {
    state: () => state,
    act: (does, values = {}, item) => act(core, does, values, item),
    watch(seen) {
      watchers.add(seen);
      return () => watchers.delete(seen);
    },
    reset() {
      generation++;
      going?.controller.abort();
      going?.stop();
      going = undefined;
      go(first, undefined, {});
    },
  };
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
