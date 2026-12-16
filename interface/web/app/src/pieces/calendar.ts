// A calendar: the events of a range of days drawn as a month, a week, an
// agenda or a timeline. Times are wall-clock times as the flow hands them:
// each is read as if it were in UTC and written back the same way, so no
// machine's zone and no change of clocks moves an event, and now comes from
// the data, never from the clock. Weeks start on Monday; no year is written.
import "./calendar.css";
import { el, picture, svg } from "./dom";
import { fit } from "./fit";
import { labelLayer, place, ring, writeLabels } from "./labels";
import { alone, empty, withPlain } from "./plainform";
import { isObject, isText } from "./read";
import type { DrawPiece, PieceInput } from "./types";

/** Minutes in a day, and milliseconds in a day. */
const DAY = 1440;
const MS = 864e5;
/** The least width of each picture, in pixels at a root font size of 16: under it the agenda is drawn alone. */
const LEAST: Record<string, number> = { month: 560, week: 560, line: 480 };
/** The most events a week draws side by side: when more are at once, the last place says how many more. */
const SIDE = 3;
/** The most events a timeline draws a row for: more draw the agenda. */
const ROWS = 12;
/** How long an event at a time looks in a week, at least, in minutes. */
const SHORTEST = 40;
/** An hour of a week, in lines of its small text (calendar.css's --mi-hour). */
const HOUR = 2.75;

/** One event, read: its minutes counted from 1970 as if they were UTC. */
interface Ev {
  title: string;
  place: string;
  allDay: boolean;
  /** Its first minute, and the minute it ends (after an all-day event's last day). */
  start: number;
  end: number;
  /** Its first and last day; a moment's last day is its first. */
  first: number;
  last: number;
  /** Drawn across its days, not at its times: all day, or a day long or more. */
  bar: boolean;
}

/** A calendar, read: its first and last day, now when inside them, and the events that touch them, in order of start. */
interface Cal {
  from: number;
  to: number;
  now: number | null;
  events: Ev[];
}

const FORM = /^(\d{4})-(\d\d)-(\d\d)(?:T(\d\d):(\d\d))?$/;

/** The minutes from 1970 of a day, or of a time when at is true, in its form; NaN when it is not a real one. A year under 100 is read as written. */
function minutes(s: unknown, at: boolean): number {
  const m = typeof s == "string" ? FORM.exec(s) : null;
  if (!m || !m[4] == at) return NaN;
  const [y, mo, d, h, mi] = m.slice(1).map((x) => Number(x ?? 0)) as [number, number, number, number, number];
  const t = new Date(0);
  t.setUTCFullYear(y, mo - 1, d);
  return t.getUTCFullYear() == y && t.getUTCMonth() == mo - 1 && t.getUTCDate() == d && h < 24 && mi < 60 ? t.getTime() / 6e4 + h * 60 + mi : NaN;
}

/** The calendar in the data, or null when it cannot be read. */
function read(data: unknown): Cal | null {
  if (!isObject(data)) return null;
  const c = data;
  const from = minutes(c.from, false) / DAY;
  const to = minutes(c.to, false) / DAY;
  // A now that is absent, null or empty is no now, as the check takes it.
  const now = c.now === undefined || c.now === null || c.now === "" ? null : minutes(c.now, true);
  if (!(to >= from) || Number.isNaN(now) || !Array.isArray(c.events)) return null;
  const events: Ev[] = [];
  for (const e of c.events as unknown[]) {
    if (!isObject(e)) return null;
    const allDay = e.allDay === true;
    const start = minutes(e.start, !allDay);
    const end = minutes(e.end, !allDay) + (allDay ? DAY : 0);
    if (!isText(e.title) || !(e.place == null || typeof e.place == "string") || !(end >= start)) return null;
    const first = Math.floor(start / DAY);
    const last = Math.floor((end > start ? end - 1 : start) / DAY);
    if (last >= from && first <= to) events.push({ title: e.title, place: typeof e.place == "string" ? e.place : "", allDay, start, end, first, last, bar: allDay || end - start >= DAY });
  }
  events.sort((a, b) => a.start - b.start || a.end - b.end);
  return { from, to, now: now !== null && now >= from * DAY && now < (to + 1) * DAY ? now : null, events };
}

