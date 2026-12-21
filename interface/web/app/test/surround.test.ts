// The frame the plain way draws around a workspace screen: a skip link, a
// banner with the brand, the account and the person's menu, the navigation of
// the person's apps, the breadcrumbs, and one polite announcement of the
// screen's title. Each is drawn from the model the page hands the drawing.
import { test, ok, same } from "./harness";
import { settled } from "./fakes";
import { parts, stage, stateAt, supplied, unstage, viewOf } from "./fixtures";
import { plain } from "../src/draw/plain/plain";
import type { Shell } from "../src/draw/way";
import type { FlowState } from "../src/state";

const home = () => viewOf("os/home", 0, "quiet", "neutral");
const at = (step: string): FlowState => ({ ...stateAt(step), ...supplied(home(), step) });

/** A shell whose every opening is written down, by the words of what was opened. */
function shellOf(opened: string[], current = "Audiences"): Shell {
  const link = (label: string, href: string, more: object = {}) => ({ label, href, open: () => opened.push(label), ...more });
  return {
    account: "Example Organization",
    places: [
      link("Home", "/", { current: current === "Home" ? "page" : undefined }),
      link("Campaigns", "/apps/campaigns?account=self", {
        links: [
          link("Audiences", "/apps/campaigns/audience?account=self", { current: current === "Audiences" ? "page" : undefined }),
          link("Delivery", "/apps/campaigns/delivery?account=self", { current: current === "Delivery" ? "page" : undefined }),
        ],
      }),
      link("Fleet", "/apps/fleet?account=self"),
    ],
    crumbs: [link("Home", "/"), link("Campaigns", "/apps/campaigns?account=self"), { label: current }],
    menu: [link("Appearance", "/look"), link("Screens", "/screens"), { label: "Sign out", open: () => opened.push("Sign out") }],
  };
}

async function until(what: string, holds: () => boolean): Promise<void> {
  for (let i = 0; i < 100; i++) {
    if (holds()) return;
    await new Promise((resolve) => setTimeout(resolve, 10));
  }
  throw new Error(`never: ${what}`);
}

const key = (el: Element, name: string, more: KeyboardEventInit = {}) =>
  el.dispatchEvent(new KeyboardEvent("keydown", { key: name, bubbles: true, cancelable: true, ...more }));
/** Clicks the element as a pointer would, and stops the browser from following a link, saying whether the drawing did. */
function click(el: Element, more: MouseEventInit = {}): boolean {
  let handled = false;
  const after = (e: Event) => {
    handled = e.defaultPrevented;
    e.preventDefault();
  };
  document.addEventListener("click", after, { once: true });
  el.dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true, detail: 1, ...more }));
  document.removeEventListener("click", after);
  return handled;
}
const seen = (el: Element | null | undefined) => !!el && el.checkVisibility() && el.getBoundingClientRect().height > 1;
const focusable = (host: HTMLElement) =>
  [...host.querySelectorAll<HTMLElement>("a[href], button, input, select, textarea, [tabindex]")].filter(
    (e) => e.tabIndex >= 0 && seen(e) || e.classList.contains("mi-skip"),
  );

test("MI7 shell: a screen drawn with the shell has one banner, its two labelled navigations, one main and a skip link first", () => {
  const host = stage(1280);
  const drawing = plain.mount(host, home(), at("home"), () => {}, { mode: "light", shell: shellOf([]) });
  try {
    const banners = [...host.querySelectorAll("header")].filter((h) => !h.closest("main, nav, section, article, aside"));
    same(banners.length, 1, "banners");
    const navs = [...host.querySelectorAll("nav")].map((n) => n.getAttribute("aria-label"));
    same(navs, ["Apps", "Breadcrumb"], "the navigations, by their labels");
    same(host.querySelectorAll("main").length, 1, "mains");
    const main = host.querySelector("main")!;
    ok(main.contains(host.querySelector('[data-role="title"]')), "the screen's title is outside main");
    const first = focusable(host)[0];
    ok(first?.matches("a.mi-skip"), "the first focusable element: " + first?.outerHTML.slice(0, 80));
    same(first!.getAttribute("href"), "#" + main.id, "the skip link's target");
    same(first!.textContent, "Skip to content", "the skip link's words");
    same(host.querySelectorAll('[aria-live="polite"]').length, 1, "live regions");
    same(host.querySelectorAll('[data-role="brand"]').length, 1, "brands drawn");
    ok(banners[0]!.contains(host.querySelector('[data-role="brand"]')), "the brand is not in the banner");
    same(banners[0]!.querySelector(".mi-account")?.textContent, "Example Organization", "the account's name");
    same(banners[0]!.querySelectorAll("input").length, 0, "a field in the banner");
    same(host.querySelectorAll("h2").length, 0, "the shell added a heading");
  } finally {
    drawing.destroy();
    unstage();
  }
});

