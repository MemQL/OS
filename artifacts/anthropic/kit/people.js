// People and groups as things one can pick up: a round sign for a person, a
// square one for a group, the name beside it. The same piece stands in the list
// one takes from and in the place one puts into.
import { h, icon, iconButton } from './ui.js';

const initials = text => {
  const words = [...String(text).normalize('NFC').matchAll(/[\p{L}\p{N}][\p{L}\p{N}\p{M}]*/gu)].map(m => m[0]);
  return (words.length > 1 ? [words[0], words.at(-1)] : words).map(w => [...w][0]).join('').toUpperCase();
};

export const sign = item => h('span', { class: 'sign', 'data-kind': item.kind, 'aria-hidden': 'true' },
  item.kind === 'person' && !item.gone && initials(item.name) ? initials(item.name) : icon(item.kind === 'person' ? 'person' : 'group'));

// Somebody in a place. remove: { label, run }, when they can be taken out; more
// is what belongs below the name, such as what they wait for.
export function token(item, { state, note, remove, more } = {}) {
  return h('li', { key: `${item.kind}.${item.id}`, class: 'token', 'data-item': `${item.kind}.${item.id}`, 'data-state': state },
    sign(item),
    h('span', { class: 'token-text' }, h('bdi', { class: 'name', title: item.name }, item.name), note && h('small', {}, note)),
    remove && iconButton('close', remove.label, { onclick: remove.run, disabled: state === 'leaving' }),
    more);
}

export const plain = text => String(text ?? '').normalize('NFD').replace(/\p{M}/gu, '').toLowerCase();
export const MANY = 12; // from here on, names are looked for and not read through
const MOST = 60;        // and no more of them are drawn at once

// The list people and groups are taken from.
export function roster({ items, hand, wanted, onWanted, has, place, empty }) {
  const found = wanted ? items.filter(i => plain(`${i.name} ${i.detail ?? ''}`).includes(plain(wanted.trim()))) : items;
  const part = (title, kind) => {
    const some = found.filter(i => i.kind === kind);
    return some.length > 0 && h('section', { key: kind, class: 'roster-part' },
      h('h3', {}, title),
      h('ul', {}, some.slice(0, MOST).map(item => {
        const at = place?.(item);
        const inHand = hand.item?.kind === item.kind && hand.item.id === item.id;
        return h('li', { key: `${item.kind}.${item.id}` },
          h('button', {
            type: 'button', class: 'token', title: item.name, 'aria-pressed': inHand, 'data-from': `${item.kind}.${item.id}`, 'data-held': inHand,
            ...at?.props, about: { source: { kind: item.kind, id: item.id, name: item.name }, ...at?.props.about },
            'data-here': at?.open || null,
          }, sign(item), h('span', { class: 'token-text' }, h('bdi', { class: 'name' }, item.name), item.detail && h('small', { dir: 'auto' }, item.detail)),
          has?.(item) && h('span', { class: 'has', title: has(item) }, icon('ready'), h('span', { class: 'unseen' }, has(item)))));
      })),
      some.length > MOST && h('p', { class: 'quiet rest' }, `And ${some.length - MOST} more. Find them by name.`));
  };
  return [
    items.length > MANY && h('label', { key: 'find', class: 'find' }, icon('search'), h('span', { class: 'unseen' }, 'Find a person or group'),
      h('input', { type: 'search', id: 'find', placeholder: 'Find', autocomplete: 'off', oninput: e => onWanted(e.target.value) })),
    part('Groups', 'group'), part('People', 'person'),
    !found.length && h('p', { key: 'none', class: 'quiet' }, wanted ? 'Nobody by that name.' : empty),
  ];
}
