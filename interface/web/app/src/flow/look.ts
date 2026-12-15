// Your look (os/look): how a signed-in person's screens are drawn, their
// style, colour, room and light or dark, each "as the account" until they
// pick one. A pick is saved at once, with that one value, and the screen is
// then drawn again in the look saved.
import type { ApiOutcome, ApiPort } from "../ports";
import type { FlowState } from "../state";
import { systemClock } from "../http/clock";
import { callEnd, makeFlow, type Core, type Flow } from "./flow";
import { apiNotice } from "./refusal";
import { accountIdOf, type FlowOptions } from "./home";

/** The steps of os/look, in order. */
export const LOOK_STEPS: readonly string[] = ["loading", "look", "problem"];

/**
 * Whether the answer is a save of the person's look that lost a race with
 * another tab, twice. The engine has no conflict code on the wire, so the
 * instance's look operations answer a lost race as InvalidArgument with the
 * protocol code VALIDATION_FAILED; any other refusal of theirs carries no
 * protocol code.
 */
export function lostTheRace(o: ApiOutcome): o is ApiOutcome & { kind: "refused" } {
  return o.kind === "refused" && o.code === "InvalidArgument" && o.protocol === "VALIDATION_FAILED";
}

/** A look of the instance as the welcome's document names it. */
export interface LookName {
  id: string;
  name: string;
  label: string;
}

/** How a list of looks shows a look, on Your look and on Screens: "{name} · {label}", its name without a label, its id without either. */
export function lookLabel(l: LookName): string {
  return l.label ? `${l.name} · ${l.label}` : l.name || l.id;
}

type Loose = Record<string, unknown>;
type Option = { id: string; label: string };

/** The four fields, by what their pick does, each with the argument of interfaceLookSet it sets. */
const FIELDS: Record<string, "look" | "kit" | "density" | "mode"> = {
  pickLook: "look",
  pickKit: "kit",
  pickRoom: "density",
  pickMode: "mode",
};

/** The rooms, from the tightest, and light or dark: ids of the instance and of the screen's words. */
const ROOMS = ["compact", "normal", "roomy"];
const MODES = ["light", "dark"];

function text(value: unknown): string {
  return typeof value === "string" ? value : "";
}

function rowOf(o: ApiOutcome): Loose | undefined {
  return o.kind === "rows" && o.rows.length === 1 ? o.rows[0] : undefined;
}

/** The look answer's own values, as the fields hold them: "" is "as the account", and a mode of none is auto. */
function valuesOf(r: Loose): Record<string, string> {
  return { look: text(r["look"]), kit: text(r["kit"]), density: text(r["density"]), mode: text(r["mode"]) || "auto" };
}

/** The kits the look answer says the account offers, each an id and a name; none when it names none. */
function kitsOf(r: Loose): Option[] {
  const kits = Array.isArray(r["kits"]) ? r["kits"] : [];
  return kits.flatMap((k: unknown) => {
    const kit = typeof k === "object" && k !== null ? (k as Loose) : {};
    return text(kit["id"]) ? [{ id: text(kit["id"]), label: text(kit["name"]) || text(kit["id"]) }] : [];
  });
}

/**
 * The flow of Your look. It loads at once, and again on load from its
 * problem step: the account as home finds it, the person's look
 * (interfaceLookRead), and the looks' names from names(). Without those
 * names, the looks are the account's appearance's ids, each shown as its
 * id. The colour field has options only when the account offers two kits or
 * more; otherwise it is not drawn. A stored value no field offers is shown
 * as "as the account".
 *
 * A pick of a field sends interfaceLookSet with that one value ("" for "as
 * the account"). While it saves, the field is held, and a pick in it is put
 * back; other fields may be picked meanwhile. Once saved, the field takes
 * its value from the answer, and no other field does (an older answer holds
 * older values), and ends.lookChanged is called with the field's id. A
 * refusal puts the field back and shows its notice. A save that lost to
 * another tab's (lostTheRace) reads the look again and shows what is stored
 * now, with the notice changed. A session that has ended calls ends.signOut.
 */