/** A day's words, in English, by a format of Intl's, read in UTC. */
const named = (o: Intl.DateTimeFormatOptions) => {
  const f = new Intl.DateTimeFormat("en-GB", { ...o, timeZone: "UTC" });
  return (day: number) => f.format(day * MS);
};
const weekday = named({ weekday: "short" });
const weekdayLong = named({ weekday: "long" });
const monthLong = named({ month: "long" });
const monthShort = named({ month: "short" });
/** The day of its month, the day of its week (Monday 0), and its Monday. */
const date = (day: number) => new Date(day * MS).getUTCDate();
const dow = (day: number) => (((day + 3) % 7) + 7) % 7;
const monday = (day: number) => day - dow(day);
/** The day of the month and the month's short name: "14 Dec". */
const short = (day: number) => `${date(day)} ${monthShort(day)}`;
/** A minute's time of day, "09:30". */
const hm = (m: number) => {
  const x = ((m % DAY) + DAY) % DAY;
  return `${String(Math.floor(x / 60)).padStart(2, "0")}:${String(x % 60).padStart(2, "0")}`;
};

/** A time, kept on one line. */
const time = (text: string) => el("span", "mi-time", text);

/** When the event is: all day; its time; its time to its end; or, over days, each end's day and time, the dash kept with the first. */
function when(e: Ev, words: Record<string, string>): (string | Node)[] {
  if (e.allDay) return [words["all-day"]!];
  if (e.end == e.start) return [time(hm(e.start))];
  if (e.last == e.first) return [time(`${hm(e.start)}–${hm(e.end)}`)];
  return [time(`${short(e.first)} ${hm(e.start)} –`), " ", time(`${short(Math.floor(e.end / DAY))} ${hm(e.end)}`)];
}

/** Words read aloud and not shown: a bar's time, which its place across the days shows. */
function spoken(parts: (string | Node)[]): HTMLElement {
  const s = el("span", "mi-spoken");
  s.append(...parts);
  return s;
}

/** The tag for now, as the plain way draws a tag. */
function nowTag(words: Record<string, string>): HTMLElement {
  const tags = el("span", "mi-tags");
  tags.append(el("span", "mi-tag", words.now));
  return tags;
}

/** The events on the day, those across days first, then by start. */
const on = (c: Cal, day: number) => c.events.filter((e) => e.first <= day && e.last >= day).sort((a, b) => +b.bar - +a.bar);

/**
 * An event on a day, as a chip: an event within the day shows its start
 * then its title; one over days has its time read aloud, and shows its
 * start on its first day and its end on its last, unless it is all day.
 */
function chip(e: Ev, words: Record<string, string>, day: number): HTMLLIElement {
  const li = el("li", "mi-event");
  if (e.first == e.last && !e.bar) {
    li.append(time(hm(e.start)), " ", e.title);
    return li;
  }
  li.append(spoken(when(e, words)), " ");
  const ends = e.allDay ? "" : `${day == e.first ? hm(e.start) : ""}${day == e.last ? `–${hm(e.end)}` : ""}`;
  if (ends) {
    const t = time(ends);
    t.setAttribute("aria-hidden", "true");
    li.append(t, " ");
  }
  li.append(e.title);
  return li;
}

