// Every word the welcome says, in one place, English only. The brand's name
// in a sentence is the document's; a count is said from what the document or
// the step holds, never typed here.
import type { Mode, Reason } from "./rules";

/** The numbers a sentence spells out; a larger one is written in figures. */
const SPELLED = ["zero", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine", "ten", "eleven", "twelve"];

/** A count as a sentence says it: "four", or "16". */
function spell(n: number): string {
  return SPELLED[n] ?? String(n);
}

/** The same, to begin a sentence with. */
function Spell(n: number): string {
  const s = spell(n);
  return s.charAt(0).toUpperCase() + s.slice(1);
}

/** "others", or "other" for one. */
const others = (n: number) => `${spell(n)} ${n === 1 ? "other" : "others"}`;

/** A number with its thousands apart: 264,241,152. */
export function grouped(n: number): string {
  return n.toLocaleString("en-US");
}

export const words = {
  known: "I already have an account",
  notNow: "Not now",
  back: "← Back",

  opening: {
    greeting: "Looks like your first time here.",
    /** The title's parts: before, the words it leans on, after. */
    title: ["Start with a look ", "you like", "."] as const,
    lead: (brand: string) =>
      `Among other things, ${brand} builds its own screens, automatically and a little differently for each person. Show it what you like and it takes it from there.`,
    colours: (n: number) => (n === 1 ? "colour" : "colours"),
    styles: (n: number) => (n === 1 ? "style" : "styles"),
    layouts: (n: number) => (n === 1 ? "layout" : "layouts"),
    start: "Start",
    note: "Three picks, about a minute. Then you sign in.",
    combination: (n: number, of: number) => `Combination ${grouped(n)} of ${grouped(of)}`,
    another: "Another",
    /** A card's style, colour and layout, on one line. */
    line: (style: string, colour: string, layout: string) => `${style} · ${colour} · ${layout}`,
  },

  pick: {
    prompt: "Pick the one you like best.",
    /** The line under the prompt, by how the step came to be, for the number of options it shows. */
    sub(mode: Mode, n: number): string {
      switch (mode) {
        case "colour":
          return "The same screen, in each colour.";
        case "explore":
          return `The same screen, in ${spell(n)} ${n === 1 ? "style" : "styles"}.`;
        case "confirm":
          return `Your pick so far, next to ${others(n - 1)}.`;
        case "tiebreak":
          return `Your two picks, next to ${others(n - 2)}.`;
        case "near":
        case "wild":
          return `Your style, next to ${others(n - 1)}.`;
        case "redeal":
          return `${Spell(n)} different ${n === 1 ? "one" : "ones"}.`;
        case "layout":
          return `Your style so far, in ${spell(n)} ${n === 1 ? "layout" : "layouts"}.`;
        case "room":
          return "The same list: tight, balanced, airy.";
      }
    },
    /** Which pick this is: of the three needed, of a check-in's three, or one more. */
    progress(pick: number, need: number, later: boolean): string {
      if (later) return `Check-in: pick ${pick} of ${need}`;
      return pick <= need ? `Pick ${pick} of ${need}` : `Pick ${pick}`;
    },
    optional: "Optional",
    /** What is left, counting the option chosen and not yet answered. */
    status(left: number, need: number, past: boolean, later: boolean): string {
      if (later) return left > 0 ? `${left} more and it is done.` : "That is the last one.";
      if (past) return "Optional from here. Press Done whenever you like.";
      if (left === need) return `Pick ${need} to continue.`;
      return left > 0 ? `${left} more to continue.` : `That makes ${spell(need)}.`;
    },
    /** An option of a style step, as it is named to someone who cannot see it. */
    style: (name: string, label: string) => `${name}: ${label}`,
    closer: "Look closer",
    /** The same, naming the option. */
    closerOf: (label: string) => `Look closer: ${label}`,
    none: "None of these",
    noPreference: "No preference",
    done: "Done",
    next: "Next →",
    before: "‹",
    after: "›",
    /** The two arrows, as they are named to someone who cannot see them. */
    beforeName: "The one before",
    afterName: "The one after",
    place: (n: number, of: number) => `${n} of ${of}`,
    side: "See them side by side",
    take: "Pick this one",
  },

  result: {
    /** The headline and the line under it, by why the welcome stops. */
    head(reason: Reason | "later", brand: string): [string, string] {
      switch (reason) {
        case "enough":
          return ["That’s enough to start.", `${brand} will draw your screens like this. Keep going if you want it sharper.`];
        case "sure":
          return ["That should do it.", `Your last picks matched what ${brand} expected.`];
        case "end":
          return ["All set.", `This is how ${brand} will draw your screens.`];
        case "few":
          return ["A simple start.", `You can teach ${brand} more any time.`];
        case "later":
          return ["Updated.", "From now on, your screens follow these picks."];
      }
    },
    picked: "Your pick",
    worked: "From your picks",
    styled: "In your style",
    yours: (n: number, of: number) => `Yours is combination ${grouped(n)} of ${grouped(of)}. Change it any time.`,
    more: "Keep going",
    go: "Continue",
    home: "Back to home",
    /** Signed in, when the page's save did not go through. */
    again: "Try again",
    /** The notice when the page's save failed without one of its own. */
    unsaved: "Your picks weren't saved. Try again.",
  },

  /** A view's name in the page's title, with the brand's. */
  title: (view: string, brand: string) => `${view} · ${brand}`,
};
