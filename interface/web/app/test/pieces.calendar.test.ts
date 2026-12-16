// The calendar piece: the events of a range of days as a month, a week, an
// agenda or a timeline, with the marker for now and the count of a full day
// drawn only when their data is there.
import { test, ok, same } from "./harness";
import { drawAt, exampleState, noSideways, parts, targets, unstage, viewWith, type ExampleKind, type LookId } from "./fixtures";
import type { Contents, View } from "../src/view";
import type { FlowState } from "../src/state";

interface Event { id: string; title: string; start: string; end: string; allDay?: boolean; place?: string }
interface Calendar { from: string; to: string; now?: string; events: Event[] }

const WAYS = ["month", "week", "agenda", "line"] as const;

const kind = (): ExampleKind => {
  const k = parts.examples.find((x) => x.id === "calendar");
  if (!k) throw new Error("no example calendar in parts.json");
  return k;
};

/** The sample's data, a fresh copy. */
const sample = (): Calendar => JSON.parse(JSON.stringify((kind().state as FlowState).pieces!.calendar)) as Calendar;

/** The example in the way, in the look, with the contents given or its own. */
function calendarView(way: string, look: LookId = "quiet", contents?: Contents): View {
  const k = kind();
  const w = k.ways.find((x) => x.id === way)!;
  return viewWith(w.arrangement, w.id, look, "neutral", `example calendar ${way}`, "normal", contents ?? k.contents);
}

/** The state with the data given, or the sample's. */
function stateWith(data?: unknown): FlowState {
  const s = exampleState(kind());
  return data === undefined ? s : { ...s, pieces: { calendar: data } };
}

/** Draws the example in the way at the width, with the data, and returns its host and its piece. */
function drawCalendar(way: string, width: number, data?: unknown, look?: LookId, contents?: Contents) {
  const drawn = drawAt(calendarView(way, look, contents), stateWith(data), width);
  const box = drawn.host.querySelector<HTMLElement>('.mi-piece[data-role="calendar"]');
  ok(box, `${way}: no calendar piece`);
  return { ...drawn, box };
}

/** How many lines an element's words take, or the part of them given: a box whose middle is below the line before starts a line. */
function lines(e: Element, part?: string): number {
  const r = document.createRange();
  r.selectNodeContents(e);
  if (part !== undefined) {
    const texts: Text[] = [];
    const walk = document.createTreeWalker(e, NodeFilter.SHOW_TEXT);
    for (let t = walk.nextNode(); t; t = walk.nextNode()) texts.push(t as Text);
    const from = texts.map((t) => t.data).join("").indexOf(part);
    ok(from >= 0, `"${part}" is not in "${e.textContent}"`);
    let at = 0;
    let started = false;
    for (const t of texts) {
      if (!started && from < at + t.length) {
        r.setStart(t, from - at);
        started = true;
      }
      if (started && from + part.length <= at + t.length) {
        r.setEnd(t, from + part.length - at);
        break;
      }
      at += t.length;
    }
  }
  let n = 0;
  let bottom = -Infinity;
  for (const x of [...r.getClientRects()].filter((x) => x.width > 0).sort((a, b) => a.top - b.top)) {
    if (x.top + x.height / 2 > bottom) n++;
    bottom = x.top + x.height / 2 > bottom ? x.bottom : Math.max(bottom, x.bottom);
  }
  return n;
}

/** A colour the page computes, as its sRGB bytes and alpha, read through a pixel of a canvas. */
const ink = document.createElement("canvas").getContext("2d", { willReadFrequently: true })!;
function bytes(colour: string): number[] {
  ink.clearRect(0, 0, 1, 1);
  ink.fillStyle = "rgba(0, 0, 0, 0)";
  ink.fillStyle = colour;
  ink.fillRect(0, 0, 1, 1);
  return [...ink.getImageData(0, 0, 1, 1).data];
}

/** The colour painted behind an element: the backgrounds of its ancestors, each over those beyond it, down to the first opaque one, over white. */
function behind(e: Element): number[] {
  const layers: number[][] = [];
  for (let a = e.parentElement; a; a = a.parentElement) {
    const c = bytes(getComputedStyle(a).backgroundColor);
    if (c[3]! > 0) layers.unshift(c);
    if (c[3] === 255) break;
  }
  return layers.reduce((under, [r, g, b, a]) => [r!, g!, b!].map((v, i) => Math.round(under[i]! * (1 - a! / 255) + v * (a! / 255))), [255, 255, 255]);
}

/** The contrast of two sRGB colours. */
function contrast(a: number[], b: number[]): number {
  const lum = (c: number[]) => c.slice(0, 3).map((v) => (v / 255 <= 0.04045 ? v / 255 / 12.92 : ((v / 255 + 0.055) / 1.055) ** 2.4)).reduce((s, v, i) => s + v * [0.2126, 0.7152, 0.0722][i]!, 0);
  const [x, y] = [lum(a), lum(b)].sort((p, q) => q - p);
  return (x! + 0.05) / (y! + 0.05);
}

/** The words of each element of the selector, their spaces made one. */
const texts = (root: ParentNode, selector: string) => [...root.querySelectorAll(selector)].map((e) => (e.textContent ?? "").replace(/\s+/g, " ").trim());

/** The month's cell of the day of the month, in the month's own weeks. */
function cell(box: HTMLElement, date: string): HTMLTableCellElement {
  const c = [...box.querySelectorAll<HTMLTableCellElement>(".mi-month td")].find((td) => td.querySelector(".mi-date")?.textContent === date);
  ok(c, `no cell ${date}`);
  return c;
}

/** The week's column headed by the words given. */
function column(box: HTMLElement, heading: string): HTMLElement {
  const c = [...box.querySelectorAll<HTMLElement>(".mi-week-day")].find((d) => d.querySelector("h3")?.textContent === heading);
  ok(c, `no column ${heading}`);
  return c;
}

/** The colour the palette's name has in the piece, as the page computes it. */
function colour(box: HTMLElement, name: string, property: "color" | "background-color" = "color"): string {
  const probe = document.createElement("span");
  probe.style.setProperty(property, `var(--mi-c-${name})`);
  box.append(probe);
  const c = getComputedStyle(probe).getPropertyValue(property);
  probe.remove();
  return c;
}

const event = (id: string, start: string, end: string, more: Partial<Event> = {}): Event => ({ id, title: id[0]!.toUpperCase() + id.slice(1), start, end, ...more });

test("calendar: the example is in parts.json with its four ways", () => {
  same(kind().ways.map((w) => [w.id, w.label]), [["month", "A month"], ["week", "A week"], ["agenda", "An agenda"], ["line", "A timeline"]], "the ways");
});

test("calendar: a month lays out its weeks from Monday, whether it starts on a Monday or a Sunday", () => {
  try {
    const june = drawCalendar("month", 1280, { from: "2026-06-01", to: "2026-06-30", events: [event("fitting", "2026-06-10T10:00", "2026-06-10T11:00")] }).box;
    same(texts(june, ".mi-month caption"), ["June"], "the month's name");
    same(texts(june, ".mi-month thead th"), ["Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"], "the days' names");
    const rows = [...june.querySelectorAll(".mi-month tbody tr")];
    same(texts(rows[0]!, ".mi-date"), ["1", "2", "3", "4", "5", "6", "7"], "the first week of a month that starts on a Monday");
    same(texts(rows.at(-1)!, ".mi-date"), ["29", "30", "1 Jul", "2 Jul", "3 Jul", "4 Jul", "5 Jul"], "its last week");
    const november = drawCalendar("month", 1280, { from: "2026-11-01", to: "2026-11-30", events: [event("fitting", "2026-11-10T10:00", "2026-11-10T11:00")] }).box;
    const weeks = [...november.querySelectorAll(".mi-month tbody tr")];
    same(weeks.length, 6, "the weeks of a month that starts on a Sunday and ends on a Monday");
    same(texts(weeks[0]!, ".mi-date"), ["26 Oct", "27 Oct", "28 Oct", "29 Oct", "30 Oct", "31 Oct", "1"], "its first week");
    same(texts(weeks[5]!, ".mi-date"), ["30", "1 Dec", "2 Dec", "3 Dec", "4 Dec", "5 Dec", "6 Dec"], "its last week");
    same(texts(november, ".mi-month thead th"), ["Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"], "its days' names");
  } finally {
    unstage();
  }
});

