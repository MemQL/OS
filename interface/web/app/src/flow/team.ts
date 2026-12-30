// The pages about who has the instance, where places decide: one bundle, which
// the page loads when somebody opens one of them.
import type { Result } from "../ports";
import type { Flow } from "./flow";
import type { Challenged } from "./touch";
import type { TeamPorts } from "./team/common";
import { HAND_ON_STEPS, handOnFlow } from "./team/handon";
import { LEAVE_STEPS, leaveFlow } from "./team/leave";
import { WAY_BACK_STEPS, wayBackFlow } from "./team/wayback";
import { MANAGER_STEPS, managerFlow } from "./team/manager";

export { TAKE_ON_STEPS, takeOnFlow } from "./team/handon";
export { TAKE_PLACE_STEPS, takePlaceFlow } from "./team/manager";

/** What a page of a signed-in person works with. call is one of Identity's, by its path under /auth/. */
export interface World extends Omit<TeamPorts<never>, "call"> {
  call(path: string, body: Record<string, unknown>): Promise<Result<Challenged>>;
}
/** Where the pages lead. */
export interface Ends {
  open(path: string): void;
  /** The person's session is over. */
  left(): void;
}

const on = ({ call, ...ports }: World, path: string) => ({ ...ports, call: (body: Record<string, unknown>) => call(path, body) });

/** The pages of a signed-in person, by their address, which is their screen's name as well. */
export const TEAM_PAGES: Record<string, { steps: readonly string[]; flow(world: World, ends: Ends): Flow }> = {
  "/identity/ownership": {
    steps: HAND_ON_STEPS,
    flow: (world, { open }) => handOnFlow(on(world, "ownership"), { home: () => open("/"), manager: () => open("/identity/manager") }),
  },
  "/identity/manager": { steps: MANAGER_STEPS, flow: (world, { open }) => managerFlow(on(world, "manager"), { home: () => open("/") }) },
  "/identity/leave": { steps: LEAVE_STEPS, flow: (world, { open, left }) => leaveFlow(on(world, "leave"), { home: () => open("/"), ownership: () => open("/identity/ownership"), left }) },
  "/identity/way-back": { steps: WAY_BACK_STEPS, flow: (world, { open }) => wayBackFlow(on(world, "way-back"), () => open("/")) },
};