/** The agenda: each day with events, or now, under its heading, and its events with their times and places. */
function agenda(c: Cal, words: Record<string, string>): HTMLElement {
  const box = el("div", "mi-agenda");
  const today = c.now === null ? null : Math.floor(c.now / DAY);
  // The longest time, in characters: a look with a column for a fact's name makes it that wide.
  let longest = 0;
  for (let d = c.from; d <= c.to; d++) {
    const events = on(c, d);
    if (!events.length && d !== today) continue;
    const day = el("div", "mi-agenda-day");
    // The weekday and the date: a line breaks between them, never inside the date.
    const name = el("span", undefined, `${weekdayLong(d)} `);
    name.append(el("span", "mi-date", `${date(d)} ${monthLong(d)}`));
    const h = el("h3");
    h.append(name);
    if (d === today) h.append(" ", nowTag(words));
    day.append(h);
    if (events.length) {
      const dl = el("dl", "mi-facts");
      for (const e of events) {
        const fact = el("div", "mi-fact");
        const dt = el("dt");
        dt.append(...when(e, words));
        longest = Math.max(longest, dt.textContent!.length);
        const dd = el("dd", undefined, e.title);
        if (e.place) dd.append(" ", el("span", "mi-place", e.place));
        fact.append(dt, dd);
        dl.append(fact);
      }
      day.append(dl);
    }
    box.append(day);
  }
  box.style.setProperty("--mi-when", String(longest));
  return box;
}

/** The first day of the month of a day. */
const monthOf = (day: number) => day - date(day) + 1;

/** A table for each month the range touches. */
function month(c: Cal, words: Record<string, string>): HTMLElement {
  const box = el("div", "mi-months");
  for (let first = monthOf(c.from); first <= c.to; first = monthOf(first + 32)) box.append(oneMonth(c, words, first, monthOf(first + 32) - 1));
  return box;
}

/** A month, its first and last day: a table of its weeks from Monday, each day its number, two events and how many more. */
function oneMonth(c: Cal, words: Record<string, string>, firstDay: number, lastDay: number): HTMLElement {
  const today = c.now === null ? null : Math.floor(c.now / DAY);
  const table = el("table", "mi-month");
  table.append(el("caption", undefined, monthLong(firstDay)));
  const head = el("tr");
  const body = el("tbody");
  for (let day = monday(firstDay), row = head; day <= lastDay + 6 - dow(lastDay); day++) {
    if (day < firstDay + 7 - dow(firstDay)) {
      const th = el("th", undefined, weekday(day));
      th.scope = "col";
      head.append(th);
    }
    if (dow(day) == 0) body.append((row = el("tr")));
    const td = el("td");
    const top = el("div", "mi-day");
    top.append(el("span", "mi-date", day < firstDay || day > lastDay ? short(day) : String(date(day))));
    td.append(top);
    row.append(td);
    if (day < c.from || day > c.to || day < firstDay || day > lastDay) {
      td.dataset.outside = "";
      continue;
    }
    if (day === today) {
      td.setAttribute("aria-current", "date");
      top.append(nowTag(words));
    }
    const events = on(c, day);
    if (!events.length) continue;
    const ul = el("ul");
    ul.append(...events.slice(0, 2).map((e) => chip(e, words, day)));
    td.append(ul);
    if (events.length > 2) td.append(el("p", "mi-more", `${events.length - 2} ${words.more}`));
  }
  table.append(el("thead"), body);
  table.tHead!.append(head);
  return table;
}

/**
 * The week of now when now is in the range, else of from: a column for each
 * day, headed by its name and number, its bars in a band at the top, then
 * its events at their times, those at once side by side, three at most. An
 * event under a day long that crosses midnight is drawn in each day's hours.
 */
