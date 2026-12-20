// Parse only supported presentation settings. Never retain the profile itself.
export interface Formats {
  language?: string;
  timezone?: string;
}
export function formats(value: unknown): Formats {
  const f: Formats = {};
  if (!value || typeof value !== "object" || Array.isArray(value)) return f;
  const { language, timezone } = value as Record<string, unknown>;
  try {
    if (typeof language === "string" && language.length <= 64 && /^[a-z]{2,3}(?:-[a-z0-9]{2,8})*$/i.test(language)) {
      const supported = Intl.DateTimeFormat.supportedLocalesOf(language)[0];
      if (supported) f.language = supported;
    }
  } catch {}
  try {
    if (
      typeof timezone === "string" &&
      timezone.length <= 96 &&
      /^[A-Za-z][A-Za-z0-9_+-]*(\/[A-Za-z0-9_+-]+){0,2}$/.test(timezone)
    ) {
      new Intl.DateTimeFormat("en", { timeZone: timezone });
      f.timezone = timezone;
    }
  } catch {}
  return f;
}