test("MI7 shell: without a shell, a screen is drawn as before", () => {
  const host = stage(1280);
  const drawing = plain.mount(host, home(), at("home"), () => {}, { mode: "light" });
  try {
    same(host.querySelectorAll("header, nav, .mi-skip, [aria-live]").length, 0, "shell parts drawn");
    same(host.firstElementChild?.className, "mi-frame", "the frame");
  } finally {
    drawing.destroy();
    unstage();
  }
});

test("MI7 shell: the skip link moves the focus to main and leaves the address as it is", () => {
  const host = stage(1280);
  const drawing = plain.mount(host, home(), at("home"), () => {}, { mode: "light", shell: shellOf([]) });
  const before = location.href;
  try {
    const skip = host.querySelector<HTMLAnchorElement>("a.mi-skip")!;
    skip.focus();
    same(document.activeElement, skip, "the skip link takes the focus");
    ok(click(skip), "the skip link was followed as a link");
    same(document.activeElement, host.querySelector("main"), "the focus after the skip link");
    same(location.href, before, "the address");
  } finally {
    drawing.destroy();
    unstage();
  }
});

test("MI7 shell: the person's menu is a menu button that Enter, Space, the arrows, Home, End, Escape and Tab work", () => {
  const host = stage(1280);
  const opened: string[] = [];
  const drawing = plain.mount(host, home(), at("home"), () => {}, { mode: "light", shell: shellOf(opened) });
  try {
    const button = host.querySelector<HTMLButtonElement>('header button[aria-haspopup="menu"]')!;
    ok(button, "no menu button in the banner");
    same(button.textContent, "Your menu", "the button's words");
    const menu = document.getElementById(button.getAttribute("aria-controls")!)!;
    same(menu?.getAttribute("role"), "menu", "the menu's role");
    const items = () => [...menu.querySelectorAll<HTMLElement>('[role="menuitem"]')];
    same(items().map((i) => i.textContent), ["Appearance", "Screens", "Sign out"], "the menu's items");
    same(items().map((i) => i.tagName), ["A", "A", "BUTTON"], "what each item is");
    same(items().map((i) => i.getAttribute("href")), ["/look", "/screens", null], "where each item leads");
    const shut = (what: string) => {
      same(button.getAttribute("aria-expanded"), "false", what + ": aria-expanded");
      ok(!seen(menu), what + ": the menu shows");
    };
    shut("at first");
    button.focus();
    key(button, "Enter");
    same(button.getAttribute("aria-expanded"), "true", "Enter: aria-expanded");
    ok(seen(menu), "Enter: the menu is hidden");
    same(document.activeElement, items()[0], "Enter: the focus");
    key(document.activeElement!, "ArrowDown");
    same(document.activeElement, items()[1], "ArrowDown");
    key(document.activeElement!, "ArrowDown");
    key(document.activeElement!, "ArrowDown");
    same(document.activeElement, items()[0], "ArrowDown wraps");
    key(document.activeElement!, "ArrowUp");
    same(document.activeElement, items()[2], "ArrowUp wraps");
    key(document.activeElement!, "Home");
    same(document.activeElement, items()[0], "Home");
    key(document.activeElement!, "End");
    same(document.activeElement, items()[2], "End");
    key(document.activeElement!, "Escape");
    shut("Escape");
    same(document.activeElement, button, "Escape: the focus");
    key(button, " ");
    same(document.activeElement, items()[0], "Space: the focus");
    key(document.activeElement!, "Tab");
    shut("Tab");
    key(button, "ArrowUp");
    same(document.activeElement, items()[2], "ArrowUp on the button: the focus");
    key(document.activeElement!, "Escape");
    key(button, "ArrowDown");
    same(document.activeElement, items()[0], "ArrowDown on the button: the focus");
    key(document.activeElement!, " ");
    same(opened, ["Appearance"], "Space on an item opens it");
    shut("after an item opened");
    same(opened.length, 1, "opened by the keys");
  } finally {
    drawing.destroy();
    unstage();
  }
});

