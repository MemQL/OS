// What the plain way draws around a screen of the workspace: a link that
// skips to the screen, a banner with the brand, the account's name and the
// person's menu, the navigation of the person's apps, the breadcrumbs, and
// one polite region that says the title of each screen as it is shown.
import type { Arrangement, Region } from "../../view";
import type { Link, Shell } from "../way";

function el<K extends keyof HTMLElementTagNameMap>(tag: K, className?: string, text?: string): HTMLElementTagNameMap[K] {
  const e = document.createElement(tag);
  if (className) e.className = className;
  if (text !== undefined) e.textContent = text;
  return e;
}

/**
 * The link's words and address on the anchor. A plain click opens it here,
 * when it says how; a click with a key held, or with another button, is left
 * to the browser, which opens the address as a page of its own.
 */
export function linked(a: HTMLAnchorElement, link: Link): HTMLAnchorElement {
  a.textContent = link.label;
  if (link.href) a.href = link.href;
  if (link.current) a.setAttribute("aria-current", link.current);
  a.addEventListener("click", (e) => {
    if (!link.open || e.defaultPrevented || e.button || e.ctrlKey || e.metaKey || e.shiftKey || e.altKey) return;
    e.preventDefault();
    link.open();
  });
  return a;
}

/**
 * The arrangement of a screen inside the shell, whose banner carries the
 * brand: its own frame, options and regions, each less the brand.
 */
export function framed(a: Arrangement): Arrangement {
  const regions: Arrangement["regions"] = {};
  for (const [region, roles] of Object.entries(a.regions)) regions[region as Region] = roles.filter((r) => r !== "brand");
  return { ...a, regions };
}

/** Each place as a link in a list, with the places inside it in a list of their own. */
function places(links: readonly Link[]): HTMLUListElement {
  const list = el("ul");
  for (const link of links) {
    const item = el("li");
    item.append(linked(el("a"), link));
    if (link.links?.length) item.append(places(link.links));
    list.append(item);
  }
  return list;
}

/** A button that shows or hides what it controls, saying which with aria-expanded. */
function control(words: string, id: string): HTMLButtonElement {
  const b = el("button", "mi-shell-button", words);
  b.type = "button";
  b.setAttribute("aria-controls", id);
  b.setAttribute("aria-expanded", "false");
  return b;
}

/** Whether the key presses a button: Enter or Space, with no key held. */
const pressing = (e: KeyboardEvent) => (e.key === "Enter" || e.key === " ") && !e.altKey && !e.ctrlKey && !e.metaKey;

/** What surround drew: its elements, in order, and the region that announces. */
export interface Surrounding {
  nodes: HTMLElement[];
  /** Announces the title of the screen now shown. */
  say(title: string): void;
  /** Draws the account's name, the places and the breadcrumbs of the shell given; the menu stays. */
  fill(shell: Shell): void;
  destroy(): void;
}

/**
 * Draws the shell around the frame. main is the frame's own, which the skip
 * link gives the focus to; brand is the brand's drawing, put in the banner.
 * Each id it gives starts with prefix: an inert preview's own.
 *
 * The person's menu is a menu button: Enter, Space and Down Arrow open it on
 * its first item, Up Arrow on its last; in it, the arrows move round, Home
 * and End go to either end, Escape closes it and gives the button the focus
 * back, and Tab closes it and moves on. A press outside closes it, and so does
 * opening an item. Below 720 pixels the apps' navigation folds behind a
 * button that shows and hides it; Escape in it folds it again.
 */