test("calendar: in a month, the days outside the range are quiet and hold no event", () => {
  try {
    const data: Calendar = {
      from: "2026-12-08", to: "2026-12-20",
      events: [event("fair", "2026-12-05", "2026-12-09", { allDay: true }), event("review", "2026-12-10T10:00", "2026-12-10T11:00")],
    };
    const { box } = drawCalendar("month", 1280, data);
    const inside = [...box.querySelectorAll<HTMLTableCellElement>(".mi-month td:not([data-outside])")];
    same(inside.map((td) => td.querySelector(".mi-date")?.textContent), ["8", "9", "10", "11", "12", "13", "14", "15", "16", "17", "18", "19", "20"], "the days inside");
    const outside = [...box.querySelectorAll<HTMLTableCellElement>(".mi-month td[data-outside]")];
    same(outside.length, 35 - 13, "the days outside");
    for (const td of outside) {
      same(td.querySelectorAll(".mi-event").length, 0, `day ${td.textContent} holds an event`);
      same(getComputedStyle(td.querySelector(".mi-date")!).color, colour(box, "textQuiet"), `day ${td.textContent}'s number is not quiet`);
      same(getComputedStyle(td).backgroundColor, "rgba(0, 0, 0, 0)", `day ${td.textContent} is on a surface`);
    }
    same(getComputedStyle(inside[0]!).backgroundColor, colour(box, "surface", "background-color"), "a day inside is on the surface");
    same(texts(box, ".mi-month .mi-event").map((t) => t.replace("All day ", "")), ["Fair", "Fair", "10:00 Review"], "the events inside the range");
  } finally {
    unstage();
  }
});

test("calendar: an event over several days shows on each day it touches, in the month and in the week", () => {
  try {
    const { box } = drawCalendar("month", 1280);
    const fair = [...box.querySelectorAll<HTMLTableCellElement>(".mi-month td")].filter((td) => td.textContent?.includes("Book fair"));
    same(fair.map((td) => td.querySelector(".mi-date")?.textContent), ["8", "9", "10"], "the days of the book fair");
    const data = sample();
    data.now = "2026-12-09T12:00";
    data.events.push(event("night", "2026-12-11T22:00", "2026-12-12T02:00"));
    const week = drawCalendar("week", 1280, data).box;
    const rows: string[] = [];
    for (const day of ["Tue 8", "Wed 9", "Thu 10"]) {
      const bar = [...column(week, day).querySelectorAll<HTMLElement>(".mi-event:not(.mi-timed)")].find((e) => e.textContent?.includes("Book fair"));
      ok(bar, `${day}: no bar for the book fair`);
      rows.push(bar.style.getPropertyValue("--mi-at"));
    }
    same(new Set(rows).size, 1, `the book fair is in one row of the band: ${rows}`);
    same(texts(column(week, "Mon 7"), ".mi-event").length + texts(column(week, "Sun 13"), ".mi-event").length, 0, "the days the events do not touch");
  } finally {
    unstage();
  }
});

test("calendar: in a week, a timed event under a day that crosses midnight is drawn in each day's hours; one of a day or more is in the band with its times", () => {
  try {
    const data = sample();
    data.now = "2026-12-09T12:00";
    data.events.push(event("night", "2026-12-11T22:00", "2026-12-12T02:00"));
    data.events.push(event("trip", "2026-12-11T09:00", "2026-12-13T18:00"));
    const week = drawCalendar("week", 1280, data).box;
    const night = (day: string) => [...column(week, day).querySelectorAll<HTMLElement>(".mi-timed")].find((e) => e.textContent?.includes("Night"));
    for (const [day, shows] of [["Fri 11", "22:00"], ["Sat 12", "–02:00"]] as const) {
      const e = night(day);
      ok(e, `${day}: the night is not in the day's hours`);
      same(e.querySelector(".mi-spoken")?.textContent?.replace(/\s+/g, " "), "11 Dec 22:00 – 12 Dec 02:00", `${day}: the night's words do not say its time`);
      same(e.querySelector(".mi-time[aria-hidden]")?.textContent, shows, `${day}: the night's time shown`);
    }
    same(texts(week, ".mi-event:not(.mi-timed)").filter((t) => t.includes("Night")).length, 0, "the night is in the band");
    const hours = [...week.querySelectorAll<HTMLElement>(".mi-week-hours [data-hour]")].map((h) => Number(h.dataset.hour));
    ok(hours.includes(0) && hours.includes(23), `the hours do not run through the night: ${hours}`);
    const trip = (day: string) => [...column(week, day).querySelectorAll<HTMLElement>(".mi-event:not(.mi-timed)")].find((e) => e.textContent?.includes("Trip"));
    for (const [day, shows] of [["Fri 11", "09:00"], ["Sat 12", undefined], ["Sun 13", "–18:00"]] as const) {
      const e = trip(day);
      ok(e, `${day}: the trip of more than a day is not in the band`);
      same(e.querySelector(".mi-time[aria-hidden]")?.textContent, shows, `${day}: the trip's time shown`);
      same(e.querySelector(".mi-spoken")?.textContent?.replace(/\s+/g, " "), "11 Dec 09:00 – 13 Dec 18:00", `${day}: the trip's words do not say its time`);
    }
  } finally {
    unstage();
  }
});

test("calendar: in a month, a full day shows two events, then how many more", () => {
  try {
    const { box } = drawCalendar("month", 1280);
    same(texts(cell(box, "17"), ".mi-event"), ["09:00 Print proofs", "10:30 Team check-in"], "the first two of four");
    same(texts(cell(box, "17"), ".mi-more"), ["2 more"], "the count of the others");
    same(texts(cell(box, "14"), ".mi-event"), ["10:00 Layout review", "11:00 Photo shoot"], "the first two of three");
    same(texts(cell(box, "14"), ".mi-more"), ["1 more"], "the count of the third");
    same(texts(cell(box, "1"), ".mi-event"), ["10:00 Planning"], "one event");
    same(cell(box, "1").querySelectorAll(".mi-more").length, 0, "no count where every event shows");
    const data = sample();
    data.events.push(event("call", "2026-12-16T09:00", "2026-12-16T09:30"));
    same(texts(cell(drawCalendar("month", 1280, data).box, "16"), ".mi-event"), ["All day Training day", "09:00 Call"], "a day's bars before its times");
  } finally {
    unstage();
  }
});

test("calendar: a week is the week of now when now is in the range, else the week of from", () => {
  try {
    same(texts(drawCalendar("week", 1280).box, ".mi-week-day h3"), ["Mon 14", "Tue 15", "Wed 16", "Thu 17", "Fri 18", "Sat 19", "Sun 20"], "the week of now");
    const data = sample();
    delete data.now;
    const fromWeek = ["Mon 30", "Tue 1", "Wed 2", "Thu 3", "Fri 4", "Sat 5", "Sun 6"];
    const noNow = drawCalendar("week", 1280, data).box;
    same(texts(noNow, ".mi-week-day h3"), fromWeek, "the week of from, with no now");
    same(texts(noNow, ".mi-week-day[data-outside] h3"), ["Mon 30"], "the day before the range");
    same(noNow.querySelectorAll(".mi-week-day[data-outside] .mi-event").length, 0, "events outside the range");
    data.now = "2027-01-05T10:00";
    same(texts(drawCalendar("week", 1280, data).box, ".mi-week-day h3"), fromWeek, "the week of from, with now after the range");
  } finally {
    unstage();
  }
});