test("MI7 shell: a pointer opens the person's menu, a press outside closes it, and its items open in place", () => {
  const host = stage(1280);
  const opened: string[] = [];
  const drawing = plain.mount(host, home(), at("home"), () => {}, { mode: "light", shell: shellOf(opened) });
  try {
    const button = host.querySelector<HTMLButtonElement>('header button[aria-haspopup="menu"]')!;
    const menu = document.getElementById(button.getAttribute("aria-controls")!)!;
    const item = (label: string) => [...menu.querySelectorAll<HTMLElement>('[role="menuitem"]')].find((i) => i.textContent === label)!;
    click(button);
    same(button.getAttribute("aria-expanded"), "true", "a click opens it");
    host.querySelector("main")!.dispatchEvent(new PointerEvent("pointerdown", { bubbles: true }));
    same(button.getAttribute("aria-expanded"), "false", "a press outside closes it");
    click(button);
    ok(click(item("Screens")), "a plain click on Screens was left to the browser");
    same(opened, ["Screens"], "what a plain click opened");
    click(button);
    ok(!click(item("Appearance"), { ctrlKey: true }), "a click with a key held was taken over");
    ok(!click(item("Appearance"), { button: 1 }), "a middle click was taken over");
    same(opened, ["Screens"], "what clicks with a key held opened here");
    click(item("Sign out"));
    same(opened, ["Screens", "Sign out"], "Sign out");
    click(button);
    click(button);
    same(button.getAttribute("aria-expanded"), "false", "a second click closes it");
  } finally {
    drawing.destroy();
    unstage();
  }
});

test("MI7 shell: the apps' navigation and the breadcrumbs mark the screen shown, and link the rest", () => {
  const host = stage(1280);
  const opened: string[] = [];
  const drawing = plain.mount(host, home(), at("home"), () => {}, { mode: "light", shell: shellOf(opened) });
  try {
    const nav = host.querySelector('nav[aria-label="Apps"]')!;
    const links = [...nav.querySelectorAll("a")];
    same(links.map((a) => a.textContent), ["Home", "Campaigns", "Audiences", "Delivery", "Fleet"], "the apps and the open app's places");
    same(
      [...nav.querySelectorAll('[aria-current="page"]')].map((a) => a.textContent),
      ["Audiences"],
      "the entry marked current",
    );
    ok(links.every((a) => a.getAttribute("href")), "an entry without an address");
    same(links[2]!.closest("ul")!.closest("li")?.querySelector("a")?.textContent, "Campaigns", "the open app's places are inside its entry");
    ok(click(links[4]!), "a plain click on an app was left to the browser");
    same(opened, ["Fleet"], "what a plain click opened");
    ok(!click(links[3]!, { metaKey: true }), "a click with a key held was taken over");
    const crumbs = host.querySelector('nav[aria-label="Breadcrumb"]')!;
    const levels = [...crumbs.querySelectorAll("ol > li")];
    same(levels.map((l) => l.textContent), ["Home", "Campaigns", "Audiences"], "the levels");
    same(levels.map((l) => l.querySelector("a")?.getAttribute("href") ?? null), ["/", "/apps/campaigns?account=self", null], "their links");
    same(
      [...crumbs.querySelectorAll('[aria-current="page"]')].map((c) => [c.tagName, c.textContent]),
      [["SPAN", "Audiences"]],
      "the level marked current",
    );
    click(levels[1]!.querySelector("a")!);
    same(opened, ["Fleet", "Campaigns"], "a level opened in place");
  } finally {
    drawing.destroy();
    unstage();
  }
});