function week(c: Cal, words: Record<string, string>): HTMLElement {
  const today = c.now === null ? null : Math.floor(c.now / DAY);
  const start = monday(today ?? c.from);
  const inside = (day: number) => day >= c.from && day <= c.to && day >= start && day < start + 7;
  // The timed events of each day, and the hours they need.
  let lo = 24;
  let hi = 0;
  const timed = c.events.filter((e) => !e.bar).flatMap((e) => {
    const parts = [];
    for (let day = e.first; day <= e.last; day++) {
      if (!inside(day)) continue;
      const s = Math.max(e.start, day * DAY) - day * DAY;
      const v = Math.min(DAY, s + Math.max(Math.min(e.end, (day + 1) * DAY) - day * DAY - s, SHORTEST));
      lo = Math.min(lo, Math.floor(s / 60));
      hi = Math.max(hi, Math.ceil(v / 60));
      parts.push({ e, day, s, v, col: 0, cols: 1 });
    }
    return parts;
  });
  const at = today !== null ? c.now! - today * DAY : null;
  if (at !== null) {
    lo = Math.min(lo, Math.floor(at / 60));
    hi = Math.max(hi, Math.floor(at / 60) + 1);
  }
  if (lo >= hi) [lo, hi] = [9, 17];
  if (hi - lo < 8) {
    hi = Math.min(24, lo + 8);
    lo = hi - 8;
  }
  // Events at once share their time in equal columns, each in the first
  // free one; when they need more than three, the third says how many more.
  timed.sort((a, b) => a.day - b.day || a.s - b.s);
  let group: typeof timed = [];
  let ends: number[] = [];
  let reach = 0;
  const more: { day: number; s: number; v: number; n: number }[] = [];
  const close = () => {
    const over = group.filter((p) => ends.length > SIDE && p.col >= SIDE - 1);
    for (const p of group) p.cols = Math.min(ends.length, SIDE);
    for (const p of over) p.col = SIDE;
    if (over.length) more.push({ day: over[0]!.day, s: Math.min(...over.map((p) => p.s)), v: Math.max(...over.map((p) => p.v)), n: over.length });
    group = [];
    ends = [];
  };
  for (const p of timed) {
    if (p.day * DAY + p.s >= reach) close();
    const col = ends.findIndex((x) => x <= p.day * DAY + p.s);
    p.col = col < 0 ? ends.length : col;
    ends[p.col] = p.day * DAY + p.v;
    group.push(p);
    reach = Math.max(reach, p.day * DAY + p.v);
  }
  close();
  // Bars take the band's first row free on every day they cross.
  const rows: number[] = [];
  const bars = c.events.filter((e) => e.bar).map((e) => {
    const a = Math.max(e.first, c.from, start);
    const z = Math.min(e.last, c.to, start + 6);
    let row = rows.findIndex((x) => x < a);
    if (a <= z) rows[(row = row < 0 ? rows.length : row)] = z;
    return { e, a, z, row };
  });
  const box = el("div", "mi-week");
  box.style.setProperty("--mi-hours", String(hi - lo));
  box.style.setProperty("--mi-band", String(rows.length));
  const hours = el("div", "mi-week-hours");
  hours.setAttribute("aria-hidden", "true");
  const offset = (minute: number) => String(minute / 60 - lo);
  for (let h = lo; h < hi; h++) {
    if (at !== null && Math.abs(h - at / 60) < 0.5) continue;
    const label = el("span", undefined, hm(h * 60));
    label.dataset.hour = String(h);
    label.style.setProperty("--mi-top", String(h - lo));
    hours.append(label);
  }
  if (at !== null) {
    const word = el("span", "mi-now-word", words.now);
    word.style.setProperty("--mi-top", offset(at));
    hours.append(word);
  }
  box.append(hours);
  for (let day = start; day < start + 7; day++) {
    const column = el("section", "mi-week-day");
    const h = el("h3", undefined, `${weekday(day)} ${date(day)}`);
    const ul = el("ul");
    column.append(h, ul);
    box.append(column);
    if (!inside(day)) {
      column.dataset.outside = "";
      continue;
    }
    for (const b of bars) {
      if (b.a > day || b.z < day) continue;
      const li = chip(b.e, words, day);
      li.style.setProperty("--mi-at", String(b.row));
      ul.append(li);
    }
    for (const p of timed) {
      if (p.day !== day || p.col >= p.cols) continue;
      const li = chip(p.e, words, day);
      const size = (p.v - p.s) / 60;
      // Its words in a box of their own, as many lines as its time holds.
      const inner = el("span", "mi-words");
      inner.append(...li.childNodes);
      li.append(inner);
      li.classList.add("mi-timed");
      li.style.setProperty("--mi-top", offset(p.s));
      li.style.setProperty("--mi-size", String(size));
      li.style.setProperty("--mi-col", String(p.col));
      li.style.setProperty("--mi-cols", String(p.cols));
      li.style.setProperty("--mi-lines", String(Math.max(1, Math.floor(size * HOUR - 0.4))));
      ul.append(li);
    }
    for (const m of more) {
      if (m.day !== day) continue;
      const li = el("li", "mi-timed mi-more", `${m.n} ${words.more}`);
      li.style.setProperty("--mi-top", offset(m.s));
      li.style.setProperty("--mi-size", String((m.v - m.s) / 60));
      li.style.setProperty("--mi-col", String(SIDE - 1));
      li.style.setProperty("--mi-cols", String(SIDE));
      ul.append(li);
    }
    if (day === today) {
      h.setAttribute("aria-current", "date");
      const line = el("div", "mi-now");
      line.style.setProperty("--mi-top", offset(at!));
      column.append(line);
    }
  }
  return box;
}