test("calendar: in a week, two events at once stand side by side in equal columns, apart", () => {
  try {
    const { box } = drawCalendar("week", 1280);
    const monday = column(box, "Mon 14");
    const at = (title: string) => {
      const e = [...monday.querySelectorAll<HTMLElement>(".mi-timed")].find((x) => x.textContent?.includes(title));
      ok(e, `no ${title}`);
      return e.getBoundingClientRect();
    };
    const review = at("Layout review");
    const shoot = at("Photo shoot");
    const copy = at("Copy check");
    ok(review.right <= shoot.left + 0.5, `the review (${review.left} to ${review.right}) is not before the shoot (${shoot.left} to ${shoot.right})`);
    ok(Math.abs(review.width - shoot.width) <= 1, `columns of ${review.width} and ${shoot.width}`);
    ok(review.top < shoot.top && review.bottom > shoot.top, "the two are not drawn at their times");
    ok(Math.abs(copy.width - (shoot.right - review.left)) <= 2, `an event alone takes the day's width: ${copy.width} of ${shoot.right - review.left}`);
    ok(copy.top >= shoot.bottom, "the copy check is not after the shoot");
    same(texts(monday, ".mi-timed"), ["10:00 Layout review", "11:00 Photo shoot", "15:00 Copy check"], "each event's start, then its title");
  } finally {
    unstage();
  }
});

test("calendar: in a week, an event too narrow for its time and a word has its title on one line, cut short, and its time for a screen reader only", () => {
  try {
    const { box } = drawCalendar("week", 1280);
    const monday = column(box, "Mon 14");
    const chip = (title: string) => {
      const e = [...monday.querySelectorAll<HTMLElement>(".mi-timed")].find((x) => x.textContent?.includes(title));
      ok(e, `no ${title}`);
      return e;
    };
    for (const title of ["Layout review", "Photo shoot"]) {
      const words = chip(title).querySelector<HTMLElement>(".mi-words")!;
      const style = getComputedStyle(words);
      const height = words.getBoundingClientRect().height;
      ok(height <= parseFloat(style.lineHeight) + 1, `${title}: its words take ${height} pixels, more than a line of ${style.lineHeight}`);
      same(style.textOverflow, "ellipsis", `${title}: its title is not cut short`);
      const time = chip(title).querySelector<HTMLElement>(".mi-time")!.getBoundingClientRect();
      ok(time.width <= 1 && time.height <= 1, `${title}: its time is drawn, ${time.width} by ${time.height}`);
    }
    const copy = chip("Copy check");
    ok(copy.querySelector<HTMLElement>(".mi-time")!.getBoundingClientRect().width > 16, "an event wide enough does not show its time");
    same(getComputedStyle(copy.querySelector<HTMLElement>(".mi-words")!).whiteSpace, "normal", "an event wide enough does not wrap its words");
  } finally {
    unstage();
  }
});

test("calendar: in a week, an all-day event is in the band above the hours", () => {
  try {
    const { box } = drawCalendar("week", 1280);
    const training = [...column(box, "Wed 16").querySelectorAll<HTMLElement>(".mi-event")];
    same(training.map((e) => e.classList.contains("mi-timed")), [false], "the training day is not at a time");
    same(texts(column(box, "Wed 16"), ".mi-event"), ["All day Training day"], "its words");
    const firstHour = box.querySelector<HTMLElement>(".mi-week-hours [data-hour]")!.getBoundingClientRect();
    ok(training[0]!.getBoundingClientRect().bottom <= firstHour.top + 1, "the band is not above the hours");
    for (const e of box.querySelectorAll<HTMLElement>(".mi-timed")) {
      ok(e.getBoundingClientRect().top >= training[0]!.getBoundingClientRect().bottom, `${e.textContent} is in the band`);
    }
  } finally {
    unstage();
  }
});

test("calendar: a week's hours cover its events, at least eight of them", () => {
  try {
    const hours = (box: HTMLElement) => [...box.querySelectorAll<HTMLElement>(".mi-week-hours [data-hour]")].map((h) => h.dataset.hour);
    const within = (name: string, box: HTMLElement) => {
      for (const day of box.querySelectorAll<HTMLElement>(".mi-week-day")) {
        const area = day.querySelector("ul")!.getBoundingClientRect();
        for (const e of day.querySelectorAll<HTMLElement>(".mi-timed")) {
          const r = e.getBoundingClientRect();
          ok(r.top >= area.top - 0.5 && r.bottom <= area.bottom + 0.5, `${name}: ${e.textContent} lies outside the hours, ${r.top} to ${r.bottom} in ${area.top} to ${area.bottom}`);
        }
      }
    };
    const week = drawCalendar("week", 1280).box;
    same(hours(week), ["9", "10", "11", "12", "13", "14", "15", "16", "17"], "from the first start to the last end, a moment taking a little time");
    within("the sample", week);
    same(texts(week, ".mi-week-hours [data-hour]")[0], "09:00", "an hour's label");
    const data = sample();
    data.events.push(event("early", "2026-12-15T06:30", "2026-12-15T07:00"), event("late", "2026-12-15T21:00", "2026-12-15T23:00"));
    const long = drawCalendar("week", 1280, data).box;
    same(hours(long), Array.from({ length: 17 }, (_, i) => String(6 + i)), "from six to eleven at night");
    within("early and late", long);
    const one: Calendar = { from: "2026-12-01", to: "2026-12-31", events: [event("call", "2026-12-02T10:00", "2026-12-02T11:00")] };
    same(hours(drawCalendar("week", 1280, one).box), ["10", "11", "12", "13", "14", "15", "16", "17"], "eight hours for one hour's event");
    const night: Calendar = { from: "2026-12-01", to: "2026-12-31", events: [event("print", "2026-12-02T20:00", "2026-12-02T23:30")] };
    same(hours(drawCalendar("week", 1280, night).box), ["16", "17", "18", "19", "20", "21", "22", "23"], "eight hours that end at midnight");
  } finally {
    unstage();
  }
});

test("calendar: the agenda leaves out the days with nothing on them, and writes all-day", () => {
  try {
    const { box } = drawCalendar("agenda", 1280);
    same(texts(box, ".mi-agenda h3"), [
      "Tuesday 1 December", "Tuesday 8 December", "Wednesday 9 December", "Thursday 10 December", "Monday 14 December Now",
      "Wednesday 16 December", "Thursday 17 December", "Tuesday 22 December", "Tuesday 29 December",
    ], "the days with events");
    const day = (heading: string) => [...box.querySelectorAll<HTMLElement>(".mi-agenda-day")].find((d) => d.querySelector("h3")?.textContent?.startsWith(heading))!;
    same(texts(day("Wednesday 16"), "dt"), ["All day"], "an all-day event's time");
    same(texts(day("Wednesday 16"), "dd"), ["Training day Meeting room"], "its title and place");
    same(texts(day("Monday 14"), "dt"), ["10:00–11:30", "11:00–13:00", "15:00–16:00"], "times");
    same(texts(day("Monday 14"), "dd .mi-place"), ["Studio", "Studio"], "places, where given");
    same(texts(day("Thursday 17"), "dt"), ["09:00–10:00", "10:30–11:00", "13:00–15:30", "17:00"], "a moment's time");
    ok(box.querySelector(".mi-alone"), "the agenda is not alone");
    same(box.querySelectorAll("details, svg, table").length, 0, "a picture in the agenda");
  } finally {
    unstage();
  }
});

