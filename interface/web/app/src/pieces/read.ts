// Reading a piece's data: the checks every kind makes before it trusts a
// value, since the data comes from the flow and may be of any shape.

/** Whether the value is an object with fields: neither an array nor null. */
export const isObject = (v: unknown): v is Record<string, unknown> => typeof v === "object" && v !== null && !Array.isArray(v);

/** Whether the value is a text with at least one character. */
export const isText = (v: unknown): v is string => typeof v === "string" && v !== "";
