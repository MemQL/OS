// The welcome's document, as the instance serves it, and what a person's
// picks add up to. This folder is a bundle of its own: it imports nothing but
// types from the rest of the page.
import type { Arrangement, Contents, LookValues, Palette, PieceRole } from "../view";

export type Density = "compact" | "normal" | "roomy";

/** What the instance can show: GET /_interface/welcome. */
export interface WelcomeDoc {
  format: 1;
  /** The brand's name. */
  brand: string;
  /** One or more; the default first. */
  kits: WelcomeKit[];
  /** In order. */
  looks: WelcomeLook[];
  /** By look id, then kit id. */
  colours: Record<string, Record<string, { light: Palette; dark: Palette }>>;
  /** The kinds of example screens, in order. */
  kinds: WelcomeKind[];
  /** "plain" */
  draw: string;
  /**
   * The account's look, kit and room, as a person with none of their own
   * gets them: what a visit draws a part it did not ask in. An older
   * document lacks them.
   */
  account?: Applied;
}

/** A look, kit and room that apply: a person's, or an account's. */
export interface Applied {
  look: string;
  kit: string;
  density: string;
}

export interface WelcomeKit {
  id: string;
  name: string;
  label: string;
  mark?: string;
  markDark?: string;
}

export interface WelcomeLook {
  id: string;
  name: string;
  label: string;
  family: string;
  values: LookValues;
}

export interface WelcomeKind {
  /** "signin", "form", "detail", "list", "figures", … */
  id: string;
  /** "A sign-in", "A form", … */
  name: string;
  /** Kinds of one group look alike; two in a row are avoided. */
  group: string;
  contents: Contents;
  /** Sample data to draw it with. */
  state: WelcomeState;
  /** One or more layouts. */
  ways: WelcomeWay[];
  /** The way id to draw the room step in; absent: this kind is not used for it. */
  room?: string;
}

export interface WelcomeWay {
  id: string;
  label: string;
  arrangement: Arrangement;
  /** "frame=<frame>" and "<option>=<value>", given by the document. */
  traits: string[];
}

/** The part of a flow's state an example is drawn with. */
export interface WelcomeState {
  step: string;
  values?: Record<string, string>;
  facts?: Record<string, string>;
  options?: Record<string, { id: string; label: string }[]>;
  items?: { id: string; label: string; note?: string; marks?: string[] }[];
  /** Each piece's data, by role, as the flow hands it: what a chart and its table are drawn from. */
  pieces?: Partial<Record<PieceRole, unknown>>;
}

/** What a person's picks add up to. The instance checks this form. */
export interface Taste {
  v: 1;
  looks: Record<string, number>;
  traits: Record<string, number>;
  ways: Record<string, string>;
}

/** One step of picking, as it is saved. */
export interface Pick {
  kind: string;
  step: "colour" | "style" | "layout" | "room";
  shown: string[];
  chosen: string | null;
}
