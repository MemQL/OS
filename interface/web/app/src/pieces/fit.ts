// Whether a piece's picture fits its width, or its plain form is drawn alone.

/** The give: a width this much under the least keeps a picture drawn, so a scroll bar that comes and goes does not make it flicker. */
export const GIVE = 16;

/** The event the page sends a kind's element once it is under the piece's heading: its width can be read then. */
export const PLACED = "mi-placed";

export interface Fit {
  /** Whether the picture is drawn, as last decided; null before the element has a width. */
  readonly picture: boolean | null;
  destroy(): void;
}

/**
 * Watches the element's own width and calls draw with true when the picture
 * fits, by the kind's least width in pixels, and with false when the plain
 * form is drawn alone; it calls only when that changes. A picture once drawn
 * stays until the width is more than GIVE pixels under the least. The first
 * call comes as soon as the element has a width: when the page places it
 * under the heading, or at once if it is already in the page. With plainOnly
 * (the kind's option is its plain way) the picture is never drawn: draw is
 * called once, with false.
 */
export function fit(element: HTMLElement, least: number, draw: (picture: boolean) => void, plainOnly = false): Fit {
  let picture: boolean | null = null;
  if (plainOnly) {
    picture = false;
    draw(false);
    return { picture, destroy() {} };
  }
  const decide = (width: number) => {
    if (width <= 0) return;
    const want = picture ? width >= least - GIVE : width >= least;
    if (want === picture) return;
    picture = want;
    draw(want);
  };
  const measure = () => decide(element.getBoundingClientRect().width);
  const watch = new ResizeObserver((entries) => {
    for (const e of entries) decide(e.borderBoxSize[0]?.inlineSize ?? e.contentRect.width);
  });
  watch.observe(element);
  element.addEventListener(PLACED, measure);
  if (element.isConnected) measure();
  return {
    get picture() {
      return picture;
    },
    destroy() {
      watch.disconnect();
      element.removeEventListener(PLACED, measure);
    },
  };
}
