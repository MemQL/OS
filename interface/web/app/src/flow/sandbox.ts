// The way into a sandbox. A sandbox's gate sends a browser that is not yet
// let in to /sandbox, with the site, the sandbox's host and a challenge after
// the #. Signed in, the page asks the API for a ticket for that challenge and
// leaves for the sandbox's own address with it, which lets the browser in.
import type { ApiPort } from "../ports";
import { systemClock } from "../http/clock";
import { callEnd, makeFlow, type Core, type Flow } from "./flow";
import { apiNotice } from "./refusal";
import { MOST_TEXT } from "../http/api";
import type { FlowOptions } from "./home";

/** The steps of os/sandbox, in order. */
export const SANDBOX_STEPS: readonly string[] = ["opening", "problem"];

/** A link to a sandbox, as the gate sent it and this page accepted it. */
export interface SandboxLink {
  site: string;
  host: string;
  challenge: string;
}

const HEX64 = /^[0-9a-f]{64}$/;
/** One label of a host name, in lower case. */
const LABEL = /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/;
/** What the first label of a sandbox's host starts with. */
const PREFIX = "test--";

/**
 * The link in what follows the # of /sandbox, with or without the # itself.
 * site and challenge are 64 lower-case hex; host is test--<labels>.<domain>
 * in lower case, where <domain> is ownHost without its first label. Anything
 * else is "invalid"; nothing after the # is null.
 */
export function readSandboxLink(hash: string, ownHost: string): SandboxLink | "invalid" | null {
  const raw = hash.startsWith("#") ? hash.slice(1) : hash;
  if (!raw) return null;
  const parts = new URLSearchParams(raw);
  const site = parts.get("site");
  const host = parts.get("host");
  const challenge = parts.get("challenge");
  if (site === null || host === null || challenge === null) return "invalid";
  // The API takes no longer text, and the host is sent to it.
  if (host.length > MOST_TEXT) return "invalid";
  if (!HEX64.test(site) || !HEX64.test(challenge)) return "invalid";
  const dot = ownHost.indexOf(".");
  const domain = dot > 0 ? ownHost.slice(dot + 1) : "";
  if (!domain || !host.endsWith("." + domain)) return "invalid";
  const labels = host.slice(0, -(domain.length + 1)).split(".");
  const first = labels[0]!;
  if (!first.startsWith(PREFIX) || first.length === PREFIX.length || !labels.every((l) => LABEL.test(l))) return "invalid";
  return { site, host, challenge };
}

/**
 * The sandbox flow for the link. It asks for a ticket at once, unless the
 * link is not valid, and leaves with it. The address it leaves for is made
 * from the host of the link, never from what the API answered. Sign out is
 * busy until ends.signOut answers: a notice it gives is shown on problem.
 */
export function sandboxFlow(
  api: ApiPort,
  link: SandboxLink | "invalid",
  ends: { leave(address: string): void; openHome(): void; signOut(): unknown },
  options: FlowOptions = {},
): Flow {
  const open = (core: Core) => {
    if (link === "invalid") return core.go("problem", { id: "invalid" });
    return core.run(async ({ live }) => {
      core.go("opening");
      const answer = await api.call("siteSandboxAuthorizeBrowser", { siteId: link.site, hostname: link.host, challenge: link.challenge });
      if (!live()) return;
      if (answer.kind === "signedOut") {
        callEnd(() => ends.signOut());
        return;
      }
      if (answer.kind === "refused") {
        // The call sends what the link says and nothing else, so InvalidArgument
        // is about the link. Any other refusal is the instance's: Unavailable, for
        // one, when it could not read just then who may open the sandbox.
        const id = answer.code === "PermissionDenied" ? "refused" : answer.code === "InvalidArgument" ? "invalid" : "server";
        return core.go("problem", apiNotice(answer, id));
      }
      if (answer.kind !== "rows") return core.go("problem", apiNotice(answer));
      const ticket = answer.rows[0]?.["ticket"];
      if (typeof ticket !== "string" || !HEX64.test(ticket)) return core.go("problem", { id: "server" });
      if (!callEnd(() => ends.leave(`https://${link.host}/_memql/sandbox/enter#ticket=${ticket}`))) core.go("problem", { id: "server" });
    });
  };

  return makeFlow(
    options.clock ?? systemClock,
    "opening",
    ["opening"],
    async (core, does) => {
      const at = core.state().step;
      if (does === "open" && at === "opening") return open(core);
      if (does === "openHome" && at === "problem") callEnd(() => ends.openHome());
      if (does === "signOut" && at === "problem") return core.leave(() => ends.signOut(), "problem");
    },
    "open",
  );
}
