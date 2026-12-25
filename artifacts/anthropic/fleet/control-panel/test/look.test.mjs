// What it looks like: nothing runs over the edge, everything can be read, and
// the page keeps to its rules. Leaves pictures where PICTURES says.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync, readdirSync, mkdirSync } from 'node:fs';
import path from 'node:path';
import { open, here, ENGINE, today, sees, slab, bay, inHand, unit, button, carry, decide, eventually } from './open.mjs';

const EXAMPLE = JSON.parse(readFileSync(path.join(here, 'fixtures/example.json'), 'utf8'));
const { PAGE, PICTURES } = process.env;
mkdirSync(PICTURES, { recursive: true });

// Every text in sight against what lies behind it, as the browser drew it.
const unreadable = (page, least = 5) => page.evaluate(least => {
  const ctx = Object.assign(document.createElement('canvas'), { width: 1, height: 1 }).getContext('2d', { willReadFrequently: true });
  const rgba = c => { ctx.clearRect(0, 0, 1, 1); ctx.fillStyle = c; ctx.fillRect(0, 0, 1, 1); const [r, g, b, a] = ctx.getImageData(0, 0, 1, 1).data; return [r, g, b, a / 255]; };
  const over = (a, b) => [0, 1, 2].map(i => a[i] * a[3] + b[i] * (1 - a[3]));
  const light = c => { const [r, g, b] = c.map(v => ((v /= 255) <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4)); return 0.2126 * r + 0.7152 * g + 0.0722 * b; };
  const ratio = (a, b) => { const [low, high] = [light(a), light(b)].sort((x, y) => x - y); return (high + 0.05) / (low + 0.05); };
  // What an element lies on: colours one over another, and both ends of a run of colours.
  const grounds = el => {
    const layers = [];
    for (let at = el; at; at = at.parentElement) {
      const { backgroundColor, backgroundImage } = getComputedStyle(at);
      const run = backgroundImage.startsWith('linear-gradient') && at.classList.contains('slab') ? backgroundImage.match(/(?:rgba?|color)\([^()]*\)/g) : null;
      layers.push(run ? run.map(rgba) : [rgba(backgroundColor)]);
      if (layers.at(-1).every(c => c[3] === 1)) break;
    }
    return layers.reverse().reduce((below, layer) => below.flatMap(b => layer.map(c => over(c, b))), [[255, 255, 255]]);
  };
  const faded = el => { for (; el; el = el.parentElement) if (+getComputedStyle(el).opacity < 1) return true; return false; };
  const bad = [], walk = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
  let texts = 0;
  while (walk.nextNode()) {
    const el = walk.currentNode.parentElement;
    if (!walk.currentNode.data.trim() || !el.checkVisibility() || el.closest('noscript, script, option, .unseen') || faded(el)) continue;
    texts++;
    const ink = rgba(getComputedStyle(el).color);
    const least = Math.min(...grounds(el).map(g => ratio(over(ink, g), g)));
    if (least < 4.5) bad.push(`${walk.currentNode.data.trim().slice(0, 30)}: ${least.toFixed(2)}`);
    if (parseFloat(getComputedStyle(el).fontSize) < 12) bad.push(`${walk.currentNode.data.trim().slice(0, 30)}: ${getComputedStyle(el).fontSize}`);
  }
  if (texts < least) bad.push(`only ${texts} texts were found`);
  return bad;
}, least);
const over = page => page.evaluate(() => document.documentElement.scrollWidth - innerWidth);
// Nothing that can be pressed is hard to hit with a finger, or lies on something else that can be.
const small = page => page.evaluate(() => [...document.querySelectorAll('main button, main a, .top a')].filter(el => el.checkVisibility()).map(el => [el.getAttribute('aria-label') ?? el.textContent, el.getBoundingClientRect()]).filter(([, r]) => r.height < 34 || r.width < 34).map(([n, r]) => `${n}: ${Math.round(r.width)} by ${Math.round(r.height)}`));