test("MI7 shell: at a phone's width the navigation folds into a button, which opens and closes it", async () => {
  for (const width of [320, 600]) {
    const host = stage(width);
    const drawing = plain.mount(host, home(), at("home"), () => {}, { mode: "light", shell: shellOf([]) });
    try {
      const nav = host.querySelector<HTMLElement>('nav[aria-label="Apps"]')!;
      const toggle = nav.querySelector<HTMLButtonElement>("button[aria-expanded]")!;
      ok(seen(toggle), width + ": no button for the navigation");
      same(toggle.textContent, "Apps", width + ": the button's words");
      const list = document.getElementById(toggle.getAttribute("aria-controls")!)!;
      ok(nav.contains(list), width + ": the button controls something else");
      const entry = () => [...nav.querySelectorAll("a")].find((a) => a.textContent === "Fleet")!;
      same(toggle.getAttribute("aria-expanded"), "false", width + ": at first");
      ok(!seen(entry()), width + ": the folded navigation shows its entries");
      click(toggle);
      same(toggle.getAttribute("aria-expanded"), "true", width + ": opened");
      ok(seen(entry()), width + ": the opened navigation hides its entries");
      entry().focus();
      key(entry(), "Escape");
      same(toggle.getAttribute("aria-expanded"), "false", width + ": Escape");
      same(document.activeElement, toggle, width + ": the focus after Escape");
      ok(!seen(entry()), width + ": Escape left the entries shown");
      key(toggle, "Enter");
      same(toggle.getAttribute("aria-expanded"), "true", width + ": Enter");
      key(toggle, " ");
      same(toggle.getAttribute("aria-expanded"), "false", width + ": Space");
      ok(host.scrollWidth <= width, width + ": scrolls sideways, " + host.scrollWidth);
    } finally {
      drawing.destroy();
      unstage();
    }
  }
  const host = stage(1280);
  const drawing = plain.mount(host, home(), at("home"), () => {}, { mode: "light", shell: shellOf([]) });
  try {
    const nav = host.querySelector<HTMLElement>('nav[aria-label="Apps"]')!;
    ok(!seen(nav.querySelector("button")), "a desk's width shows the button");
    ok([...nav.querySelectorAll("a")].every(seen), "a desk's width hides an entry");
  } finally {
    drawing.destroy();
    unstage();
  }
  await settled();
});

test("MI7 shell: at a desk's width the screen takes the room beside the navigation, not a narrow card in the middle", () => {
  const host = stage(1280);
  const drawing = plain.mount(host, home(), at("home"), () => {}, { mode: "light", shell: shellOf([]) });
  try {
    const nav = host.querySelector('nav[aria-label="Apps"]')!.getBoundingClientRect();
    const column = host.querySelector("main .mi-column")!.getBoundingClientRect();
    ok(column.left >= nav.right, "the column is under the navigation");
    ok(column.left - nav.right < 64, `the column starts ${column.left - nav.right} pixels from the navigation`);
    ok(column.width > (host.getBoundingClientRect().right - nav.right) * 0.8, `the column is ${column.width} pixels wide`);
  } finally {
    drawing.destroy();
    unstage();
  }
});

test("MI7 shell: the live region announces the screen's title, and a new step's", async () => {
  const host = stage(1280);
  const drawing = plain.mount(host, home(), at("loading"), () => {}, { mode: "light", shell: shellOf([]) });
  try {
    const region = host.querySelector<HTMLElement>('[aria-live="polite"]')!;
    await until("the title announced", () => region.textContent === "Loading");
    drawing.update(at("home"));
    await until("the new title announced", () => region.textContent === "You're signed in");
    same(document.activeElement, host.querySelector('[data-role="title"]'), "the focus after the step changed");
    ok(!seen(region), "the live region shows");
  } finally {
    drawing.destroy();
    unstage();
  }
});

test("MI7 shell: each control of the shell is a target of 44 by 44 pixels, at a phone's and a desk's width", () => {
  for (const width of [320, 1280]) {
    const host = stage(width);
    const drawing = plain.mount(host, home(), at("home"), () => {}, { mode: "light", shell: shellOf([]) });
    try {
      host.querySelector<HTMLButtonElement>('nav[aria-label="Apps"] button')!.click();
      host.querySelector<HTMLButtonElement>('header button[aria-haspopup="menu"]')!.click();
      const controls = [...host.querySelectorAll<HTMLElement>("header a, header button, nav a, nav button")].filter(seen);
      ok(controls.length >= 9, width + ": controls measured " + controls.length);
      for (const c of controls) {
        const r = c.getBoundingClientRect();
        ok(r.width >= 44 && r.height >= 44, `${width}: ${c.textContent} is ${r.width} by ${r.height}`);
      }
    } finally {
      drawing.destroy();
      unstage();
    }
  }
});