/** The root's font size, in pixels: the timeline's rows grow with the text. */
const rem = () => parseFloat(getComputedStyle(document.documentElement).fontSize) || 16;

/**
 * Draws the timeline into its plot, already in the page at the width: a row
 * for each event, its title above a bar from its start to its end, the days
 * written above at a spacing that fits, and the line for now with its word
 * under the rows.
 */
function timeline(plot: HTMLElement, c: Cal, words: Record<string, string>, width: number): void {
  const r = rem();
  const days = c.to - c.from + 1;
  const day = width / days;
  const x = (m: number) => Math.min(width, Math.max(0, ((m / DAY - c.from) / days) * width));
  const head = 1.75 * r;
  const row = 2.5 * r;
  const foot = c.now === null ? 0 : 1.5 * r;
  const height = head + c.events.length * row + foot;
  const pic = picture(width, height);
  const titles = labelLayer("mi-timeline-titles");
  const marks = labelLayer("mi-timeline-days");
  plot.replaceChildren(pic, titles, marks);
  // The days above: every one, every other, or each Monday, or every other Monday, whichever fits first.
  const all = Array.from({ length: days }, (_, i) => c.from + i);
  const widest = Math.max(...writeLabels(marks, all.map(short)).map((l) => l.getBoundingClientRect().width)) + r;
  const step = [1, 2, 7, 14, 28].find((k) => k * day >= widest) ?? 28;
  const shown = all.filter((d) => (step < 7 ? (d - c.from) % step == 0 : dow(d) == 0 && ((d - monday(c.from)) / 7) % (step / 7) == 0));
  const labels = writeLabels(marks, shown.map(short));
  // Guides first: a band for each weekend, as much of it as is in the
  // range, then a tick at each day written.
  for (const d of all) {
    if (dow(d) < 5 || (dow(d) == 6 && d != c.from)) continue;
    const days = Math.min(c.to, d + 6 - dow(d)) - d + 1;
    pic.append(svg("rect", { x: x(d * DAY), y: head, width: days * day, height: height - head - foot, "data-guide": "band", class: "mi-weekend" }));
  }
  shown.forEach((d, i) => {
    pic.append(svg("rect", { x: x(d * DAY), y: head / 2, width: 1, height: height - foot - head / 2, "data-guide": "tick", class: "mi-tick" }));
    place(labels[i]!, x(d * DAY) + 4, head / 2);
  });
  labels.forEach((l, i) => (x(shown[i]! * DAY) + 4 + l.getBoundingClientRect().width > width ? l.remove() : 0));
  // Each event's bar, at least six pixels wide, its title above it, kept
  // inside the picture and on its bar's side of the line for now, cut short
  // there. A bar across the line keeps its title before it. A side with room
  // for fewer than four letters gives the title to the other side, when that
  // has more: near either end of the range.
  const n = c.now === null ? -width : x(c.now);
  const spans = writeLabels(titles, c.events.map((e) => e.title));
  const wide = spans.map((s) => s.getBoundingClientRect().width + 1);
  c.events.forEach((e, i) => {
    const top = head + i * row;
    const w = Math.max(6, x(e.end) - x(e.start));
    const left = Math.min(x(e.start), width - w);
    pic.append(svg("rect", { x: left, y: top + 1.4 * r, width: w, height: 0.5 * r, rx: 2, "data-mark": "bar", class: "mi-series1" }));
    let at = Math.max(0, Math.min(left, width - wide[i]!));
    if (c.now !== null && at < n + 4 && at + wide[i]! > n - 4) {
      const [before, after] = [n - 4, width - n - 4];
      let late = left >= n || (left + w > n && before < 4 * r);
      if (late ? after < 4 * r && before > after : before < 4 * r && after > before) late = !late;
      at = late ? Math.max(n + 4, Math.min(left, width - wide[i]!)) : Math.max(0, Math.min(left, n - 4 - wide[i]!));
      const room = Math.floor(late ? width - at : n - 4 - at);
      if (wide[i]! > room) spans[i]!.style.setProperty("--mi-room", `${room}px`);
    }
    place(spans[i]!, at, top + 0.7 * r);
  });
  if (c.now !== null) {
    pic.append(svg("line", { x1: n, x2: n, y1: head, y2: height - foot, "data-mark": "line", class: "mi-now-line" }));
    const word = el("span", "mi-now-word", words.now);
    marks.append(word);
    const w = word.getBoundingClientRect().width;
    place(word, Math.max(0, Math.min(n > width / 2 ? n - 4 - w : n + 4, width - w - 1)), height - foot / 2);
  }
}

