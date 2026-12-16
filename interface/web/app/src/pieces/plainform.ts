// The plain form every picture has: a table or a list, under the picture in
// a details closed by default, or alone, open, when the picture is not drawn.
import { el } from "./dom";

/** A column of a table: its name, and whether its cells are numbers, set to the end. */
export interface Column {
  label: string;
  numeric?: boolean;
}

/**
 * A table with its caption: a row of column names, then one row a row. Under
 * 480 pixels of the piece's width (pieces.css) it is drawn as one block a
 * row, each cell under its column's name, never as a scroller: each cell
 * holds its column's name for that, hidden while the table is a table. A
 * cell holds words, or a part (a control, a name with its detail) put in its
 * value as it is.
 */
export function table(columns: readonly Column[], rows: readonly (readonly (string | Node)[])[], caption?: string): HTMLTableElement {
  const t = el("table", "mi-table");
  if (caption) t.append(el("caption", undefined, caption));
  const head = el("tr");
  for (const c of columns) {
    const th = el("th", c.numeric ? "mi-number" : undefined, c.label);
    th.scope = "col";
    head.append(th);
  }
  t.append(el("thead"));
  t.tHead!.append(head);
  const body = el("tbody");
  for (const row of rows) {
    const tr = el("tr");
    columns.forEach((c, i) => {
      const cell = el(i === 0 ? "th" : "td", c.numeric ? "mi-number" : undefined);
      if (i === 0) cell.scope = "row";
      const given = row[i] ?? "";
      const value = el("span", "mi-cell-value", typeof given === "string" ? given : undefined);
      if (typeof given !== "string") value.append(given);
      cell.append(el("span", "mi-cell-name", c.label), value);
      tr.append(cell);
    });
    body.append(tr);
  }
  t.append(body);
  return t;
}

/** A list, one entry an item. */
export function list(items: readonly (string | Node)[]): HTMLUListElement {
  const ul = el("ul", "mi-plain-list");
  for (const item of items) {
    const li = el("li");
    li.append(item);
    ul.append(li);
  }
  return ul;
}

/** What a piece with no data reads: the piece's own sentence, as an empty list does. */
export function empty(text: string): HTMLParagraphElement {
  return el("p", "mi-empty", text);
}

/**
 * The picture with its plain form under it, in a details closed by default
 * whose summary is the kind's word for it (words.table).
 */
export function withPlain(pictureElement: Element, plain: Node, summary: string): HTMLElement {
  const box = el("div", "mi-shown");
  const details = el("details", "mi-plain");
  details.append(el("summary", "mi-plain-summary", summary), plain);
  box.append(pictureElement, details);
  return box;
}

/** The plain form alone, open, where no picture is drawn. */
export function alone(plain: Node): HTMLElement {
  const box = el("div", "mi-plain mi-alone");
  box.append(plain);
  return box;
}
