// A look's skin: one stylesheet, /skin/<id>.css, that restyles what the plain
// way draws for a host whose data-look names the look. It is not in the
// page's first bundle; the page adds it as a link when a look is first drawn.
import type { LookValues } from "../../view";

/** The longest a screen waits for its skin, in milliseconds. */
export const SKIN_WAIT_MS = 1500;

/** The links this page added, each with when it has loaded or failed. */
const settled = new WeakMap<HTMLLinkElement, Promise<void>>();

/**
 * Makes sure the look's skin is linked in the document's head, once, and
 * resolves when it has loaded, when it has failed, or after SKIN_WAIT_MS,
 * whichever is first. A look with no skin resolves at once and adds nothing.
 * It never rejects: a skin that is missing or broken never stops a screen,
 * which is then drawn in the look's values alone. at is where skins are
 * served, "/skin/" unless a test names another.
 */
export function wearSkin(look: LookValues, options: { at?: string } = {}): Promise<void> {
  if (!look.skin) return Promise.resolve();
  const href = `${options.at ?? "/skin/"}${encodeURIComponent(look.id)}.css`;
  const head = document.head;
  let link = [...head.querySelectorAll<HTMLLinkElement>('link[rel="stylesheet"]')].find((l) => l.getAttribute("href") === href);
  if (!link) {
    const made = document.createElement("link");
    made.rel = "stylesheet";
    made.href = href;
    settled.set(
      made,
      new Promise<void>((resolve) => {
        made.addEventListener("load", () => resolve(), { once: true });
        made.addEventListener("error", () => resolve(), { once: true });
      }),
    );
    head.append(made);
    link = made;
  }
  const done = settled.get(link);
  // A link this page did not add was in the document from the start: it has loaded.
  if (!done) return Promise.resolve();
  return new Promise<void>((resolve) => {
    const timer = setTimeout(resolve, SKIN_WAIT_MS);
    void done.then(() => {
      clearTimeout(timer);
      resolve();
    });
  });
}
