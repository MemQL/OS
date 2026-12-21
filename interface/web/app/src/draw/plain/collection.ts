// A step's collection: the items a flow hands the drawing, each a card with
// its preview, its label, its marks, its note, its links and its actions.
// The list is kept from one state to the next, so a card whose item did not
// change stays as it is, and a preview is drawn only when its item brings a
// new one.
import type { Action, Collection } from "../../view";
import type { Item } from "../../state";
import type { Drawing } from "../way";
import { linked } from "./surround";

/** What an item asks to be shown small. */
export type Preview = NonNullable<Item["preview"]>;

/** The collection, drawn. */
export interface List {
  /** The collection's element, marked with its role. */
  readonly element: HTMLElement;
  /** Shows the items, in order, or the empty sentence when there are none. */
  update(items: readonly Item[]): void;
  /** Takes every preview down. */
  destroy(): void;
}

interface Card {
  li: HTMLElement;
  /** The item as last drawn. */
  item: Item;
  preview?: { box: HTMLElement; drawing: Drawing; shown: Preview };
}

function el<K extends keyof HTMLElementTagNameMap>(tag: K, className?: string, text?: string): HTMLElementTagNameMap[K] {
  const e = document.createElement(tag);
  if (className) e.className = className;
  if (text !== undefined) e.textContent = text;
  return e;
}

/** Whether the two previews show the same thing. */
function samePreview(a: Preview, b: Preview): boolean {
  return a.mode === b.mode &&
    (a.view === b.view || JSON.stringify(a.view) === JSON.stringify(b.view)) &&
    JSON.stringify(a.state) === JSON.stringify(b.state);
}

/** What a card shows besides its preview, as text to compare. */
function body(item: Item): string {
  return JSON.stringify([item.label, item.marks ?? [], item.note ?? "", item.on ?? [], item.off ?? [], item.says ?? {}, item.links ?? []]);
}

/**
 * Makes the collection's element. press is called when an item's action is
 * pressed; preview draws an item's preview in a host, inert.
 */
export function makeList(
  c: Collection,
  press: (action: Action, item: string) => void,
  preview: (host: HTMLElement, shown: Preview) => Drawing,
): List {
  const element = el("section", "mi-collection");
  element.dataset.role = "collection";
  element.setAttribute("aria-label", c.label);
  const heading = c.heading ? [el("h2", "mi-collection-heading", c.label)] : [];
  // The focus comes here when the item whose control had it is gone.
  element.tabIndex = -1;
  const ul = el("ul", "mi-items");
  const empty = el("p", "mi-empty", c.empty);
  const cards = new Map<string, Card>();
  /**
   * Sets each preview's --mi-fit when its drawing's height changes: 1 up to
   * 960 pixels, the height plain.css lays a preview out at, and 960 over the
   * height above, so the whole drawing fits its box.
   */
  const fit = new ResizeObserver((entries) => {
    for (const { target } of entries) {
      const height = (target as HTMLElement).offsetHeight;
      const box = target.parentElement;
      if (box && height > 0) box.style.setProperty("--mi-fit", String(Math.min(1, 960 / height)));
    }
  });

  const dropPreview = (card: Card) => {
    const host = card.preview?.box.firstElementChild;
    if (host) fit.unobserve(host);
    card.preview?.drawing.destroy();
    card.preview?.box.remove();
    delete card.preview;
  };

  /** A box of a fixed shape, hidden from assistive technology, with the preview drawn in it. */
  const addPreview = (card: Card, shown: Preview) => {
    const box = el("div", "mi-preview");
    box.setAttribute("aria-hidden", "true");
    const host = el("div");
    box.append(host);
    card.li.prepend(box);
    card.preview = { box, drawing: preview(host, shown), shown };
    fit.observe(host);
  };

  /** Draws the card's label, marks, note, links and actions, after its preview. */
  const fill = (card: Card) => {
    const { item, li } = card;
    for (const child of [...li.children]) {
      if (child !== card.preview?.box) child.remove();
    }
    li.append(el("h2", "mi-item-label", item.label));
    if (item.marks?.length) {
      const marks = el("p", "mi-tags");
      for (const m of item.marks) marks.append(el("span", "mi-tag", m));
      li.append(marks);
    }
    if (item.note) li.append(el("p", "mi-note", item.note));
    if (item.links?.length) {
      const links = el("ul", "mi-links");
      // A link opens what the item as last given says, which a card kept from before may not.
      item.links.forEach((link, i) => {
        const entry = el("li");
        entry.append(linked(el("a"), { ...link, open: link.open && (() => card.item.links?.[i]?.open?.()) }));
        links.append(entry);
      });
      li.append(links);
    }
    const offered = (c.actions ?? []).filter((a) => !item.off?.includes(a.id));
    if (offered.length) {
      const box = el("div", "mi-item-actions");
      for (const a of offered) {
        const words = item.says?.[a.id] ?? a.label;
        const b = el("button", "mi-action", words);
        b.type = "button";
        b.dataset.itemAction = a.id;
        b.dataset.does = a.does;
        b.dataset.weight = a.weight;
        b.setAttribute("aria-label", `${words}: ${item.label}`);
        if (a.toggle) b.setAttribute("aria-pressed", String(!!item.on?.includes(a.id)));
        b.addEventListener("click", () => press(a, item.id));
        box.append(b);
      }
      li.append(box);
    }
  };

  const update = (items: readonly Item[]) => {
    const wanted = new Set(items.map((i) => i.id));
    for (const [id, card] of cards) {
      if (wanted.has(id)) continue;
      dropPreview(card);
      card.li.remove();
      cards.delete(id);
    }
    items.forEach((item, at) => {
      let card = cards.get(item.id);
      if (!card) {
        const li = el("li", "mi-item");
        li.dataset.item = item.id;
        card = { li, item };
        cards.set(item.id, card);
        if (item.preview) addPreview(card, item.preview);
        fill(card);
      } else {
        const was = card.item;
        card.item = item;
        if (!item.preview || !card.preview || !samePreview(card.preview.shown, item.preview)) {
          dropPreview(card);
          if (item.preview) addPreview(card, item.preview);
        }
        if (body(was) !== body(item)) fill(card);
      }
      // Move a card only when it is out of place, so a card that keeps its
      // place keeps the focus in it.
      if (ul.children[at] !== card.li) ul.insertBefore(card.li, ul.children[at] ?? null);
    });
    const shown = items.length ? ul : empty;
    if (element.lastElementChild !== shown) element.replaceChildren(...heading, shown);
  };

  return {
    element,
    update,
    destroy() {
      for (const card of cards.values()) dropPreview(card);
      fit.disconnect();
      cards.clear();
      ul.replaceChildren();
    },
  };
}
