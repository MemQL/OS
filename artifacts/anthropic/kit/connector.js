// The page's one way out: the viewer's own connector, through the assistant. Every
// call runs with the viewer's rights. What the connector does not offer this
// viewer, a page does not show.
import { ASSISTANT } from '../instance.js';

const MOST_A_MINUTE = 90;     // the connector takes 240 of one person, over all their pages
const KEEP_DESCRIPTION = 300e3;

// Why a call did not bring what was asked. from says who turned it down:
// 'assistant', which did not make the call, 'app', which refused it, or 'fault',
// which is a failure on the connector's side.
export class Turned extends Error {
  constructor(from, code, says, more) { super(`${from}: ${code}`); Object.assign(this, { from, code, says: says ?? '' }, more); }
  // Whether the change may have been made all the same. Of the assistant's own codes
  // that is so for each one that does not say that the call was never made,
  // also for one that this page has never heard of.
  get unsure() { return this.from === 'fault' || (this.from === 'assistant' && !NEVER_MADE.has(this.code)); }
  // Whether the connection itself is gone, and not only this call.
  get ended() { return this.from === 'assistant' && ENDED.has(this.code); }
}
const ENDED = new Set(['server_not_connected', 'server_not_found', 'needs_reauth', 'selection_required', 'blocked_by_policy', 'not_in_manifest', 'not_granted', 'capability_disabled', 'capability_removed', 'held_export', 'user_changed']);
const NEVER_MADE = new Set([...ENDED, 'consent_required', 'approval_required', 'bad_request', 'transform_error', 'self_only', 'rate_limited']);

// What a refusal means for the person who reads it. The connector speaks to an
// assistant, so its own sentences are said in other words here. A sentence that
// is none of them was written for this very case, and is shown as it is.
// Of each code: what the connector sends, and what this page says instead.
const STANDARD = {
  not_offered: ['This is not open to assistants.', 'Your company does not let a page do this.'],
  not_allowed: ['Your role or this record does not allow this.', 'You may not do this, or not any longer.'],
  invalid_input: ['Some of what was sent is missing or wrong.', 'This was not accepted.'],
  stale_offer: ['This changed since it was last described.', 'What can be done here has changed.'],
  needs_confirmation: ['This needs you, signed in.', 'This cannot be done on this page.'],
  try_again: ['This cannot be done just now. Try again shortly.', 'It cannot be done just now. Try again in a moment.'],
};
const INPUTS = { name: 'the name', email: 'the email address', role: 'the role', group: 'the group', person: 'the person', who: 'whom it is for', kind: 'whom it is for', capability: 'what is shared', size: 'the size of work', model: 'the model' };
export function because({ from, code, says, inputs = [] }) {
  if (from === 'assistant') return 'No answer came back.';
  const [theirs, ours] = STANDARD[code] ?? [];
  if (says && says !== theirs) return says;
  const some = [...new Set(inputs.map(i => INPUTS[i] ?? i))];
  return code === 'invalid_input' && some.length ? `This was not accepted: ${some.join(', ')}.` : ours ?? 'No answer came back.';
}

const turned = e => {
  if (e instanceof Turned) return e;
  if (e?.code === 'tool_error') {
    try {
      const { refused, error } = JSON.parse(e.result.content[0].text);
      if (refused) return new Turned('app', refused.code, refused.message, { inputs: refused.inputs ?? [], wait: refused.retryAfterSeconds });
      if (error) return new Turned('fault', 'error', `${error.message} ${error.error_id}.`);
    } catch { /* not in the connector's words */ }
  }
  return new Turned('assistant', e?.code ?? 'upstream_error', e?.message);
};

// What a viewer can do when the assistant does not let the page through: a title, a
// text, a button that asks them again, and whether the page looks by itself
// for the connector to come back. The connector is called by the name that it
// has in the assistant, because that is where it has to be found.
const inSettings = `in ${ASSISTANT}’s settings, under Connectors. This page then goes on by itself.`;
export function denial(code, server, says) {
  const elsewhere = { title: `Open this page in ${ASSISTANT}`, text: `It works through your own connector “${server}”, which this view cannot reach.` };
  const no = { title: 'This page is not allowed to use your connector', text: `Its access to “${server}” was declined or switched off.`, button: 'Ask again' };
  const looks = { looks: true, button: 'Try again' };
  const apart = { title: 'Not connected', text: `Add or connect “${server}” ${inSettings} If you have never had access, ask your administrator.`, ...looks };
  return {
    server_not_connected: apart,
    server_not_found: apart,
    needs_reauth: { title: 'The connection has ended', text: `Connect “${server}” again ${inSettings} If that does not let you in, ask your administrator.`, ...looks },
    selection_required: { title: 'Which connector?', text: `You have more than one that is named “${server}”. Choose one when ${ASSISTANT} asks, or keep only one ${inSettings}`, ...looks },
    blocked_by_policy: { title: 'Your connector is not available to this page', text: `${ASSISTANT} does not let the page use it. One of its tools may be switched off for “${server}”.`, ...looks },
    approval_required: { title: 'Reading needs your approval', text: `${ASSISTANT} asks you when you press the button.`, button: 'Go on' },
    not_in_manifest: no,
    consent_required: no,
    not_granted: elsewhere,
    capability_disabled: elsewhere,
    capability_removed: elsewhere,
    held_export: { ...elsewhere, ...(says && { text: says }) },
    user_changed: { title: '', text: '' },
  }[code];
}