test("MI7 shell: at a phone's width every item of the person's open menu lies inside the host, with a short account name and a long one", () => {
  for (const width of [320, 375]) {
    for (const account of ["Acme", "Example Organization Name"]) {
      const host = stage(width);
      const drawing = plain.mount(host, home(), at("home"), () => {}, { mode: "light", shell: { ...shellOf([]), account } });
      try {
        host.querySelector<HTMLButtonElement>('header button[aria-haspopup="menu"]')!.click();
        const box = host.getBoundingClientRect();
        const items = [...host.querySelectorAll<HTMLElement>('[role="menuitem"]')];
        same(items.length, 3, `${width}, ${account}: the menu's items`);
        for (const item of items) {
          const r = item.getBoundingClientRect();
          ok(r.left >= box.left && r.right <= box.right, `${width}, ${account}: ${item.textContent} lies at ${r.left}..${r.right}, the host at ${box.left}..${box.right}`);
        }
      } finally {
        drawing.destroy();
        unstage();
      }
    }
  }
});

test("MI7 shell: Home in the frame of each of its starters keeps its frame, its options and its regions less the brand, beside the navigation at a desk's width and folded at a phone's", () => {
  const starters = parts.versions["os/home"]!;
  // A rail holds a screen's progress, which Home has not: no starter of
  // Home is laid out in it, and the plain way lays out no rail at all.
  same([...new Set(starters.map((m) => m.arrangement.frame))].sort(), ["center", "full", "split", "top"], "the frames of Home's starters");
  ok(!plain.frames.includes("rail"), "the plain way lays out a rail");
  starters.forEach((made, i) => {
    const view = viewOf("os/home", i, "quiet", "neutral");
    const a = view.arrangement;
    const name = made.origin.choices["name"];
    // The regions kept, in reading order: each with its roles less the
    // brand, which the banner carries; one left empty is not drawn.
    const kept = Object.entries(a.regions)
      .map(([region, roles]) => [region, (roles ?? []).filter((r) => r !== "brand")] as const)
      .filter(([region, roles]) => region === "main" || roles.length);
    for (const width of [1280, 375]) {
      const where = `${name} at ${width}`;
      const host = stage(width);
      const drawing = plain.mount(host, view, at("home"), () => {}, { mode: "light", shell: shellOf([]) });
      try {
        same(host.dataset.frame, a.frame, where + ": the frame");
        for (const [option, value] of Object.entries(a.options)) same(host.dataset[option], value, `${where}: the option ${option}`);
        const regions = [...host.querySelectorAll<HTMLElement>(".mi-frame > [data-region]")];
        same(regions.map((r) => r.dataset.region), [...kept.map(([r]) => r).filter((r) => r !== "main"), "main"], where + ": the regions drawn");
        for (const [region, roles] of kept) {
          const element = regions.find((r) => r.dataset.region === region)!;
          const drawn = [...(element.querySelector(".mi-column") ?? element).children].map((c) => (c as HTMLElement).dataset.role ?? "");
          same(drawn, roles.filter((r) => drawn.includes(r)), `${where}: the roles of ${region}, in order`);
          ok(drawn.includes("title") || region !== "main", where + ": no title in main");
        }
        same(host.querySelectorAll('[data-role="brand"]').length, 1, where + ": brands drawn");
        ok(host.querySelector(".mi-head")!.contains(host.querySelector('[data-role="brand"]')), where + ": the brand is not in the banner");
        const page = host.querySelector(".mi-page")!.getBoundingClientRect();
        const column = host.querySelector("main .mi-column")!.getBoundingClientRect();
        // The column takes the room of the page beside, or below, the navigation.
        ok(column.left - page.left < 64 && page.right - column.right < 64, `${where}: the column lies at ${column.left}..${column.right}, the page at ${page.left}..${page.right}`);
        const toggle = host.querySelector('nav[aria-label="Apps"] > button')!;
        same(seen(toggle), width < 720, where + ": the navigation folded");
        ok(host.scrollWidth <= width, `${where}: scrolls sideways, ${host.scrollWidth}`);
      } finally {
        drawing.destroy();
        unstage();
      }
    }
  });
});
