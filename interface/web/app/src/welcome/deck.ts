// The opening's deck: four cards, each one whole combination drawn as a real
// screen, the front one named by the line under the deck. "Another" brings
// the next, and the cards turn by themselves until a person takes over or
// asks for less motion. The deck is a decoration: inert, and hidden from
// assistive technology; the line under it says what the front card is.
import { card, count } from "./rules";
import type { Shots } from "./example";
import type { WelcomeDoc } from "./types";
import { action, el } from "./dom";
import { words } from "./words";

/** How many cards the deck shows. */
const CARDS = 4;
/** How long a card stays in front when the deck turns by itself, in milliseconds. */
export const TURN_MS = 3_600;
/** How long the front card takes to leave, in milliseconds; the stylesheet's time for it. */
const LEAVE_MS = 430;

export interface Deck {
  /** The deck and the line under it, to put in the page. */
  node: HTMLElement;
  /** Brings the next card, as a person asked: from then on the deck no longer turns by itself. */
  another(): void;
  /** Turns the deck by itself from now on, unless a person took over or less motion is asked. */
  play(): void;
  /** Stops the deck where it is. */
  pause(): void;
}

export function deck(deps: {
  doc: WelcomeDoc;
  seed: number;
  shots: Shots;
  after(ms: number, run: () => void): () => void;
  still(): boolean;
}): Deck {
  const { doc, seed, shots } = deps;
  const total = count(doc);
  /** The index of the card in front, and of the next card to deal. */
  let front = 0;
  let dealt = 0;
  let byHand = false;
  let cancelTurn: (() => void) | null = null;
  /** What ends the leaving of the front card at once, while it leaves. */
  let land: (() => void) | null = null;

  const pile = el("div", "mw-deck");
  pile.setAttribute("aria-hidden", "true");
  pile.inert = true;
  const combo = el("span", "mw-combo");
  const line = el("span", "mw-card-line");
  const says = el("p", "mw-spec", combo, action("another", "quiet", words.opening.another), line);
  const cards: HTMLElement[] = [];

  const deal = () => {
    const c = card(doc, seed, dealt++);
    const made = el("div", "mw-card", shots.shot({ kind: c.kind, way: c.way, look: c.look, kit: c.kit, density: c.density }));
    cards.push(made);
    pile.append(made);
  };
  const place = () => cards.forEach((c, i) => (c.dataset.place = String(i)));
  const say = () => {
    const c = card(doc, seed, front);
    const kind = doc.kinds.find((k) => k.id === c.kind);
    combo.textContent = words.opening.combination(c.number, total);
    line.textContent = words.opening.line(
      doc.looks.find((l) => l.id === c.look)?.name ?? c.look,
      doc.kits.find((k) => k.id === c.kit)?.label ?? c.kit,
      kind?.ways.find((w) => w.id === c.way)?.label ?? c.way,
    );
  };

  /** The front card leaves, the others step forward, and a new one is dealt at the back. */
  const turn = () => {
    if (land) return;
    const gone = cards.shift()!;
    gone.dataset.place = "gone";
    let cancel = () => {};
    land = () => {
      cancel();
      land = null;
      shots.drop(gone.firstElementChild as HTMLElement);
      gone.remove();
      deal();
      place();
      front++;
      say();
    };
    if (deps.still()) land();
    else cancel = deps.after(LEAVE_MS, () => land?.());
  };

  const pause = () => {
    cancelTurn?.();
    cancelTurn = null;
    land?.();
  };
  const arm = () => {
    cancelTurn = deps.after(TURN_MS, () => {
      turn();
      arm();
    });
  };

  for (let i = 0; i < CARDS; i++) deal();
  place();
  say();

  return {
    node: el("div", "mw-show", pile, says),
    another() {
      byHand = true;
      cancelTurn?.();
      cancelTurn = null;
      // From here a person deals the cards, so each new one is said.
      says.setAttribute("aria-live", "polite");
      turn();
    },
    play() {
      if (!byHand && !cancelTurn && !deps.still()) arm();
    },
    pause,
  };
}