test("calendar: a timeline has a row for each event in order of start; more than twelve draw the agenda", () => {
  try {
    const { box } = drawCalendar("line", 1280);
    const bars = [...box.querySelectorAll<SVGRectElement>('svg rect[data-mark="bar"]')];
    same(texts(box, ".mi-timeline-titles span"), [
      "Planning", "Book fair", "Layout review", "Photo shoot", "Copy check", "Training day",
      "Print proofs", "Team check-in", "Cover shoot", "Print deadline", "Delivery", "Wrap-up",
    ], "a title for each event, in order of start");
    same(bars.length, 12, "a bar for each event");
    const y = bars.map((b) => Number(b.getAttribute("y")));
    const x = bars.map((b) => Number(b.getAttribute("x")));
    ok(y.every((v, i) => i === 0 || v > y[i - 1]!), `the rows are not in order: ${y}`);
    ok(x.every((v, i) => i === 0 || v >= x[i - 1]! - 6), `the bars are not in order of start: ${x}`);
    const width = Number(box.querySelector("svg")!.getAttribute("width"));
    ok(bars.every((b) => Number(b.getAttribute("x")) >= 0 && Number(b.getAttribute("x")) + Number(b.getAttribute("width")) <= width), "a bar outside the picture");
    const fair = bars[1]!;
    const day = width / 31;
    ok(Math.abs(Number(fair.getAttribute("width")) - 3 * day) <= 1, `the three days of the fair are ${fair.getAttribute("width")} wide, a day ${day}`);
    ok(Math.abs(Number(fair.getAttribute("x")) - 7 * day) <= 1, `the fair starts at ${fair.getAttribute("x")}, want ${7 * day}`);
    const titles = [...box.querySelectorAll<HTMLElement>(".mi-timeline-titles span")].map((t) => t.getBoundingClientRect());
    const svgBox = box.querySelector("svg")!.getBoundingClientRect();
    const now = box.querySelector('svg line[data-mark="line"]')!.getBoundingClientRect();
    bars.forEach((b, i) => {
      const r = b.getBoundingClientRect();
      ok(titles[i]!.bottom <= r.top + 0.5 || titles[i]!.top >= r.bottom - 0.5, `the title ${i} is on its bar`);
      ok(titles[i]!.left >= svgBox.left - 0.5 && titles[i]!.right <= svgBox.right + 0.5, `the title ${i} leaves the picture`);
      ok(titles[i]!.right <= now.left || titles[i]!.left >= now.right, `the title ${i} lies on the line for now`);
    });
    same(texts(box, ".mi-timeline-days span").slice(0, 2), ["7 Dec", "14 Dec"], "the days above, at a spacing that fits");
    const crossing = sample();
    crossing.events.splice(2, 0, event("stand-up", "2026-12-14T08:00", "2026-12-14T08:15", { title: "A stand-up before now" }));
    crossing.events.pop();
    const crossed = drawCalendar("line", 1280, crossing).box;
    const line = crossed.querySelector('svg line[data-mark="line"]')!.getBoundingClientRect();
    for (const t of crossed.querySelectorAll<HTMLElement>(".mi-timeline-titles span")) {
      const r = t.getBoundingClientRect();
      ok(r.right <= line.left || r.left >= line.right, `the title ${t.textContent} lies on the line for now`);
    }
    const many = sample();
    many.events.push(event("extra", "2026-12-30T10:00", "2026-12-30T11:00"));
    const crowded = drawCalendar("line", 1280, many).box;
    same(crowded.querySelectorAll("svg").length, 0, "a timeline of thirteen events");
    ok(crowded.querySelector(".mi-alone .mi-agenda h3"), "the agenda alone in its place");
  } finally {
    unstage();
  }
});

test("calendar: now in the range draws one marker in each way, and now outside it none", () => {
  try {
    const marks = (way: string, data?: Calendar) => {
      const { box } = drawCalendar(way, 1280, data);
      return {
        box,
        month: [...box.querySelectorAll<HTMLElement>(".mi-month td[aria-current='date']")].map((td) => texts(td, ".mi-date, .mi-tag").join(" ")),
        week: [...box.querySelectorAll<HTMLElement>(".mi-week .mi-now")].map((n) => n.closest(".mi-week-day")!.querySelector("h3")!.textContent),
        weekWord: texts(box, ".mi-week-hours .mi-now-word"),
        agenda: texts(box, ".mi-agenda h3 .mi-tag"),
        line: box.querySelectorAll('svg line[data-mark="line"]').length,
        lineWord: texts(box, ".mi-timeline-days .mi-now-word"),
      };
    };
    const month = marks("month");
    same([month.month, month.agenda], [["14 Now"], ["Now"]], "the month's day of now, and the agenda's under it");
    ok(getComputedStyle(month.box.querySelector(".mi-month td[aria-current]")!).outlineColor === colour(month.box, "accentEdge"), "the day of now is not outlined in accentEdge");
    const week = marks("week");
    same([week.week, week.weekWord], [["Mon 14"], ["Now"]], "the week's line at now, with its word");
    const line = week.box.querySelector<HTMLElement>(".mi-week .mi-now")!.getBoundingClientRect();
    const review = [...week.box.querySelectorAll<HTMLElement>(".mi-timed")].find((e) => e.textContent?.includes("Layout review"))!.getBoundingClientRect();
    const hour = week.box.querySelector<HTMLElement>(".mi-week-hours [data-hour='10']")!.getBoundingClientRect().top - week.box.querySelector<HTMLElement>(".mi-week-hours [data-hour='9']")!.getBoundingClientRect().top;
    ok(Math.abs(review.top - line.top - hour / 2) <= 2, `the line for 09:30 is not half an hour above the review: ${line.top}, ${review.top}, an hour ${hour}`);
    same(marks("agenda").agenda, ["Now"], "the agenda's tag");
    const timeline = marks("line");
    same([timeline.line, timeline.lineWord], [1, ["Now"]], "the timeline's line, with its word");
    for (const now of ["2027-01-05T10:00", "2026-11-30T23:59", undefined]) {
      const data = sample();
      if (now) data.now = now;
      else delete data.now;
      for (const way of WAYS) {
        const m = marks(way, data);
        same([m.month, m.week, m.weekWord, m.agenda, m.line, m.lineWord], [[], [], [], [], 0, []], `${way}, now ${now}: a marker`);
        ok(!/\bNow\b/.test(m.box.textContent ?? ""), `${way}, now ${now}: the word now`);
        same(m.box.querySelectorAll("[aria-current]").length, 0, `${way}, now ${now}: a day marked current`);
      }
    }
    const empty = sample();
    empty.now = "2026-12-15T12:00";
    same(texts(drawCalendar("agenda", 1280, empty).box, ".mi-agenda h3").slice(4, 6), ["Monday 14 December", "Tuesday 15 December Now"], "the day of now in the agenda, though nothing is on it");
  } finally {
    unstage();
  }
});