export function lookFlow(
  api: ApiPort,
  names: () => Promise<LookName[] | undefined>,
  ends: { openHome(): void; signOut(): unknown; lookChanged(field: string): void },
  options: FlowOptions = {},
): Flow {
  const words = options.words ?? {};
  const word = (id: string, or = id) => (Object.hasOwn(words, id) ? words[id]! : or);
  const account = word("account", "As the account");

  let accountId = "";
  /** The values as the instance last answered them. */
  let saved: Record<string, string> = {};
  /** The fields held while their pick saves. */
  let held: string[] = [];
  /** Counts resets: a save started before the last one changes nothing. */
  let generation = 0;

  const signOut = () => callEnd(() => ends.signOut());

  /** The options of the four fields for the look answer and the looks. */
  const optionsOf = (r: Loose, looks: Option[]): Record<string, Option[]> => {
    const kits = kitsOf(r);
    return {
      look: [{ id: "", label: account }, ...looks],
      kit: kits.length > 1 ? [{ id: "", label: account }, ...kits] : [],
      density: [{ id: "", label: account }, ...ROOMS.map((id) => ({ id, label: word(id) }))],
      mode: [{ id: "auto", label: word("device", "As this device") }, ...MODES.map((id) => ({ id, label: word(id) }))],
    };
  };
  let looks: Option[] = [];

  /**
   * The values, each one its field offers: a stored value the instance no
   * longer has (a look gone, a kit no longer offered) is shown as "as the
   * account", which is what the person's screens are drawn in. Nothing is
   * written until the person picks.
   */
  const known = (r: Loose, values: Record<string, string>): Record<string, string> => {
    const offered = optionsOf(r, looks);
    const out: Record<string, string> = {};
    for (const [field, value] of Object.entries(values)) {
      const options = offered[field] ?? [];
      out[field] = !options.length || options.some((o) => o.id === value) ? value : field === "mode" ? "auto" : "";
    }
    return out;
  };

  /** The looks, named "{name} · {label}"; or, without names, the account's appearance's ids, each as its name. */
  const readLooks = async (): Promise<Option[] | ApiOutcome> => {
    let named: LookName[] | undefined;
    try {
      named = await names();
    } catch (e) {
      reportError(e);
    }
    if (named?.length) return named.map((l) => ({ id: l.id, label: lookLabel(l) }));
    const a = await api.call("interfaceAppearanceRead", { accountId });
    const ids = rowOf(a)?.["looks"];
    if (!Array.isArray(ids)) return a.kind === "rows" ? { kind: "failed", reference: "" } : a;
    return ids.filter((id): id is string => typeof id === "string").map((id) => ({ id, label: id }));
  };

  /** Shows the values, the fields held and their options, at the step look. */
  const present = (core: Core, values: Record<string, string>, notice?: FlowState["notice"], r?: Loose) => {
    core.show({ heldFields: [...held], ...(r ? { options: optionsOf(r, looks) } : {}) });
    core.go("look", notice, values);
  };

  const load = (core: Core) =>
    core.run(async ({ live }) => {
      held = [];
      core.show({ heldFields: [] });
      core.go("loading");
      const mine = await api.call("myAccounts");
      if (!live()) return;
      if (mine.kind === "signedOut") return void signOut();
      if (mine.kind !== "rows") return core.go("problem", apiNotice(mine));
      accountId = accountIdOf(mine.rows);
      const [r, l] = await Promise.all([api.call("interfaceLookRead", { accountId }), readLooks()]);
      if (!live()) return;
      if (r.kind === "signedOut" || (!Array.isArray(l) && l.kind === "signedOut")) return void signOut();
      const row = rowOf(r);
      if (!row) return core.go("problem", failure(r));
      if (!Array.isArray(l)) return core.go("problem", failure(l));
      looks = l;
      saved = known(row, valuesOf(row));
      present(core, { ...saved }, undefined, row);
    });

  /**
   * The notice for an answer that is not the look: refused for a refusal of
   * PermissionDenied or InvalidArgument (a value the instance does not take),
   * else the server's or unreachable.
   */
  const failure = (o: ApiOutcome): FlowState["notice"] => {
    if (o.kind === "rows" || o.kind === "signedOut") return { id: "server" };
    return apiNotice(o, o.kind === "refused" && (o.code === "PermissionDenied" || o.code === "InvalidArgument") ? "refused" : "server");
  };

  /** Saves the pick of the field, holding it until the instance answers. */
  const save = async (core: Core, field: string, value: string) => {
    const mine = generation;
    held = [...held, field];
    present(core, { ...core.state().values, [field]: value }, core.state().notice);
    const answer = await api.call("interfaceLookSet", { accountId, [field]: value });
    if (mine !== generation) return;
    held = held.filter((f) => f !== field);
    if (answer.kind === "signedOut") return void signOut();
    const row = rowOf(answer);
    const shown = core.state().values;
    if (!row && lostTheRace(answer)) return lostToAnotherTab(core, answer);
    if (!row) {
      present(core, { ...shown, [field]: saved[field] ?? "" }, failure(answer));
      return;
    }
    // Only the field saved is taken from its answer: another field may have
    // been saved since, and this answer would hold its older value.
    const now = known(row, valuesOf(row))[field] ?? "";
    saved = { ...saved, [field]: now };
    present(core, { ...shown, [field]: now }, undefined, row);
    callEnd(() => ends.lookChanged(field));
  };

  /**
   * A save lost to another tab's, twice: the look is read again and what is
   * stored now is shown, with the notice changed. A field still saving keeps
   * the pick it shows. When the read fails, the fields go back to the values
   * last read, with the same notice.
   */
  const lostToAnotherTab = async (core: Core, refusal: ApiOutcome & { kind: "refused" }) => {
    const mine = generation;
    const notice = apiNotice(refusal, "changed");
    const again = await api.call("interfaceLookRead", { accountId });
    if (mine !== generation) return;
    if (again.kind === "signedOut") return void signOut();
    const row = rowOf(again);
    if (row) saved = known(row, valuesOf(row));
    const shown = core.state().values;
    const values = { ...saved };
    for (const f of held) values[f] = shown[f] ?? values[f]!;
    present(core, values, notice, row);
  };

  const flow = makeFlow(
    options.clock ?? systemClock,
    "loading",
    ["loading"],
    async (core, does, picked) => {
      const at = core.state().step;
      if (does === "load" && (at === "loading" || at === "problem")) return load(core);
      if (does === "openHome" && at !== "loading") return void callEnd(() => ends.openHome());
      const field = Object.hasOwn(FIELDS, does) ? FIELDS[does]! : undefined;
      if (!field || at !== "look") return;
      const value = picked[field];
      const s = core.state();
      // A pick in a held field is put back: the drawing is told the state again.
      if (held.includes(field) || value === undefined) return core.go(at, s.notice, s.values);
      if (value === s.values[field]) return;
      return save(core, field, value);
    },
    "load",
  );

  return {
    ...flow,
    reset() {
      generation++;
      held = [];
      flow.reset();
    },
  };
}
