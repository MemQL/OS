// The same narrow grammar guards both the text box and the API renderer.
// A full 39-character account and 100-character repository can exceed the
// usual ID limit. No credentials, escaping, query or fragment are accepted.
export function repositoryURL(value: unknown): value is string {
  if (typeof value !== "string") return false;
  const match = /^https:\/\/github\.com\/([A-Za-z0-9](?:[A-Za-z0-9-]{0,37}[A-Za-z0-9])?)\/([A-Za-z0-9_.-]{1,100})$/.exec(value);
  return !!match && !match[1]!.includes("--") && !/^(?:\.|\.\.)$|\.git$/i.test(match[2]!);
}