const share = async page => { await inHand(page, 'person.u2').click(); await button(bay(page, 'Inference'), /use it$/).click(); await sees(bay(page, 'Inference'), /Approve/); };
const people = async page => { await page.getByRole('link', { name: 'People' }).click(); await sees(page.locator('.directory'), /Ana Flores/); };
const SCENES = {
  machines: async page => { await sees(bay(page, 'Inference'), /Build team/); await page.locator('.rail [data-from]').first().waitFor(); },
  waiting: share,
  people,
  today: async page => { await sees(slab(page), /Pause/); await sees(page.locator('.notes'), /yet/); },
};
for (const dark of [false, true]) for (const width of [400, 720, 1200]) {
  test(`${dark ? 'dark' : 'light'} at ${width}: nothing over the edge, everything readable, with colours and without`, async t => {
    for (const [scene, go] of Object.entries(SCENES)) {
      for (const brand of [EXAMPLE, null]) {
        const page = await open(t, { fn: (door, [brand, scene]) => { if (brand) door.brand = brand; if (scene === 'today') door.speaks = 'today'; }, with: [brand, scene] }, { width, height: width === 400 ? 820 : 860, dark });
        await go(page);
        await page.waitForTimeout(350); // what moves has come to rest
        assert.equal(await over(page), 0, `${scene} runs over the edge`);
        assert.deepEqual(await unreadable(page), [], scene);
        assert.deepEqual(await small(page), [], scene);
        if (brand && ENGINE === 'chromium') await page.screenshot({ path: path.join(PICTURES, `${scene}-${width}-${dark ? 'dark' : 'light'}.png`), fullPage: scene === 'today' });
        await page.context().close();
      }
    }
  });
}

test('the other states can be read too', async t => {
  for (const dark of [false, true]) for (const [name, go] of Object.entries({
    dragging: async page => { await sees(bay(page, 'Inference'), /Build team/); await carry(page, inHand(page, 'person.u2'), bay(page, 'Inference')); },
    adding: async page => { await page.locator('.add').click(); await button(slab(page), 'Next').click(); await sees(slab(page), /Waiting/); },
    declined: async page => { await share(page); await decide(page, 'declined'); await sees(bay(page, 'Inference'), /declined/); },
    removing: async page => { await button(slab(page), 'More for this machine').click(); await page.getByRole('menuitem').click(); await sees(slab(page), /from the fleet/); },
    model: async page => { await unit(page, 'm2').click(); await page.locator('button.socket').first().click(); await sees(page.getByRole('menu'), /gemma4/); },
    offline: async page => { await unit(page, 'm4').click(); await sees(slab(page), /Offline/); },
    invite: async page => { await people(page); await button(page.locator('.directory'), 'Invite').click(); await page.getByLabel('Email address').fill('kim@example.test'); },
    role: async page => { await people(page); await page.getByRole('button', { name: /^Role of Leo/ }).click(); await page.getByRole('menuitemradio', { name: /Developer/ }).click(); await sees(page.locator('.pending'), /Approve/); },
  })) {
    const page = await open(t, { fn: (door, brand) => { door.brand = brand; }, with: EXAMPLE }, { dark });
    await go(page);
    await page.waitForTimeout(350);
    assert.equal(await over(page), 0, name);
    assert.deepEqual(await unreadable(page), [], `${name}, ${dark ? 'dark' : 'light'}`);
    if (ENGINE === 'chromium') await page.screenshot({ path: path.join(PICTURES, `${name}-1200-${dark ? 'dark' : 'light'}.png`) });
    await page.context().close();
  }
});