export const calendar: DrawPiece = (input: PieceInput) => {
  const { words, piece, option } = input;
  const root = el("div", "mi-calendar");
  const plain = el("div");
  const shown = withPlain(el("div"), plain, words.table ?? "");
  const details = shown.lastElementChild!;
  let data = read(input.data);
  /** Whether the picture fits, null until fit tells, and the width it was told. */
  let pictured: boolean | null = null;
  let width = 0;
  /** The data and width the picture and the agenda were last drawn for. */
  let drawn: [Cal | null, number] = [null, -1];
  let agendaOf: Cal | null = null;

  const render = () => {
    if (!data?.events.length) {
      root.replaceChildren(empty(piece.empty));
      drawn = [null, -1];
      agendaOf = null;
      return;
    }
    if (pictured === null) return;
    if (agendaOf !== data) plain.replaceChildren(agenda(data, words));
    agendaOf = data;
    if (!pictured || (option == "line" && data.events.length > ROWS)) {
      root.replaceChildren(alone(plain));
      drawn = [null, -1];
      return;
    }
    if (!details.contains(plain)) details.append(plain);
    if (root.firstChild !== shown) root.replaceChildren(shown);
    const at = option == "line" ? width : 0;
    if (drawn[0] !== data || drawn[1] !== at) {
      drawn = [data, at];
      const pic = option == "month" ? month(data, words) : option == "week" ? week(data, words) : el("div", "mi-plot mi-timeline");
      shown.firstElementChild!.replaceWith(pic);
      if (option == "line") timeline(pic, data, words, width);
    }
    // On every draw, a change of colour scheme too, the timeline reads the
    // colour behind it: its labels' halo and its weekends are drawn in it.
    if (option == "line") ring(shown.firstElementChild as HTMLElement);
  };

  // The least width grows with the root's text, so the picture's words keep to their lines.
  const fitted = fit(root, ((LEAST[option] ?? 560) * rem()) / 16, (yes, w) => {
    pictured = yes;
    width = w;
    render();
  }, !LEAST[option]);
  render();

  return {
    element: root,
    update(next) {
      data = read(next);
      render();
    },
    destroy() {
      fitted.destroy();
    },
  };
};
