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
 * Watches the element's own width and calls draw with true and the width in
 * whole pixels when the picture fits, by the kind's least width in pixels,
 * and again with true and the new width whenever that width changes while
 * the picture is drawn, so a picture drawn at its own scale is drawn anew
 * for its box; it calls draw with false when the plain form is drawn alone,
 * once for each switch. A picture once drawn stays until the width is more
 * than GIVE pixels under the least. The first call comes as soon as the
 * element has a width: when the page places it under the heading, or at
 * once if it is already in the page. While the picture is drawn, a change
 * of the page's colour scheme calls draw again with the same width. With
 * plainOnly (the kind's option is its plain way) the picture is never
 * drawn: draw is called once, with false and a width of 0.
 */
export function fit(element: HTMLElement, least: number, draw: (picture: boolean, width: number) => void, plainOnly = false): Fit {
  let picture: boolean | null = null;
  if (plainOnly) {
    picture = false;
    draw(false, 0);
    return { picture, destroy() {} };
  }
  let drawnAt = 0;
  const decide = (measured: number) => {
    const width = Math.floor(measured);
    if (width <= 0) return;
    const want = picture ? width >= least - GIVE : width >= least;
    if (want === picture && (!want || width === drawnAt)) return;
    picture = want;
    drawnAt = width;
    draw(want, width);
  };
  const measure = () => decide(element.getBoundingClientRect().width);
  // A picture may read the page's colours (ring, labels.ts): it is drawn
  // again, at its width, when the colour scheme changes.
  const scheme = matchMedia("(prefers-color-scheme: dark)");
  const again = () => {
    if (picture) draw(true, drawnAt);
  };
  scheme.addEventListener("change", again);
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
      scheme.removeEventListener("change", again);
    },
  };
}