test('a large company, and what waits elsewhere, look finished on every screen', async t => {
  const nodes = door => { const names = ['Studio Mac', 'Reception', 'Render node', 'MacBook Pro', 'Workshop', 'Lab bench']; door.machines = Array.from({ length: 40 }, (_, i) => ({ ...door.machines[i % 4], id: `m${i + 1}`, owner: i % 5 === 3 ? 'u2' : 'u1', name: `${names[i % 6]} ${i + 1}`, shares: i ? {} : { inference: [{ kind: 'group', id: 'g2' }] } })); };
  for (const [width, dark] of [[1200, false], [720, true], [400, false]]) {
    const page = await open(t, { fn: (door, [brand, nodes]) => { door.brand = brand; door.fill(true); door.brand = brand; eval(`(${nodes})`)(door); }, with: [EXAMPLE, String(nodes)] }, { width, height: width === 400 ? 820 : 860, dark });
    await sees(bay(page, 'Inference'), /Build team/);
    await share(page);
    await page.locator('.units [data-machine]').nth(1).click();
    await sees(page.locator('.units'), /Waits for you/);
    for (const scene of ['many', 'many-people']) {
      if (scene === 'many-people') { await page.getByRole('link', { name: /^People/ }).click(); await sees(page.locator('.directory'), /Ana Flores/); }
      await page.waitForTimeout(350);
      assert.equal(await over(page), 0, `${scene} at ${width}`);
      assert.deepEqual(await unreadable(page), [], `${scene} at ${width}`);
      if (ENGINE === 'chromium') await page.screenshot({ path: path.join(PICTURES, `${scene}-${width}-${dark ? 'dark' : 'light'}.png`) });
    }
    await page.context().close();
  }
});

test('a connection that ended, and an empty company, look finished', async t => {
  const page = await open(t, { fn: (door, brand) => { door.brand = brand; }, with: EXAMPLE });
  await sees(slab(page), /Ready/);
  await page.evaluate(() => { door.assistant = { code: 'needs_reauth' }; door.poll(1); });
  await sees(page.locator('.notice'), /ended/);
  assert.deepEqual(await unreadable(page), []);
  if (ENGINE === 'chromium') await page.screenshot({ path: path.join(PICTURES, 'ended-1200-light.png') });
  const one = await open(t, { fn: (door, brand) => { door.brand = brand; door.speaks = 'today'; door.machines.length = 1; }, with: EXAMPLE });
  await sees(slab(one), /Stop assigning/);
  assert.deepEqual(await unreadable(one), []);
  if (ENGINE === 'chromium') await one.screenshot({ path: path.join(PICTURES, 'today-one-1200-light.png') });
  // One machine that needs a model, and none, as they are with today's connector.
  for (const [width, dark] of [[1200, false], [400, true]]) for (const scene of ['needs-model', 'none', 'unread']) {
    const page = await open(t, { fn: (door, [brand, scene]) => {
      door.brand = brand; door.speaks = 'today'; door.machines = scene === 'none' ? [] : [door.machines[scene === 'unread' ? 0 : 1]];
      if (scene === 'unread') { const { use } = window.claude; window.claude = Object.freeze({ use: async name => { const mcp = await use(name); return { ...mcp, callTool: (s, tool, input, how) => (tool === 'describe_app' && input.record ? Promise.reject(Object.assign(new Error('no'), { code: 'server_unavailable' })) : mcp.callTool(s, tool, input, how)) }; } }); }
    }, with: [EXAMPLE, scene] }, { width, height: width === 400 ? 820 : 860, dark });
    await sees(page.locator('main'), { 'needs-model': /Models cannot be chosen.*Pause/, none: /cannot be added/, unread: /could not be read/ }[scene]);
    await page.waitForTimeout(350);
    assert.equal(await over(page), 0, `${scene} at ${width}`);
    assert.deepEqual(await unreadable(page, scene === 'none' ? 4 : 5), [], `${scene} at ${width}`);
    if (ENGINE === 'chromium') await page.screenshot({ path: path.join(PICTURES, `today-${scene}-${width}-${dark ? 'dark' : 'light'}.png`) });
  }
});

test('rests its motion where the viewer asked for that', async t => {
  const page = await open(t);
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await share(page);
  assert.equal(await page.locator('[data-state=waiting] > .sign').evaluate(el => getComputedStyle(el, '::after').animationName), 'none');
});

