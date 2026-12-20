// Only submitted list searches accept free text. Keep both limits aligned
// with the review reader and never use a continuation as a record key.
export function searchText(value: unknown): value is string {
  return typeof value === "string" && value.length <= 160 && Array.from(value).length <= 80 &&
    !/[\p{Cc}\p{Cf}\p{Cs}\p{Zl}\p{Zp}]/u.test(value);
}

export function searchCursor(value: unknown): value is string {
  return typeof value === "string" && /^f\.[a-f0-9]{64}\.[a-zA-Z0-9_-]{1,128}$/.test(value);
}