test("calendar: no year is written anywhere", () => {
  try {
    const data = sample();
    for (const e of data.events) {
      e.start = e.start.replace("2026", "2031");
      e.end = e.end.replace("2026", "2031");
    }
    data.from = "2031-12-01";
    data.to = "2031-12-31";
    data.now = "2031-12-15T09:30";
    for (const d of [undefined, data]) {
      for (const way of WAYS) {
        for (const width of [320, 1280]) {
          const { box } = drawCalendar(way, width, d);
          const words: string[] = [];
          const walk = document.createTreeWalker(box, NodeFilter.SHOW_TEXT);
          while (walk.nextNode()) words.push(walk.currentNode.nodeValue ?? "");
          for (const e of box.querySelectorAll("*")) for (const a of e.attributes) if (/^(aria-|title$|alt$)/.test(a.name)) words.push(a.value);
          for (const w of words) ok(!/(19|20)\d\d/.test(w), `${way} at ${width}: a year in ${JSON.stringify(w.slice(0, 80))}`);
        }
      }
    }
  } finally {
    unstage();
  }
});

test("calendar: the same data draws the same whatever the machine's zone, an event near midnight on its own day", () => {
  const data: Calendar = {
    from: "2026-12-01", to: "2026-12-31", now: "2026-12-14T23:45",
    events: [event("late", "2026-12-14T23:30", "2026-12-14T23:59"), event("early", "2026-12-15T00:15", "2026-12-15T00:45"), event("fair", "2026-12-01", "2026-12-01", { allDay: true })],
  };
  const drawAll = () => WAYS.map((way) => drawCalendar(way, 1280, data).box.innerHTML);
  const local = ["getFullYear", "getMonth", "getDate", "getDay", "getHours", "getMinutes", "getTimezoneOffset", "toLocaleString", "toLocaleDateString", "toLocaleTimeString", "toString", "toDateString", "toTimeString"] as const;
  const kept = Object.fromEntries(local.map((name) => [name, Date.prototype[name]]));
  const Format = Intl.DateTimeFormat;
  try {
    const month = drawCalendar("month", 1280, data).box;
    same(texts(cell(month, "14"), ".mi-event"), ["23:30 Late"], "the late event on its own day");
    same(texts(cell(month, "15"), ".mi-event"), ["00:15 Early"], "the early event on its own day");
    same(texts(cell(month, "1"), ".mi-event"), ["All day Fair"], "the all-day event on its day");
    same(texts(drawCalendar("agenda", 1280, data).box, ".mi-agenda h3"), ["Tuesday 1 December", "Monday 14 December Now", "Tuesday 15 December"], "the days");
    const here = drawAll();
    for (const [zone, hours] of [["Pacific/Kiritimati", 14], ["Pacific/Pago_Pago", -11]] as const) {
      const shift = (d: Date) => new Date(d.getTime() + hours * 3600000);
      const p = Date.prototype as unknown as Record<string, unknown>;
      p.getFullYear = function (this: Date) { return shift(this).getUTCFullYear(); };
      p.getMonth = function (this: Date) { return shift(this).getUTCMonth(); };
      p.getDate = function (this: Date) { return shift(this).getUTCDate(); };
      p.getDay = function (this: Date) { return shift(this).getUTCDay(); };
      p.getHours = function (this: Date) { return shift(this).getUTCHours(); };
      p.getMinutes = function (this: Date) { return shift(this).getUTCMinutes(); };
      p.getTimezoneOffset = () => -hours * 60;
      for (const name of ["toLocaleString", "toLocaleDateString", "toLocaleTimeString"] as const) {
        const own = kept[name] as (locales?: string | string[], options?: Intl.DateTimeFormatOptions) => string;
        p[name] = function (this: Date, locales?: string | string[], options?: Intl.DateTimeFormatOptions) { return own.call(this, locales, { timeZone: zone, ...options }); };
      }
      (Intl as { DateTimeFormat: unknown }).DateTimeFormat = function (locales?: string | string[], options?: Intl.DateTimeFormatOptions) {
        return new Format(locales, { timeZone: zone, ...options });
      };
      same(drawAll(), here, `drawn again as if the machine were in ${zone}`);
      for (const name of local) p[name] = kept[name];
      (Intl as { DateTimeFormat: unknown }).DateTimeFormat = Format;
    }
  } finally {
    for (const name of local) (Date.prototype as unknown as Record<string, unknown>)[name] = kept[name];
    (Intl as { DateTimeFormat: unknown }).DateTimeFormat = Format;
    unstage();
  }
});

test("calendar: under its least width only the agenda is drawn; from it, the picture with the agenda closed under it", () => {
  try {
    for (const [way, least] of [["month", 560], ["week", 560], ["line", 480]] as const) {
      for (const width of [320, 500, 600, 1280]) {
        const { box, host } = drawCalendar(way, width);
        const room = box.querySelector<HTMLElement>(".mi-calendar")!.clientWidth;
        const picture = room >= least;
        const drawn = { month: ".mi-month", week: ".mi-week", line: ".mi-timeline svg" }[way];
        same(box.querySelectorAll(drawn).length, picture ? 1 : 0, `${way} at ${width} (${room}): the picture`);
        same(box.querySelectorAll(".mi-alone .mi-agenda").length, picture ? 0 : 1, `${way} at ${width}: the agenda alone`);
        if (picture) {
          const details = box.querySelector<HTMLDetailsElement>("details.mi-plain")!;
          ok(details && !details.open, `${way} at ${width}: the agenda is not closed under the picture`);
          same(texts(details, "summary"), ["Show the schedule as a list"], `${way}: the summary`);
          ok(details.querySelector(".mi-agenda h3"), `${way}: the agenda under the picture`);
        }
        noSideways(`${way} at ${width}`, host, width);
        targets(`${way} at ${width}`, host);
      }
    }
  } finally {
    unstage();
  }
});

test("calendar: data that cannot be read, or holds no event in its range, draws the piece's empty sentence", () => {
  try {
    const good = (change: (c: Calendar) => void): Calendar => {
      const c = sample();
      change(c);
      return c;
    };
    const bad: unknown[] = [
      undefined, null, 3, "December", {}, { from: "2026-12-01", to: "2026-12-31" }, { from: "2026-12-01", to: "2026-12-31", events: "many" },
      good((c) => (c.to = "2026-11-30")), good((c) => (c.from = "2026-02-30")), good((c) => (c.from = "2026-12-1")), good((c) => (c.now = "2026-12-14T25:00")),
      good((c) => (c.now = "2026-12-14")), good((c) => (c.events[0]!.start = "2026-12-01")), good((c) => (c.events[1]!.start = "2026-12-08T09:00")),
      good((c) => (c.events[0]!.end = "2026-12-01T09:00")), good((c) => (c.events[0]!.title = "")), good((c) => ((c.events[0] as unknown as Record<string, unknown>).title = 7)),
      good((c) => (c.events = [])), good((c) => (c.events = [event("later", "2027-01-02T10:00", "2027-01-02T11:00")])), good((c) => (c.events[2] = null as unknown as Event)),
    ];
    for (const data of bad) {
      for (const way of ["month", "agenda"]) {
        const state = data === undefined ? { ...stateWith(), pieces: {} } : stateWith(data);
        const drawn = drawAt(calendarView(way), state, 1280);
        const box = drawn.host.querySelector<HTMLElement>(".mi-piece")!;
        same(texts(box, ".mi-empty"), ["Nothing is planned yet."], `${way}, ${JSON.stringify(data)?.slice(0, 120)}: the empty sentence`);
        same(box.querySelectorAll("svg, table, dl, details, .mi-week").length, 0, `${way}, ${JSON.stringify(data)?.slice(0, 120)}: drawn`);
      }
    }
  } finally {
    unstage();
  }
});