test('the source keeps to its rules', () => {
  const files = ['index.html', 'instance.js', 'fields.js', 'fleet.js', 'people-view.js', ...readdirSync(path.join(PAGE, 'kit')).map(f => `kit/${f}`)];
  for (const file of files) {
    const text = readFileSync(path.join(PAGE, file), 'utf8');
    assert.doesNotMatch(text, /innerHTML|outerHTML|insertAdjacentHTML|document\.write|DOMParser|\beval\(|new Function|window\.open|localStorage|\bfetch\(|XMLHttpRequest|sendBeacon/, file);
    assert.doesNotMatch(text.replace(/http:\/\/www\.w3\.org\/2000\/svg/, ''), /https?:\/\/[a-z]/, `${file} names an address`);
    assert.doesNotMatch(text, /\p{Extended_Pictographic}/u, file);
  }
  assert.match(readFileSync(path.join(PAGE, 'instance.js'), 'utf8'), /^export const CONNECTOR = 'MemQL - Example LLC';$/m);
  assert.doesNotMatch(readFileSync(path.join(PAGE, 'kit/kit.css'), 'utf8') + readFileSync(path.join(PAGE, 'index.html'), 'utf8'), /@import|url\(/);
});

test('gives a finger enough room on a phone', async t => {
  const least = page => page.evaluate(() => [...document.querySelectorAll('button, a')].filter(el => el.checkVisibility()).map(el => [el.getAttribute('aria-label') ?? el.textContent, el.getBoundingClientRect()]).filter(([, r]) => r.height < 43.5 || r.width < 43.5).map(([n, r]) => `${n}: ${Math.round(r.width)} by ${Math.round(r.height)}`));
  for (const [scene, go] of Object.entries(SCENES)) {
    const page = await open(t, { fn: (door, today) => { if (today) door.speaks = 'today'; }, with: scene === 'today' }, { width: 400, height: 820, touch: true });
    await go(page);
    await page.waitForTimeout(350);
    assert.deepEqual(await least(page), [], scene);
  }
});

test('begins no line of facts with a point, and lets nothing run under a button', async t => {
  const page = await open(t, door => { door.machines[0].system = 'macOS 26.1 with a long name'; door.machines[0].chip = 'Apple M4 Max with 40 cores'; }, { width: 400, height: 820 });
  await sees(slab(page), /Yours/);
  // The points of a line's first fact lie outside of what is shown.
  const wrong = await page.locator('.facts').first().evaluate(ul => {
    const edge = ul.getBoundingClientRect(), clip = parseFloat(getComputedStyle(ul).clipPath.match(/([\d.]+)px\)$/)?.[1] ?? 0);
    const lines = new Map();
    for (const li of ul.children) { const r = li.getBoundingClientRect(); if (!lines.has(Math.round(r.top))) lines.set(Math.round(r.top), [r.left, parseFloat(getComputedStyle(li).paddingInlineStart)]); }
    return { lines: lines.size, bad: [...lines.values()].filter(([left, pad]) => Math.abs(left + pad - (edge.left + clip)) > 1) };
  });
  assert.ok(wrong.lines > 1, 'it wraps');
  assert.deepEqual(wrong.bad, []);
  const wide = await open(t, door => { door.groups[2].name = 'A group with a name that is much too long for its tile, really'; }, { at: '#people' });
  await people(wide);
  const [n, more] = await wide.locator('.bay.group').nth(2).evaluate(el => [el.querySelector('header .quiet'), el.querySelector('header .icon-button')].map(x => { const r = document.createRange(); r.selectNodeContents(x); const b = x.matches('button') ? x.getBoundingClientRect() : r.getBoundingClientRect(); return [b.left, b.right]; }));
  assert.ok(n[1] <= more[0] + 1, `${n} runs into ${more}`);
});

test('lines up the machines of today’s connector', async t => {
  const page = await open(t, today);
  await sees(slab(page), /Pause/);
  const tops = await page.locator('.display').evaluateAll(all => all.map(el => { const r = el.getBoundingClientRect(); return [Math.round(r.top), Math.round(r.bottom)]; }));
  assert.deepEqual(tops[0], tops[1]);
  assert.deepEqual(tops[1], tops[2], 'also the one that says nothing of when it was seen');
});