export function surround(shell: Shell, brand: HTMLElement | null, frame: HTMLElement, main: HTMLElement, prefix = ""): Surrounding {
  main.id = prefix + "mi-main";
  main.tabIndex = -1;
  const skip = el("a", "mi-skip", "Skip to content");
  skip.href = "#" + main.id;
  skip.addEventListener("click", (e) => {
    e.preventDefault();
    main.focus();
  });

  // The person's menu.
  const person = el("div", "mi-menu");
  const button = control("Your menu", prefix + "mi-person");
  button.id = prefix + "mi-person-button";
  button.setAttribute("aria-haspopup", "menu");
  const menu = el("ul", "mi-menu-list");
  menu.id = prefix + "mi-person";
  menu.setAttribute("role", "menu");
  menu.setAttribute("aria-labelledby", button.id);
  menu.hidden = true;
  for (const link of shell.menu) {
    const item = el("li");
    item.setAttribute("role", "none");
    const entry = link.href ? linked(el("a"), link) : el("button", "", link.label);
    if (entry instanceof HTMLButtonElement) {
      // An item that goes nowhere, such as Sign out, is a quiet action: words, underlined.
      entry.type = "button";
      entry.dataset.weight = "quiet";
      entry.addEventListener("click", () => link.open?.());
    }
    entry.setAttribute("role", "menuitem");
    entry.tabIndex = -1;
    item.append(entry);
    menu.append(item);
  }
  person.append(button, menu);
  const items = () => [...menu.querySelectorAll<HTMLElement>('[role="menuitem"]')];
  const outside = (e: Event) => {
    if (!person.contains(e.target as Node)) close();
  };
  const open = (at: number) => {
    menu.hidden = false;
    button.setAttribute("aria-expanded", "true");
    document.addEventListener("pointerdown", outside);
    items().at(at)?.focus();
  };
  function close(refocus = false) {
    menu.hidden = true;
    button.setAttribute("aria-expanded", "false");
    document.removeEventListener("pointerdown", outside);
    if (refocus) button.focus();
  }
  button.addEventListener("click", () => (menu.hidden ? open(0) : close()));
  button.addEventListener("keydown", (e) => {
    const at = pressing(e) || e.key === "ArrowDown" ? 0 : e.key === "ArrowUp" ? -1 : undefined;
    if (at === undefined) return;
    e.preventDefault();
    open(at);
  });
  menu.addEventListener("click", (e) => {
    if ((e.target as Element).closest('[role="menuitem"]')) close();
  });
  menu.addEventListener("keydown", (e) => {
    const all = items();
    const here = all.indexOf(document.activeElement as HTMLElement);
    const to = ({ ArrowDown: here + 1, ArrowUp: here - 1, Home: 0, End: all.length - 1 } as Record<string, number>)[e.key];
    if (to !== undefined) all[(to + all.length) % all.length]?.focus();
    else if (e.key === "Escape") close(true);
    else if (e.key === "Tab") return close();
    else if (e.key === " ") all[here]?.click();
    else return;
    e.preventDefault();
  });

  const banner = el("header", "mi-head");
  const account = el("span", "mi-account");
  banner.append(...(brand ? [brand] : []), account, person);

  // The person's apps; below 720 pixels, folded behind its button.
  const nav = el("nav", "mi-places");
  nav.setAttribute("aria-label", "Apps");
  const toggle = control("Apps", prefix + "mi-places-list");
  const list = el("ul");
  list.id = prefix + "mi-places-list";
  const fold = (show: boolean) => {
    nav.toggleAttribute("data-open", show);
    toggle.setAttribute("aria-expanded", String(show));
  };
  toggle.addEventListener("click", () => fold(!nav.hasAttribute("data-open")));
  toggle.addEventListener("keydown", (e) => {
    if (!pressing(e)) return;
    e.preventDefault();
    toggle.click();
  });
  nav.addEventListener("keydown", (e) => {
    if (e.key !== "Escape" || !nav.hasAttribute("data-open")) return;
    fold(false);
    toggle.focus();
  });
  nav.append(toggle, list);

  const crumbs = el("nav", "mi-crumbs");
  crumbs.setAttribute("aria-label", "Breadcrumb");
  const levels = el("ol");
  crumbs.append(levels);
  const fill = ({ account: name, places: to, crumbs: up }: Shell) => {
    account.textContent = name ?? "";
    account.hidden = !name;
    list.replaceChildren(...places(to).children);
    // Home, then each level down to the screen shown, which is not a link.
    levels.replaceChildren(
      ...up.map((link, i) => {
        const level = el("li");
        if (i < up.length - 1) level.append(linked(el("a"), link));
        else {
          const here = el("span", "", link.label);
          here.setAttribute("aria-current", "page");
          level.append(here);
        }
        return level;
      }),
    );
  };
  fill(shell);

  const page = el("div", "mi-page");
  page.append(crumbs, frame);
  const body = el("div", "mi-body");
  body.append(nav, page);

  // Emptied first, then filled a moment later, so that a reader announces it.
  const live = el("div", "mi-announce");
  live.setAttribute("aria-live", "polite");
  let timer = 0;
  return {
    nodes: [skip, banner, body, live],
    say(title) {
      clearTimeout(timer);
      live.textContent = "";
      timer = window.setTimeout(() => (live.textContent = title), 100);
    },
    fill,
    destroy() {
      clearTimeout(timer);
      document.removeEventListener("pointerdown", outside);
    },
  };
}