test("calendar: data the check takes, with an empty now, a now of null or a place of null, draws its events", () => {
  try {
    const noNow = sample() as unknown as Record<string, unknown>;
    noNow.now = "";
    const nullNow = sample() as unknown as Record<string, unknown>;
    nullNow.now = null;
    const nullPlace = sample();
    (nullPlace.events[0] as unknown as Record<string, unknown>).place = null;
    for (const [name, data] of [["an empty now", noNow], ["a now of null", nullNow], ["a place of null", nullPlace]] as const) {
      for (const way of WAYS) {
        const { box } = drawCalendar(way, 1280, data);
        same(box.querySelectorAll(".mi-empty").length, 0, `${way}, ${name}: the empty sentence`);
        same(box.querySelectorAll(".mi-agenda .mi-fact").length, 14, `${way}, ${name}: the agenda's events`);
      }
    }
  } finally {
    unstage();
  }
});

test("calendar: a year before 100 is read as written", () => {
  try {
    const data: Calendar = { from: "0050-12-01", to: "0050-12-31", now: "0050-12-14T09:30", events: [event("old", "0050-12-14T10:00", "0050-12-14T11:00")] };
    const day = new Date(0);
    day.setUTCFullYear(50, 11, 14);
    const heading = `${new Intl.DateTimeFormat("en-GB", { weekday: "long", timeZone: "UTC" }).format(day)} 14 December`;
    for (const way of WAYS) {
      const { box } = drawCalendar(way, 1280, data);
      same(box.querySelectorAll(".mi-empty").length, 0, `${way}: the year 0050 draws the empty sentence`);
      same(texts(box, ".mi-agenda h3")[0], `${heading} Now`, `${way}: the agenda's day`);
    }
    const month = drawCalendar("month", 1280, data).box;
    same(texts(month, "caption"), ["December"], "the month of the year 0050");
    same(month.querySelector("td[aria-current] .mi-date")?.textContent, "14", "now in the month of the year 0050");
    same(month.querySelectorAll<HTMLTableCellElement>("td[aria-current]")[0]?.cellIndex, (day.getUTCDay() + 6) % 7, "the 14th under its day's name");
  } finally {
    unstage();
  }
});

test("calendar: on the timeline, a title too long for its place stays on its bar's side of the line for now, cut short there", () => {
  try {
    const data = sample();
    for (const e of data.events) e.title = "W".repeat(60);
    for (const width of [640, 1280]) {
      const { box } = drawCalendar("line", width, data);
      const svg = box.querySelector("svg")!;
      const now = svg.querySelector('line[data-mark="line"]')!.getBoundingClientRect();
      const bars = [...svg.querySelectorAll('[data-mark="bar"]')].map((b) => b.getBoundingClientRect());
      const titles = [...box.querySelectorAll<HTMLElement>(".mi-timeline-titles > *")];
      same(titles.length, bars.length, `${width}: a title for each bar`);
      titles.forEach((t, i) => {
        const r = t.getBoundingClientRect();
        const bar = bars[i]!;
        ok(r.right <= now.left || r.left >= now.right, `${width}: title ${i} lies on the line for now: ${r.left}–${r.right}, the line at ${now.left}`);
        if (bar.left >= now.right) ok(r.left >= now.right, `${width}: title ${i} is before the line and its bar after it`);
        if (bar.right <= now.left) ok(r.right <= now.left, `${width}: title ${i} is after the line and its bar before it`);
        ok(r.width >= Math.min(40, now.left - 8), `${width}: title ${i} is cut to ${r.width} pixels`);
        same(getComputedStyle(t).textOverflow, "ellipsis", `${width}: title ${i} is cut without an ellipsis`);
      });
    }
  } finally {
    unstage();
  }
});

test("calendar: on the timeline, a title near either end of the range takes the other side of the line for now when its own side has no room, and reads in full", () => {
  try {
    for (const [now, move, title] of [["2026-12-02T09:00", null, "Planning"], ["2026-12-30T12:00", ["2026-12-31T14:00", "2026-12-31T15:00"], "Wrap-up"]] as const) {
      const data = sample();
      data.now = now;
      if (move) Object.assign(data.events.find((e) => e.title === title)!, { start: move[0], end: move[1] });
      for (const width of [640, 1280]) {
        const { box } = drawCalendar("line", width, data);
        const line = box.querySelector('svg line[data-mark="line"]')!.getBoundingClientRect();
        const titles = [...box.querySelectorAll<HTMLElement>(".mi-timeline-titles > *")];
        for (const t of titles) {
          const r = t.getBoundingClientRect();
          ok(r.right <= line.left || r.left >= line.right, `now ${now} at ${width}: "${t.textContent}" lies on the line for now`);
        }
        const t = titles.find((x) => x.textContent === title);
        ok(t, `now ${now} at ${width}: no title "${title}"`);
        ok(t.scrollWidth <= t.clientWidth + 1, `now ${now} at ${width}: "${title}" is cut to ${t.clientWidth} of ${t.scrollWidth} pixels`);
      }
    }
  } finally {
    unstage();
  }
});

test("calendar: the timeline draws one band for each weekend, a weekend cut by the range as much of it as is inside", () => {
  try {
    const bands = (data: Calendar, width: number) => {
      const svg = drawCalendar("line", width, data).box.querySelector("svg")!;
      const day = Number(svg.getAttribute("width")) / (Math.round((Date.parse(data.to) - Date.parse(data.from)) / 864e5) + 1);
      return [...svg.querySelectorAll(".mi-weekend")].map((r) => Math.round(Number(r.getAttribute("width")) / day));
    };
    same(bands(sample(), 1280), [2, 2, 2, 2], "the four weekends of December");
    const cut = { ...sample(), from: "2026-11-29", to: "2026-12-12", now: "2026-12-02T09:00" };
    same(bands(cut, 1280), [1, 2, 1], "a Sunday at the start, a weekend, a Saturday at the end");
  } finally {
    unstage();
  }
});

test("calendar: in a look that lays a fact out as a grid, the agenda's times keep to their column and the titles sit beside them, or under them at twice the text size", () => {
  const root = document.documentElement;
  try {
    const data = sample();
    data.events.push(event("night", "2026-12-14T22:00", "2026-12-15T02:00"));
    for (const size of ["", "200%"]) {
      if (size) root.style.setProperty("font-size", size);
      for (const look of ["square", "blueprint"] as LookId[]) {
        for (const width of size ? [390, 640] : [1280]) {
          for (const way of ["agenda", "month"]) {
            const { box } = drawCalendar(way, width, size ? data : sample(), look);
            const n = `${look} ${way} at ${width}${size ? ", text at 200%" : ""}`;
            const facts = [...box.querySelectorAll<HTMLElement>(".mi-agenda .mi-fact")];
            ok(facts.length > 10, `${n}: no facts`);
            for (const fact of facts) {
              const dt = fact.querySelector("dt")!;
              const dd = fact.querySelector("dd")!;
              ok(dt.scrollWidth <= dt.clientWidth + 1, `${n}: the time "${dt.textContent}" is wider than its box: ${dt.scrollWidth} > ${dt.clientWidth}`);
              const [a, b] = [dt.getBoundingClientRect(), dd.getBoundingClientRect()];
              ok(b.top >= a.bottom - 1 || b.left >= a.right - 1, `${n}: "${dd.textContent}" lies over its time "${dt.textContent}"`);
              if (!size) ok(b.left >= a.right - 1 && b.top < a.bottom && b.bottom > a.top, `${n}: "${dd.textContent}" is not beside its time`);
            }
            if (size && width === 640) {
              same(new Set([...box.querySelectorAll(".mi-agenda-day")].map((d) => Math.round(d.getBoundingClientRect().left))).size, 1, `${n}: the agenda runs in two columns`);
            }
          }
        }
      }
    }
  } finally {
    root.style.removeProperty("font-size");
    unstage();
  }
});