// What whoever does not have the app of a page reads in place of it: which app it is, and
// whom to ask for it. e is why a reading did not come, and where that is something else,
// this is null. called is the name that the instance has for the app. A page brings it
// along, because the connector describes an app only to whoever has it. No task says who
// can give an app to somebody, so nobody is named here.
export const withoutApp = ({ from, code }, called) => (from === 'app' && (code === 'not_allowed' || code === 'not_offered')
  ? { title: `${called} is not open to you`, text: `This page works with the app ${called}. Ask your administrator for it. This page then goes on by itself.` } : null);

export function connector(server) {
  let mcp = null;
  const made = []; // when the last calls were made
  const described = new Map();

  const value = result => {
    const value = result?.payload?.value;
    if (!value) throw new Turned('assistant', 'upstream_error');
    return value;
  };

  // A page with a mistake in it does not use up what the viewer may ask for.
  async function room() {
    for (;;) {
      const now = Date.now();
      while (made[0] < now - 60e3) made.shift();
      if (made.length < MOST_A_MINUTE) return made.push(now);
      await new Promise(go => setTimeout(go, made[0] + 60e3 - now));
    }
  }

  async function ask(tool, input, options) {
    await room();
    try { return value(await mcp.callTool(server, tool, input, options)); } catch (e) { throw turned(e); }
  }

  // An app as the viewer has it, or null when they do not have it or it is not
  // open to assistants. With a record: what they may do with that one now.
  // stamp is whatever tells one state of the record from another.
  function describe(app, record, recordType, stamp = '') {
    const key = JSON.stringify([app, record ?? '', recordType ?? '']);
    const had = described.get(key);
    if (had && had.stamp === stamp && Date.now() - had.at < KEEP_DESCRIPTION) return had.answer;
    const answer = ask('describe_app', { app, ...(record && { record }), ...(record && recordType && { recordType }) }, { cache: false }).then(d => ({
      reads: new Map((d.reads ?? []).map(t => [t.task, t])),
      actions: new Map((d.actions ?? []).map(t => [t.task, t])),
      notOffered: d.notOffered ?? [],
    }), e => {
      if (e.from === 'app' && (e.code === 'not_allowed' || e.code === 'not_offered')) return null;
      if (described.get(key)?.answer === answer) described.delete(key);
      throw e;
    });
    described.set(key, { stamp, at: Date.now(), answer });
    return answer;
  }

  return {
    server, ask, describe,
    // Whether describe has the answer already, and asks nobody.
    knows(app, record, recordType, stamp = '') {
      const had = described.get(JSON.stringify([app, record ?? '', recordType ?? '']));
      return !!had && had.stamp === stamp && Date.now() - had.at < KEEP_DESCRIPTION;
    },
    async open() { mcp ??= await window.claude?.use('mcp') ?? null; return !!mcp; },
    // Forgets what was offered, for one record or for all.
    forget(app, record) {
      for (const key of described.keys()) {
        const [a, r] = JSON.parse(key);
        if (!app || (a === app && (!record || r === record))) described.delete(key);
      }
    },
    watch(input, got, every) {
      return mcp.watchTool(server, 'read_data', input, event => {
        try {
          if (event.type === 'error') throw event.error;
          got(value(event.result));
        } catch (e) { got(null, turned(e)); }
      }, { refetchInterval: every * 1000, cache: { staleTime: 5000 } });
    },
    // Whether the connector is there again: 'yes', 'no' or 'perhaps', since
    // the assistant cannot always say how it stands. Looking asks the viewer nothing.
    async there() {
      const { servers } = await mcp.listTools(server).catch(() => ({ servers: [] }));
      const at = servers.find(s => s.server === server && s.tools.length > 0)?.authStatus;
      return !at || at === 'needs_reauth' ? 'no' : at === 'connected' ? 'yes' : 'perhaps';
    },
  };
}
