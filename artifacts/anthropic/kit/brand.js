// The company's look: its name, its colours by day and by night, its mark.
// A brand has four colours for each: background, text, accent and what is
// written on the accent. Every other tone of a page is mixed from these four
// here, each just strong enough to be read.
//
// Without a kit the page wears neutral greys, and the company's name as it was
// given.

export const PLAIN = {
  light: { background: '#F4F4F2', text: '#1B1B1A', accent: '#2C2C2A', onAccent: '#FFFFFF' },
  dark: { background: '#0D0D0C', text: '#F3F3F0', accent: '#E6E6E1', onAccent: '#141413' },
};
const ROLES = Object.keys(PLAIN.light);
const READABLE = 4.6; // to one; 4.5 is asked for, and mixing rounds

const parts = hex => [1, 3, 5].map(i => parseInt(hex.slice(i, i + 2), 16));
const mix = (a, b, share) => '#' + parts(a).map((v, i) => Math.round(v + (parts(b)[i] - v) * share).toString(16).padStart(2, '0')).join('');
const light = hex => {
  const [r, g, b] = parts(hex).map(v => ((v /= 255) <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4));
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
};
export const contrast = (a, b) => {
  const [low, high] = [light(a), light(b)].sort((x, y) => x - y);
  return (high + 0.05) / (low + 0.05);
};
// The least of b in a that can be read on every one of these grounds.
const until = (a, b, grounds, least = READABLE) => {
  for (let share = 0; share < 1; share += 0.02) {
    const c = mix(a, b, share);
    if (grounds.every(g => contrast(c, g) >= least)) return c;
  }
  return b;
};

export function tones(kit, night) {
  const { background, text, accent, onAccent } = kit;
  const raised = night ? mix(background, text, 0.085) : mix(background, '#ffffff', 0.72);
  const hover = mix(raised, text, night ? 0.08 : 0.055);
  const grounds = [background, raised, hover];
  const open = mix(raised, accent, night ? 0.2 : 0.1);
  return {
    background, text, accent, raised, hover, open,
    // A place that something is put into lies as deep as the page's ground.
    well: night ? mix(background, '#000000', 0.25) : mix(background, text, 0.025),
    line: mix(background, text, night ? 0.2 : 0.13),
    edge: until(mix(background, text, 0.3), text, grounds, 3),
    quiet: until(mix(background, text, 0.45), text, [...grounds, open]),
    accentText: until(accent, text, [...grounds, open]),
    onAccent: [onAccent, text, background, '#ffffff', '#000000'].find(c => contrast(c, accent) >= READABLE - 0.1) ?? onAccent,
  };
}

const picture = mark => (/^image\/(svg\+xml|png|webp)$/.test(mark?.mediaType) && /^[a-z0-9+/]+=*$/i.test(mark.data)
  ? `data:${mark.mediaType};base64,${mark.data}` : '');

const root = document.documentElement;
const night = matchMedia('(prefers-color-scheme: dark)');
export const isDark = () => (/^(light|dark)$/.test(root.dataset.theme) ? root.dataset.theme === 'dark' : night.matches);

// brand: the answer of get_brand. on.changed is called when the mark to show is
// another one, because the theme changed.
export function wear(brand) {
  const [day, dark] = ['light', 'dark'].map(mode => {
    const kit = brand?.[mode];
    const whole = kit && ROLES.every(r => /^#[0-9a-f]{6}$/i.test(kit[r])) && contrast(kit.text, kit.background) >= 4.5;
    return tones(whole ? kit : PLAIN[mode], mode === 'dark');
  });
  for (const tone of Object.keys(day)) root.style.setProperty(`--${tone}`, `light-dark(${day[tone]}, ${dark[tone]})`);
  const marks = { light: picture(brand?.markLight ?? brand?.mark), dark: picture(brand?.markDark ?? brand?.mark) };
  return { name: typeof brand?.name === 'string' ? brand.name : '', mark: () => marks[isDark() ? 'dark' : 'light'] };
}

export function onTheme(changed) {
  night.addEventListener('change', changed);
  new MutationObserver(changed).observe(root, { attributes: true, attributeFilter: ['data-theme'] });
}