test("calendar: a month is drawn for each month the range touches", () => {
  try {
    const data: Calendar = {
      from: "2026-12-20", to: "2027-01-10", now: "2027-01-05T09:00",
      events: [event("party", "2026-12-31T20:00", "2026-12-31T23:00"), event("start", "2027-01-05T10:00", "2027-01-05T11:00")],
    };
    const { box } = drawCalendar("month", 1280, data);
    same(texts(box, ".mi-month caption"), ["December", "January"], "a table for each month");
    const [dec, jan] = [...box.querySelectorAll<HTMLTableElement>(".mi-month")];
    const dayOf = (t: HTMLTableElement, d: string) => [...t.querySelectorAll<HTMLTableCellElement>("td")].find((td) => td.querySelector(".mi-date")?.textContent === d)!;
    ok(dayOf(dec!, "31").textContent?.includes("Party"), "the 31st of December holds its event");
    ok(dayOf(jan!, "5").textContent?.includes("Start"), "the 5th of January holds its event");
    same(dayOf(jan!, "5").getAttribute("aria-current"), "date", "now in January");
    ok(dayOf(dec!, "1 Jan").hasAttribute("data-outside") && !dayOf(dec!, "1 Jan").querySelector(".mi-event"), "a day of January in December's table holds nothing");
    ok(dayOf(jan!, "31 Dec").hasAttribute("data-outside") && !dayOf(jan!, "31 Dec").querySelector(".mi-event"), "a day of December in January's table holds nothing");
  } finally {
    unstage();
  }
});

test("calendar: in a week, at most three events stand side by side; more are counted", () => {
  try {
    const data = sample();
    for (const i of [1, 2, 3, 4, 5]) data.events.push(event(`meet${i}`, "2026-12-15T10:00", "2026-12-15T11:00", { title: `Meeting ${i}` }));
    const { box } = drawCalendar("week", 1280, data);
    const tuesday = column(box, "Tue 15");
    const items = [...tuesday.querySelectorAll<HTMLElement>("li")];
    same(items.length, 3, "three things side by side");
    same(texts(tuesday, ".mi-timed.mi-event"), ["10:00 Meeting 1", "10:00 Meeting 2"], "the first two events");
    same(texts(tuesday, ".mi-more"), ["3 more"], "how many more");
    const day = tuesday.getBoundingClientRect().width;
    for (const li of items) ok(li.getBoundingClientRect().width >= day / 3 - 4, `a column of ${li.getBoundingClientRect().width} in a day of ${day}`);
  } finally {
    unstage();
  }
});

for (const mode of ["light", "dark"] as const) test(`calendar: the timeline's labels are ringed in the colour behind the plot, in a look that boxes the piece, and again when the colour scheme changes, ${mode}`, () => {
  const real = window.matchMedia;
  const heard: (() => void)[] = [];
  try {
    window.matchMedia = ((media: string) => ({
      matches: false,
      media,
      addEventListener: (_: string, f: () => void) => heard.push(f),
      removeEventListener: (_: string, f: () => void) => heard.splice(heard.indexOf(f), 1),
    })) as unknown as typeof window.matchMedia;
    const drawn = drawAt(calendarView("line", "grouped"), stateWith(), 1280, { mode });
    const box = drawn.host.querySelector<HTMLElement>('.mi-piece[data-role="calendar"]')!;
    const labels = () => [...box.querySelectorAll<HTMLElement>(".mi-timeline .mi-labels > *")];
    const halo = (l: HTMLElement) => bytes(getComputedStyle(l).textShadow.replace(/\)\s.*$/, ")"));
    const alike = (a: number[], b: number[]) => a.slice(0, 3).every((v, i) => Math.abs(v - b[i]!) <= 2);
    ok(labels().length > 12, "no labels");
    for (const l of labels()) ok(alike(halo(l), behind(l)), `the halo of "${l.textContent}" is ${halo(l).slice(0, 3)}, behind it ${behind(l)}`);
    box.style.setProperty("background-color", "rgb(40, 50, 60)");
    for (const h of [...heard]) h();
    for (const l of labels()) ok(alike(halo(l), [40, 50, 60]), `after the scheme changed, the halo of "${l.textContent}" is ${halo(l).slice(0, 3)}`);
  } finally {
    window.matchMedia = real;
    unstage();
  }
});

for (const mode of ["light", "dark"] as const) {
  test(`calendar: the timeline's weekends and ticks show against the colour behind the plot, ${mode}`, () => {
    try {
      for (const look of ["grouped", "raised", "soft", "tidy", "quiet", "terminal"] as LookId[]) {
        const drawn = drawAt(calendarView("line", look), stateWith(), 1280, { mode });
        const box = drawn.host.querySelector<HTMLElement>('.mi-piece[data-role="calendar"]')!;
        const svg = box.querySelector("svg")!;
        const ground = behind(svg);
        for (const guide of [svg.querySelector(".mi-weekend")!, svg.querySelector(".mi-tick")!]) {
          const c = contrast(bytes(getComputedStyle(guide).fill), ground);
          ok(c >= 1.1, `${look} ${mode}: the ${guide.getAttribute("class")} is ${c.toFixed(3)} against the colour behind the plot`);
        }
      }
    } finally {
      unstage();
    }
  });
}

test("calendar: in a look with a column for a fact's name, the agenda's times take the width of the longest, and a range keeps its dash with its times", () => {
  try {
    const data = sample();
    data.events.push(event("night", "2026-12-14T22:00", "2026-12-15T02:00"));
    for (const width of [1280, 320]) {
      const { box } = drawCalendar("agenda", width, data, "terminal");
      const dts = [...box.querySelectorAll<HTMLElement>(".mi-agenda dt")];
      const night = dts.find((d) => d.textContent?.includes("22:00 –"))!;
      ok(night, "no night in the agenda");
      for (const t of night.querySelectorAll(".mi-time")) same(lines(t), 1, `${width}: "${t.textContent}" breaks`);
      ok(night.querySelector(".mi-time")?.textContent?.endsWith("–"), `${width}: the dash is not with the first time`);
      if (width === 1280) {
        const style = getComputedStyle(night);
        same(lines(night), 1, `the night's range takes more than a line (${style.flexBasis}, ${style.fontFamily.slice(0, 20)}, ${night.getBoundingClientRect().width} by ${night.getBoundingClientRect().height}, ${style.lineHeight})`);
        same(new Set(dts.map((d) => Math.round(d.getBoundingClientRect().width))).size, 1, "the times are not one column");
        for (const d of dts) {
          const [t, title] = [d.getBoundingClientRect(), d.nextElementSibling!.getBoundingClientRect()];
          ok(title.top >= t.bottom - 1 || title.left >= t.left + d.scrollWidth - 1, `"${d.textContent}" runs into its title`);
        }
      }
    }
  } finally {
    unstage();
  }
});

test("calendar: the month is a table with a heading for each day, the week a list for each day, and every event's words say its time", () => {
  try {
    const month = drawCalendar("month", 1280).box;
    const table = month.querySelector<HTMLTableElement>("table.mi-month")!;
    same(table.querySelectorAll("thead th[scope='col']").length, 7, "a heading for each day of the week");
    same(table.caption?.textContent, "December", "the table's name");
    const timeOrAllDay = /\d\d:\d\d|All day/;
    for (const e of month.querySelectorAll(".mi-month .mi-event")) ok(timeOrAllDay.test(e.textContent ?? ""), `the month's ${e.textContent} says no time`);
    const week = drawCalendar("week", 1280).box;
    const days = [...week.querySelectorAll<HTMLElement>(".mi-week-day")];
    same(days.map((d) => [d.localName, d.firstElementChild?.localName, d.querySelectorAll("ul").length]), Array(7).fill(["section", "h3", 1]), "a heading and a list for each day");
    for (const e of week.querySelectorAll(".mi-week li")) ok(timeOrAllDay.test(e.textContent ?? ""), `the week's ${e.textContent} says no time`);
    same(week.querySelector(".mi-week-hours")!.getAttribute("aria-hidden"), "true", "the hours' labels are not read");
    same(texts(week, "h3[aria-current='date']"), ["Mon 14"], "the day of now, said");
    const line = drawCalendar("line", 1280).box;
    for (const svg of line.querySelectorAll("svg")) {
      same(svg.getAttribute("aria-hidden"), "true", "an svg not hidden");
      same(svg.textContent, "", "text in an svg");
    }
    for (const layer of line.querySelectorAll(".mi-labels")) same(layer.getAttribute("aria-hidden"), "true", "labels read twice");
  } finally {
    unstage();
  }
});

test("calendar: events sit on the wash and days on the surface, in an ink; the timeline's shapes are marks or guides, guides first", () => {
  try {
    const month = drawCalendar("month", 1280).box;
    const chip = month.querySelector<HTMLElement>(".mi-month .mi-event")!;
    same(getComputedStyle(chip).backgroundColor, colour(month, "wash", "background-color"), "a chip's ground");
    same(getComputedStyle(chip).color, colour(month, "text"), "a chip's ink");
    same(getComputedStyle(cell(month, "14")).backgroundColor, colour(month, "surface", "background-color"), "a day's ground");
    const week = drawCalendar("week", 1280).box;
    const timed = week.querySelector<HTMLElement>(".mi-timed")!;
    same(getComputedStyle(timed).backgroundColor, colour(week, "wash", "background-color"), "a week's event's ground");
    const line = drawCalendar("line", 1280).box;
    const svg = line.querySelector("svg")!;
    same(svg.getAttribute("viewBox"), `0 0 ${svg.getAttribute("width")} ${svg.getAttribute("height")}`, "drawn at its own scale");
    let mark = false;
    for (const shape of svg.querySelectorAll("*")) {
      ok(shape.hasAttribute("data-mark") !== shape.hasAttribute("data-guide"), `a ${shape.localName} is not one of a mark or a guide`);
      ok(["rect", "line"].includes(shape.localName), `a ${shape.localName} in the timeline`);
      if (shape.hasAttribute("data-mark")) mark = true;
      else ok(!mark, "a guide drawn after a mark");
    }
    for (const bar of svg.querySelectorAll('[data-mark="bar"]')) same(bar.getAttribute("class"), "mi-series1", "a bar's colour");
    const now = svg.querySelector<SVGLineElement>('line[data-mark="line"]')!;
    same(getComputedStyle(now).stroke, colour(line, "accentEdge"), "the line for now");
  } finally {
    unstage();
  }
});

test("calendar: new data in the same step is drawn in place, and the agenda under the picture stays open", () => {
  try {
    const { box, drawing } = drawCalendar("month", 1280);
    const details = box.querySelector<HTMLDetailsElement>("details.mi-plain")!;
    details.open = true;
    const summary = details.querySelector<HTMLElement>("summary")!;
    summary.focus();
    const data = sample();
    data.events[0]!.title = "Kick-off";
    drawing.update(stateWith(data));
    same(texts(cell(box, "1"), ".mi-event"), ["10:00 Kick-off"], "the new data in the month");
    ok(box.querySelector<HTMLDetailsElement>("details.mi-plain")?.open, "the agenda closed");
    same(texts(box, ".mi-agenda dd")[0], "Kick-off Meeting room", "the new data in the agenda");
    same(document.activeElement, summary, "the focus");
  } finally {
    unstage();
  }
});

test("calendar: the longest words allowed fit at 320 and 1280 pixels, and at twice the text size", () => {
  const w = (n: number) => "W".repeat(n);
  const root = document.documentElement;
  try {
    const data = sample();
    for (const e of data.events) {
      e.title = w(60);
      e.place = w(60);
    }
    const contents = JSON.parse(JSON.stringify(kind().contents)) as Contents;
    for (const word of ["table", "now", "more", "all-day"]) contents.words![word] = w(40);
    const step = contents.steps[0]!;
    step.calendar = { ...step.calendar!, label: w(80), empty: w(240) };
    for (const size of ["", "200%"]) {
      if (size) root.style.setProperty("font-size", size);
      for (const way of WAYS) {
        for (const width of [320, 640, 1280]) {
          const { host, box } = drawCalendar(way, width, data, "quiet", contents);
          const n = `${way} at ${width}${size ? ", text at 200%" : ""}`;
          noSideways(n, host, width);
          targets(n, host);
          for (const e of box.querySelectorAll<HTMLElement>(".mi-piece > *, .mi-agenda-day, .mi-fact, h3, td, th, .mi-week-day")) {
            ok(e.scrollWidth <= e.clientWidth + 1, `${n}: ${e.className || e.localName} clips sideways: ${e.scrollWidth} > ${e.clientWidth}`);
          }
          for (const t of box.querySelectorAll<HTMLElement>(".mi-time")) {
            ok(t.getClientRects().length === 1 || t.closest(".mi-timed"), `${n}: the time ${t.textContent} breaks across lines`);
          }
          const now = box.querySelector('svg line[data-mark="line"]')?.getBoundingClientRect();
          for (const t of box.querySelectorAll<HTMLElement>(".mi-timeline-titles > *")) {
            const r = t.getBoundingClientRect();
            ok(!now || r.right <= now.left || r.left >= now.right, `${n}: the title ${t.textContent?.slice(0, 12)}… lies on the line for now`);
          }
          for (const f of box.querySelectorAll<HTMLElement>(".mi-date, .mi-more, .mi-week-day h3")) {
            same(lines(f), 1, `${n}: ${f.className || f.localName} "${f.textContent?.slice(0, 16)}" breaks across lines`);
          }
        }
      }
    }
  } finally {
    root.style.removeProperty("font-size");
    unstage();
  }
});

test("calendar: at twice the text size, a day's heading in the agenda breaks only between its weekday and its date", () => {
  const root = document.documentElement;
  try {
    root.style.setProperty("font-size", "200%");
    for (const width of [320, 640, 1280]) {
      const { box } = drawCalendar("agenda", width);
      const headings = [...box.querySelectorAll<HTMLElement>(".mi-agenda h3")];
      ok(headings.length > 5, `${width}: no headings`);
      for (const h of headings) {
        const date = /\d+ [A-Z][a-z]+/.exec(h.textContent ?? "")![0];
        same(lines(h, date), 1, `${width}: "${date}" in "${h.textContent}" breaks across lines`);
      }
    }
  } finally {
    root.style.removeProperty("font-size");
    unstage();
  }
});

test("calendar: at twice the text size the least widths are twice as wide, and a figure stays on one line at 640 pixels", () => {
  const root = document.documentElement;
  try {
    root.style.setProperty("font-size", "200%");
    for (const way of ["month", "week", "line"]) {
      const { box } = drawCalendar(way, 640);
      ok(box.querySelector(".mi-plain.mi-alone"), `${way} at 640, text at 200%: the picture is drawn in less than its least width`);
      for (const f of box.querySelectorAll<HTMLElement>(".mi-date, .mi-time")) same(lines(f), 1, `${way}: "${f.textContent}" breaks across lines`);
    }
    for (const way of ["month", "week"]) {
      const { box } = drawCalendar(way, 1280);
      ok(!box.querySelector(".mi-alone"), `${way} at 1280, text at 200%: the picture is not drawn`);
      for (const f of box.querySelectorAll<HTMLElement>(".mi-date, .mi-more, .mi-week-day h3")) same(lines(f), 1, `${way} at 1280: "${f.textContent}" breaks across lines`);
    }
  } finally {
    root.style.removeProperty("font-size");
    unstage();
  }
});
