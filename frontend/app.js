import { icons, logo } from './icons.js';
import { dict } from './text.js';
import { units } from './units.js';

// ---------- talking to the program ----------
const wails = !!window.go;
async function call(name, ...args) {
  if (wails) return window.go.main.App[name](...args);
  const r = await fetch('/call/' + name, { method: 'POST', body: JSON.stringify(args) });
  if (!r.ok) throw await r.text();
  const j = await r.json();
  if (j.error) throw j.error;
  return j.value;
}
const listeners = {};
const on = (n, f) => { listeners[n] = f; if (wails) window.runtime.EventsOn(n, f); };
if (!wails) setInterval(async () => { for (const e of (await (await fetch('/events')).json()) || []) listeners[e.name]?.(e.data); }, 200);

// ---------- small helpers ----------
// Text always goes in as text, never as HTML: names come from files and from the internet.
function h(tag, props, ...kids) {
  const [name, ...cls] = tag.split('.');
  const el = document.createElement(name || 'div');
  if (cls.length) el.className = cls.join(' ');
  for (const [k, v] of Object.entries(props || {})) {
    if (v == null || v === false) continue;
    if (k.startsWith('on')) el.addEventListener(k.slice(2), v);
    else if (k === 'style') el.style.cssText = v;
    else if (k in el && k !== 'list' && typeof v !== 'string') el[k] = v;
    else el.setAttribute(k, v === true ? '' : v);
  }
  el.append(...kids.flat(9).filter((k) => k != null && k !== false && k !== ''));
  return el;
}
function icon(name) {
  const s = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
  s.setAttribute('viewBox', '0 0 24 24');
  s.setAttribute('class', 'i');
  s.setAttribute('aria-hidden', 'true');
  s.innerHTML = icons[name]; // our own file
  return s;
}
function brand() {
  const el = h('.logo', { role: 'img', 'aria-label': 'Modhangar' });
  for (const [c, [box, body]] of Object.entries(logo)) el.insertAdjacentHTML('beforeend', `<svg class="${c}" viewBox="${box}" aria-hidden="true">${body}</svg>`);
  return el;
}
let lang = 'es';
const t = (k, v) => (dict[lang][k] ?? k).replace(/\{(\w+)\}/g, (_, x) => v?.[x] ?? '');
const n2 = (n) => n.toLocaleString(lang);
const files = (n) => t(n === 1 ? 'file1' : 'files', { n: n2(n) });
const modsN = (n) => t(n === 1 ? 'mod1' : 'modsN', { n: n2(n) });
const size = (b) => (b >= 1e9 ? (b / 1e9).toLocaleString(lang, { maximumFractionDigits: 1 }) + ' GB' : b >= 1e6 ? Math.round(b / 1e6).toLocaleString(lang) + ' MB' : Math.max(1, Math.round(b / 1e3)).toLocaleString(lang) + ' KB');
const plain = (s) => s.toLowerCase().normalize('NFD').replace(/[\u0300-\u036f]/g, '');
const btn = (cls, ic, label, onclick, more) => h('button.btn' + (cls ? '.' + cls : ''), { type: 'button', onclick, ...more }, ic && icon(ic), label);

function photo(page, big) {
  if (!page?.image) return icon('plane');
  const img = h('img', { alt: '', loading: big ? 'eager' : 'lazy', decoding: 'async' });
  const small = page.image.replace(/\.(jpe?g|png|webp)$/i, '-p.jpg');
  let tried = false;
  img.addEventListener('error', () => { if (tried) img.replaceWith(icon('plane')); else { tried = true; img.src = page.image; } });
  img.src = small;
  return img;
}

// ---------- state ----------
let S, cat = [], view = 'mods', sel = null, waiting = [], working = 0;
const f = { q: '', show: 'all', sq: '', sshow: 'all', unit: '', pack: '', many: 200, log: '' };
let L = null; // the logs of DCS: { list, report }, asked for only in «Fallos»
let K = null; // the skins, asked for only while their tab is open
const $ = (s) => document.querySelector(s);
const byName = (n) => S.mods.find((m) => m.name === n);
// A mod and its patch share a page: the patch goes by its own name.
const twin = (m) => /(^|[^a-z])(changes|patch|hotfix|fix)([^a-z]|$)/i.test(m.name) && S.mods.some((o) => o.name !== m.name && o.page && o.page.id === m.page?.id);
const title = (m) => (!m.family && !twin(m) && m.page?.name) || m.name.replace(/\.(zip|7z|rar)$/i, '');
const onCount = () => S.mods.filter((m) => m.on).length;

let last = '';
async function load() {
  const next = await call('State');
  const skins = view === 'skins' && next.config.ready ? await call('Skins') : K;
  let logs = L;
  if (view === 'trouble' && next.config.ready && !next.hunt) {
    const list = await call('Sessions');
    if (!list.some((x) => x.id === f.log)) f.log = '';
    logs = { list, report: await call('Diagnose', f.log) };
  }
  const same = last === (last = JSON.stringify([next, skins, logs]));
  if (same) return;
  S = next;
  K = skins;
  L = logs;
  S.mods.sort((a, b) => title(a).localeCompare(title(b), lang));
  if (sel && !byName(sel)) sel = null;
  paint();
}

function errText(e) {
  const [code, ...rest] = String(e?.message ?? e).split('|');
  const k = 'e_' + code;
  if (code === 'no-room') return t(k, { x: rest[0], need: size(+rest[1]), free: size(+rest[2]), more: size(rest[1] - rest[2]) });
  return dict[lang][k] ? t(k, { x: rest.join('|') }) : t('somethingWrong', { x: String(e?.message ?? e) });
}

// Every job goes through here: one at a time, with its bar, and its error in plain words.
// While the queue works, the rest wait for their turn. With onErr, the error goes there and not to a dialog.
async function job(fn, done, onErr) {
  if (working && !Q.running) return;
  while (working) await sleep(80);
  working++;
  busy({ step: 'wait' }, 250);
  try {
    const r = await withRoom(fn, onErr);
    busy(null);
    await load();
    if (done) toast(typeof done === 'function' ? done(r) : done);
    return r ?? true;
  } catch (e) {
    busy(null);
    await load().catch(() => {});
    const code = String(e?.message ?? e).split('|')[0];
    if (onErr) onErr(e);
    else if (code !== 'cancelled') await tell(errText(e), code === 'cant-write' && [t('admin'), () => call('RestartAsAdmin').catch(() => {})]);
  } finally {
    working--;
    busy(null);
  }
}
// Without room, the player can free some and go on from there. In the queue nobody is waiting: it has its own button.
async function withRoom(fn, quiet) {
  for (;;) {
    try { return await fn(); } catch (e) {
      const code = String(e?.message ?? e).split('|')[0];
      if (quiet || (code !== 'no-room' && code !== 'disk-full')) throw e;
      busy(null);
      let r;
      while ((r = await dialog(t('noRoom'), h('p.selectable', null, errText(e)), [[t('cancel'), null], [t('sp_see'), 'see'], [t('retry'), 'go', 'main']])) === 'see') {
        working--; // what it cleans is a job too
        try { await space(); await sleep(50); while (working) await sleep(80); } finally { working++; }
      }
      if (!r) throw Error('cancelled');
      busy({ step: 'wait' }, 250);
    }
  }
}
let busyTimer;
function busy(p, wait) {
  clearTimeout(busyTimer);
  const el = $('#busy');
  if (!p) { el.hidden = true; return; }
  const show = () => {
    const m = byName?.(p.mod);
    const name = p.step === 'wait' ? '' : m ? title(m) : p.mod;
    el.className = p.done > 0 ? '' : 'open';
    el.replaceChildren(h('.l', null, h('span', null, t('b_' + p.step, { n: name })),
      p.step === 'download' ? h('button.link', { type: 'button', onclick: () => call('CancelDownload') }, t('cancel')) : p.done > 0 && h('span.num.small', null, Math.floor(p.done * 100) + ' %')),
      h('.track', null, h('i', { style: p.done > 0 ? `transform:scaleX(${p.done})` : '' })));
    el.hidden = false;
  };
  if (wait) busyTimer = setTimeout(show, wait); else show();
}
on('progress', (p) => { if (working) busy(p); });

function toast(text) {
  const el = h('.toast', null, icon('check'), text);
  $('#toasts').append(el);
  setTimeout(() => el.remove(), 4000);
}

// ---------- dialogs ----------
function dialog(head, body, buttons) {
  return new Promise((ok) => {
    const d = h('dialog', { 'aria-labelledby': 'dt' });
    const end = (v) => { ok(v); d.close(); d.remove(); };
    d.append(h('.dh', null, h('h2', { id: 'dt' }, head)), h('.db', null, typeof body === 'function' ? body(end, d) : body));
    d.append(h('.df', null, buttons.map(([label, value, cls]) => btn(cls || '', null, label, () => { const v = typeof value === 'function' ? value() : value; if (v !== undefined) end(v); }))));
    d.addEventListener('cancel', (e) => { e.preventDefault(); end(null); });
    document.body.append(d);
    d.showModal();
  });
}
async function tell(text, extra) {
  const d = h('dialog', { 'aria-label': 'Modhangar Manager' });
  await new Promise((ok) => {
    const end = () => { d.remove(); ok(); };
    d.append(h('.db', { style: 'padding-top:24px' }, h('p.selectable', null, text)), h('.df', null,
      extra && btn('', null, extra[0], () => { end(); extra[1](); }), btn('main', null, t('ok'), end)));
    d.addEventListener('cancel', end);
    document.body.append(d);
    d.showModal();
    d.querySelector('.main').focus();
  });
}

// ---------- actions ----------
async function toggle(m) {
  if (m.on) return job(() => call('Disable', m.name));
  const p = await call('Plan', m.name).catch(() => null);
  const warn = [];
  if (p?.elsewhere) warn.push(t('pl_else'));
  for (const c of p?.clashes || []) warn.push(t('pl_clash', { f: files(c.files), n: title(byName(c.mod) || { name: c.mod }), me: title(m) }));
  for (const c of p?.setups || []) warn.push(t('su_clash', { f: files(c.files), n: c.mod }));
  if (p?.exportLua) warn.push(t('pl_export'));
  if (S.online.length && m.online) warn.push(t('on_warn'));
  if (warn.length) {
    const yes = await dialog(t('pl_title', { n: title(m) }), warn.map((w) => h('.box', null, h('.hd', null, icon('triangle-alert'), h('span', null, w)))), [[t('cancel'), null], [t('pl_do'), true, 'main']]);
    if (!yes) { paint(); return; }
  }
  return job(() => call('Enable', m.name));
}

// ---------- online mode and groups ----------
const nameOf = (n) => title(byName(n) || { name: n });
const names = (l) => l.map(nameOf).join(', ');
const risky = () => S.mods.filter((m) => m.on && m.online);
const stuckOn = (m) => m.gone || S.setups.some((s) => s.name === m.name && s.part);
// What this app can't take out: put by an installer without a switch, or by another manager.
const cannot = () => [...S.setups.filter((s) => s.main && (!s.switch || s.part)).map((s) => s.name), ...S.mods.filter((m) => m.online && ((m.on && m.gone) || (!m.on && m.elsewhere))).map(title)];

async function online() {
  const on = S.online.length > 0, can = risky().filter((m) => !stuckOn(m)), no = cannot();
  const back = () => job(() => call('OnlineOff'), (miss) => (miss.length ? t('on_miss', { x: names(miss) }) : t('on_back')));
  const off = () => job(() => call('OnlineOn', can.map((m) => m.name)), t('on_done'));
  const list = (head, l) => l.length > 0 && h('.field', null, h('span.lbl', null, head), h('.namelist', null, l.map((m) => h('div', null, m))));
  const warn = no.length > 0 && h('.box', null, h('.hd', null, icon('triangle-alert'), h('span', null, t('on_cannot', { x: no.join(', ') }))));
  if (on) {
    const r = await dialog(t('on_title'), [list(t('on_off'), S.online.filter((n) => !byName(n)?.on).map(nameOf)), can.length > 0 && list(t('on_since'), can.map(title)), warn],
      [[t('on_forget'), 'forget', 'quiet'], can.length > 0 && [t('on_more'), 'more'], [t('close'), null], [t('on_restore'), 'back', 'main']].filter(Boolean));
    if (r === 'back') return back();
    if (r === 'more') return off();
    if (r === 'forget' && (await dialog(t('on_forget'), h('p', null, t('on_forgetText')), [[t('cancel'), null], [t('on_forget'), true, 'main']]))) job(() => call('ForgetOnline'));
    return;
  }
  if (S.paused.length) return tell(t('e_paused-first'));
  if (!can.length) return tell([t(no.length ? 'on_nothingBut' : 'on_nothing'), no.length && t('on_cannot', { x: no.join(', ') }), t('on_each')].filter(Boolean).join(' '));
  const yes = await dialog(t('on_title'), [h('p', null, t('on_text')),
    list(t('on_fails'), can.filter((m) => m.online === 'fails').map(title)), list(t('on_maybe'), can.filter((m) => m.online !== 'fails').map(title)), warn,
    h('p.small', null, t('on_each'))], [[t('cancel'), null], [t('on_do', { n: modsN(can.length) }), true, 'main']]);
  if (yes) return off();
}

const inGroup = (g) => g.mods.map(byName).filter((m) => m && !m.archive);
async function setGroup(g) {
  const all = inGroup(g), off = all.filter((m) => !m.on), on = off.length > 0;
  if (!all.length) return editGroup(g);
  if (on) {
    const warn = new Set(), mine = new Set(all.map((m) => m.name));
    for (const m of off) {
      const p = await call('Plan', m.name).catch(() => null);
      for (const c of p?.clashes || []) if (!mine.has(c.mod)) warn.add(t('pl_clash', { f: files(c.files), n: nameOf(c.mod), me: title(m) }));
      for (const c of p?.setups || []) warn.add(t('su_clash', { f: files(c.files), n: c.mod }));
      if (p?.exportLua) warn.add(title(m) + ': ' + t('pl_export'));
    }
    if (S.online.length && off.some((m) => m.online)) warn.add(t('on_warn'));
    if (warn.size && !(await dialog(t('pl_title', { n: g.name }), [...warn].map((w) => h('.box', null, h('.hd', null, icon('triangle-alert'), h('span', null, w)))), [[t('cancel'), null], [t('pl_do'), true, 'main']]))) return paint();
  }
  const left = await job(() => call('SetGroup', g.name, on));
  const lost = Array.isArray(left) ? left.filter(byName) : [];
  if (lost.length) tell(t('gr_left', { x: names(lost) }));
}
async function editGroup(g) {
  const name = h('input', { type: 'text', id: 'gr', value: g?.name || '', maxlength: '40', placeholder: t('gr_ph') });
  const picked = new Set(g?.mods || []);
  const list = S.mods.filter((m) => !m.archive && !m.gone);
  const r = await dialog(g ? t('gr_edit', { n: g.name }) : t('gr_new'), [h('p.dim', null, t('gr_text')), h('.field', null, h('label', { for: 'gr' }, t('gr_name')), name),
    h('.field', null, h('span.lbl', null, t('gr_mods')), h('.pickrows', null, list.map((m) => h('label.pickrow.check', null, h('input', { type: 'checkbox', checked: picked.has(m.name), onchange: (e) => { picked[e.target.checked ? 'add' : 'delete'](m.name); } }), h('span', null, title(m))))))],
  [g && [t('gr_del'), 'del', 'quiet'], [t('cancel'), null], [t('gr_save'), () => (name.value.trim() ? 'save' : name.focus()), 'main']].filter(Boolean));
  if (r === 'del') return job(() => call('DeleteGroup', g.name), t('gr_gone', { n: g.name }));
  if (r !== 'save') return;
  // In the order they had, and the new ones after.
  const mods = [...(g?.mods || []).filter((n) => picked.has(n)), ...list.map((m) => m.name).filter((n) => picked.has(n) && !g?.mods.includes(n))];
  return job(() => call('SaveGroup', g?.name || '', name.value, mods), t('gr_saved'));
}
const one = (k, n) => t(n === 1 ? k + '1' : k, { n: n2(n) });
function setsBar() {
  const n = risky().length, on = S.online.length > 0;
  const set = (label, sub, state, flip, open, more) => h('.set', null, h('button.open', { type: 'button', onclick: open }, h('span.n', null, label), h('span.small.num', null, sub)),
    h('button.sw', { type: 'button', role: 'switch', 'aria-checked': state, 'aria-label': label, onclick: flip, ...more }));
  return h('.sets', null,
    set(t('on_title'), on ? one(n ? 'on_subSince' : 'on_subOn', n || S.online.length) : n ? one('on_sub', n) : t('on_subNone'), String(on),
      () => (on ? job(() => call('OnlineOff'), (miss) => (miss.length ? t('on_miss', { x: names(miss) }) : t('on_back'))) : online()), online),
    S.groups.map((g) => { const l = inGroup(g), k = l.filter((m) => m.on).length; return set(g.name, t('gr_sub', { a: n2(k), b: n2(l.length) }), !k ? 'false' : k === l.length ? 'true' : 'mixed', () => setGroup(g), () => editGroup(g)); }),
    btn('quiet', 'plus', t('gr_new'), () => editGroup()));
}

// ---------- from OvGME ----------
async function fromOvGME() {
  const sets = await call('OvGME');
  if (!sets.length) return tell(t('ov_none'));
  const boxes = [], dirs = [];
  for (const s of sets) {
    const can = s.target && !s.shared ? s.mods.filter((m) => !m.here) : [];
    const why = !s.target ? t('ov_other') : s.shared ? t('ov_shared') : !s.mods.length ? t('ov_empty') : !can.length ? t('ov_all') : '';
    const rows = can.map((m) => { const c = h('input', { type: 'checkbox', checked: true }); boxes.push([s.dir, m, c]); return h('label.pickrow.check', null, c, h('span', null, m.name, m.on && h('.small', null, t('ov_on'))), h('span.small.num', null, size(m.size))); });
    dirs.push(h('.field', null, h('span.lbl', null, s.title), h('.small.selectable', null, s.dir), why ? h('p.dim', null, why) : h('.pickrows', null, rows)));
  }
  const yes = await dialog(t('ov_title'), [boxes.length > 0 && h('p', null, t('ov_text')), dirs], boxes.length ? [[t('cancel'), null], [t('ov_do'), true, 'main']] : [[t('ok'), null, 'main']]);
  const want = boxes.filter(([, , c]) => c.checked);
  if (!yes || !want.length) return;
  let n = 0;
  for (const d of new Set(want.map(([x]) => x))) {
    const r = await job(() => call('BringOvGME', d, want.filter(([x]) => x === d).map(([, m]) => m.name)));
    if (!r) return;
    n += r.length;
  }
  go('mods');
  const active = want.some(([, m]) => m.on);
  tell(t('ov_done', { n: modsN(n) }) + ' ' + t(active ? 'ov_then' : 'ov_keep'));
}

// ---------- room on disk ----------
async function space() {
  const s = await job(() => call('Space'));
  if (!s) return;
  const line = (label, n) => h('.kv', null, h('span', null, label), h('span.num', null, n ? size(n) : '0 KB'));
  const total = S.mods.reduce((n, m) => n + m.size, 0);
  const safe = s.junk.filter((j) => j.safe), other = s.junk.filter((j) => !j.safe);
  const picks = safe.map((j) => [j, h('input', { type: 'checkbox', checked: j.kind !== 'edits' })]);
  const big = S.mods.filter((m) => m.size > 0).sort((a, b) => b.size - a.size).slice(0, 6);
  const r = await dialog(t('sp_title'), (end) => [
    s.drives.length > 0 && h('p.dim.num', null, s.drives.map((d) => t('sp_free', { d: d.name, x: size(d.free) })).join(', ')),
    h('.kvs', null, line(t('sp_lib'), total), line(t('sp_active'), s.active), line(t('sp_kept'), s.kept), s.setups > 0 && line(t('sp_setups'), s.setups)),
    h('.field', null, h('span.lbl', null, t('sp_junk')), safe.length ? h('.pickrows.full', null, picks.map(([j, c]) => h('label.pickrow.check', null, c, h('span', null, t('sp_' + j.kind, { n: j.name }), j.kind === 'edits' && h('.small', null, t('sp_editsText'))), h('span.small.num', null, size(j.size))))) : h('p.dim', null, t('sp_clean'))),
    other.length > 0 && h('.field', null, h('span.lbl', null, t('sp_check')), h('p.small', null, t('sp_checkText')), other.map((j) => h('.kv', null, h('span', null, j.name), h('span.num', null, size(j.size))))),
    big.length > 0 && h('.field', null, h('span.lbl', null, t('sp_big')), h('.pickrows.full', null, big.map((m) => h('button.pickrow', { type: 'button', onclick: () => end(m) }, h('span', null, title(m), h('.small', null, t(m.on ? 'sp_isOn' : 'sp_isOff'))), h('span.small.num', null, size(m.size)))))),
  ], [[t('close'), null], safe.length > 0 && [t('sp_do'), () => (picks.some(([, c]) => c.checked) ? 'clean' : undefined), 'main']].filter(Boolean));
  if (!r) return;
  if (r !== 'clean') { sel = r.name; f.q = ''; f.show = 'all'; return go('mods'); }
  const ids = picks.filter(([, c]) => c.checked).map(([j]) => j);
  const n = ids.reduce((a, j) => a + j.size, 0);
  if (await dialog(t('sp_sure'), [h('p', null, t('sp_sureText', { x: size(n) })), h('.namelist', null, ids.map((j) => h('div', null, t('sp_' + j.kind, { n: j.name }))))], [[t('cancel'), null], [t('sp_do'), true, 'danger']])) job(() => call('Clean', ids.map((j) => j.id)), t('sp_done'));
}

async function remove(m) {
  const yes = await dialog(t('dl_title', { n: title(m) }), h('p', null, t('dl_text')), [[t('cancel'), null], [t('dl_do'), true, 'danger']]);
  if (yes) job(() => call('Delete', m.name), t('d_deleted', { n: title(m) }));
}

async function beforeUpdate() {
  const own = S.setups.filter((s) => s.main && (!s.switch || s.part)); // the rest are switched off with the others
  if (own.length) {
    const r = await dialog(t('up_title'), (end) => [h('p', { style: 'margin-bottom:14px' }, t('su_before')), h('.pickrows', null, own.map((s) => h('.pickrow', null, h('span', null, s.name), btn('', 'external-link', t('su_open'), () => end(s)))))], [[t('cancel'), null], [t('su_next'), 'next', 'main']]);
    if (!r) return;
    if (r !== 'next') return openSetup(r.name);
  }
  const n = S.mods.filter((m) => m.on && m.targets.includes('main')).length;
  if (!n) return own.length ? undefined : tell(t('up_none'));
  const yes = await dialog(t('up_title'), h('p', null, t('up_text', { n: modsN(n) })), [[t('cancel'), null], [t('up_do'), true, 'main']]);
  if (yes) job(() => call('PauseMain'));
}

// Reads the folders again, and asks Modhangar for new versions.
async function refreshMods() {
  let old = false;
  const ok = await job(async () => { try { await call('RefreshCatalog'); cat = await call('Catalog'); } catch { old = true; } });
  if (!ok) return;
  const n = S.mods.filter((m) => m.update === 'new').length;
  if (old) return tell(t('rf_offline'));
  toast(n ? t(n === 1 ? 'rf_one' : 'rf_new', { n }) : t('rf_none'));
}

async function pickAndInstall() { add((await call('PickFiles', t('install'))).map((file) => ({ file }))); }
const isProgram = (f) => /\.(exe|msi)$/i.test(f);
const openFile = (file, came) => alone(async () => {
  if (isProgram(file)) return keepProgram(file, came);
  const p = await job(() => call('StageFile', file, !!came));
  if (!p) return;
  try { await confirmInstall(came ? await whose(p) : p); } catch (e) { call('DropStage', p.id); await tell(errText(e)); }
});
// A file that came while other mods were awaited: is it one of them?
async function whose(p) {
  waiting = await call('Waiting');
  if (p.maybe?.length) {
    const names = p.maybe.map((id) => cat.find((x) => x.id === id)).filter(Boolean);
    const f = p.file.split(/[\\/]/).pop();
    const id = await dialog(t(names.length > 1 ? 'wh_which' : 'wh_title', { n: names[0].name }), (end) => [h('p', null, t(names.length > 1 ? 'wh_textMany' : 'wh_text', { f, n: names[0].name })), p.top.length > 0 && h('p.small', null, t('st_contains', { x: p.top.slice(0, 8).join(', ') })),
      names.length > 1 && h('.pickrows', null, names.map((e) => h('button.pickrow', { type: 'button', onclick: () => end(e.id) }, h('span', null, e.name))))], [[t('wh_no'), null], names.length === 1 && [t('wh_yes'), names[0].id, 'main']].filter(Boolean));
    if (id) p = await call('ItIs', p.id, id);
    waiting = await call('Waiting');
  }
  paint();
  return p;
}

// ---------- the queue ----------
// One thing dropped with nothing else going on opens as always, with its questions. The rest wait in line: what is clear goes in on
// its own, and what needs an answer is left for the end.
const Q = { items: [], enable: true, running: false };
let flow = 0; // something of the player's is half way: a file opened, a question
const sleep = (ms) => new Promise((ok) => setTimeout(ok, ms));
async function alone(fn) { flow++; try { return await fn(); } finally { flow--; } }
const pending = () => Q.items.filter((x) => ['wait', 'now', 'ask'].includes(x.state));
const idle = () => !working && !flow && !document.querySelector('dialog') && !pending().length;
const baseName = (f) => f.split(/[\\/]/).pop();

function add(list) {
  if (!list.length) return;
  if (list.length === 1 && idle()) { const [x] = list; return x.entry ? getNow(x.entry) : openFile(x.file, x.came); }
  if (!pending().length) Q.items = [];
  for (const x of list) if (!pending().some((o) => (x.entry ? o.entry?.id === x.entry.id : o.file === x.file))) Q.items.push({ ...x, name: x.entry?.name || baseName(x.file), state: 'wait' });
  paintQueue();
  runQueue();
}

async function runQueue() {
  if (Q.running) return;
  Q.running = true;
  try {
    for (;;) {
      while (flow || document.querySelector('dialog')) await sleep(150);
      const x = Q.items.find((o) => o.state === 'wait') || Q.items.find((o) => o.state === 'ask');
      if (!x) break;
      const asked = x.state === 'ask';
      set(x, 'now', asked ? t('q_your') : '');
      try { await alone(() => (asked ? answer(x) : install(x))); } catch (e) { set(x, 'bad', errText(e)); }
    }
  } finally {
    Q.running = false;
    paintQueue();
  }
}
function set(x, state, text) { Object.assign(x, { state, text }); paintQueue(); }

async function install(x) {
  if (x.entry?.installer || (x.file && isProgram(x.file))) return set(x, 'ask');
  let bad = null;
  const step = (fn) => job(fn, null, (e) => { bad = e; });
  if (x.entry) {
    const r = await step(() => call('Files', x.entry.id));
    if (bad && notDirect(bad)) { await getOut(x.entry); return set(x, 'done', t('q_page')); }
    if (bad) return set(x, 'bad', errText(bad));
    if (r.assets.length > 1) return set(x, 'ask');
    x.p = await step(() => call('InstallDirect', x.entry.id, r.version, r.assets[0]));
  } else x.p = await step(() => call('StageFile', x.file, !!x.came));
  if (bad) return set(x, 'bad', errText(bad));
  const p = x.p;
  if (x.came) waiting = await call('Waiting');
  if (p.problem || cat.find((e) => e.id === p.catalog)?.installer || p.existing || p.maybe?.length || !p.parts.some((o) => o.on) || p.parts.some((o) => o.variant || !o.sure || o.dest.includes('?'))) return set(x, 'ask');
  const got = await step(() => call('CommitStage', { id: p.id, name: p.name, version: p.version, catalog: p.catalog, replace: '', parts: p.parts }));
  if (bad) { call('DropStage', p.id); return set(x, 'bad', errText(bad)); }
  const m = byName(got);
  x.name = m ? title(m) : got;
  if (!Q.enable || !m || m.on) return set(x, 'done', t(m?.on ? 'q_on' : 'q_in'));
  const plan = await call('Plan', got).catch(() => null);
  if (plan?.elsewhere || plan?.exportLua || plan?.setups?.length || plan?.clashes?.length) return set(x, 'off', plan.setups?.length ? t('q_clash', { n: plan.setups[0].mod }) : plan.elsewhere ? t('q_else') : plan.exportLua ? t('q_export') : t('q_clash', { n: title(byName(plan.clashes[0].mod) || { name: plan.clashes[0].mod }) }));
  await step(() => call('Enable', got));
  set(x, bad ? 'off' : 'done', bad ? errText(bad) : t('q_on'));
}
// What could not go in on its own, now with the player.
async function answer(x) {
  if (!x.p && (x.entry?.installer || isProgram(x.file || ''))) { const n = x.entry ? await fetchSetup(x.entry) : await keepProgram(x.file, x.came); return set(x, n ? 'done' : 'off', t(n ? 'su_kept' : 'q_no')); }
  let got;
  try { got = x.p ? await confirmInstall(x.came ? await whose(x.p) : x.p) : await getNow(x.entry); } catch (e) { if (x.p) call('DropStage', x.p.id); throw e; }
  if (!got) return set(x, 'off', t('q_no'));
  if (S.setups.some((s) => s.name === got)) return set(x, 'done', t('su_kept'));
  const m = byName(got);
  x.name = m ? title(m) : got;
  set(x, 'done', t(m?.on ? 'q_on' : 'q_in'));
}

function paintQueue() {
  const el = $('#queue');
  el.hidden = !Q.items.length;
  if (el.hidden) return;
  const left = pending().length, top = el.querySelector('ul')?.scrollTop || 0;
  const icons = { wait: null, now: 'refresh-cw', ask: 'hand', done: 'check', off: 'triangle-alert', bad: 'x' };
  el.setAttribute('aria-label', t('q_title'));
  el.replaceChildren(...[
    h('.qh', null, h('h3', null, left ? t('q_left', { n: Q.items.length - left + 1, m: Q.items.length }) : t('q_end')),
      !left && h('button.btn.quiet.sq', { type: 'button', 'aria-label': t('close'), title: t('close'), onclick: () => { Q.items = []; paintQueue(); } }, icon('x'))),
    h('ul', null, Q.items.map((x) => h('li.q-' + x.state, null, h('span.qi', null, icons[x.state] && icon(icons[x.state])),
      h('div', null, h('.n', null, x.name), h('.small', null, x.text || t('q_' + x.state))),
      x.state === 'bad' && h('button.btn.quiet.sq', { type: 'button', 'aria-label': t('q_retry', { n: x.name }), title: t('q_retry', { n: x.name }), onclick: () => { delete x.p; set(x, 'wait'); runQueue(); } }, icon('refresh-cw')),
      x.state === 'wait' && h('button.btn.quiet.sq', { type: 'button', 'aria-label': t('q_out', { n: x.name }), title: t('q_out', { n: x.name }), onclick: () => { Q.items = Q.items.filter((o) => o !== x); paintQueue(); } }, icon('x'))))),
    left > 0 && h('label.check', null, h('input', { type: 'checkbox', checked: Q.enable, onchange: (e) => { Q.enable = e.target.checked; } }), h('span', null, t('q_enable')))].filter(Boolean));
  el.querySelector('ul').scrollTop = top;
  el.querySelector('.q-now')?.scrollIntoView({ block: 'nearest' });
}

function getMod(e) { return e.fetch ? alone(() => fetchSetup(e)) : e.direct ? add([{ entry: e }]) : getOut(e); }
const notDirect = (err) => String(err?.message ?? err).startsWith('not-direct');
const getNow = (e) => alone(async () => {
  const r = await job(() => call('Files', e.id), null, async (err) => { if (notDirect(err)) getOut(e); else tell(errText(err)); });
  if (!r) return;
  let a = r.assets[0];
  if (r.assets.length > 1) {
    a = await dialog(t('choose'), (end) => [h('p.dim', null, t('chooseText', { v: r.version })), h('.pickrows', null, r.assets.map((x) => h('button.pickrow', { type: 'button', onclick: () => end(x) }, h('span', null, x.name), h('span.small.num', null, size(x.size)))))], [[t('cancel'), null]]);
    if (!a) return;
  }
  const p = await job(() => call('InstallDirect', e.id, r.version, a));
  if (p) return confirmInstall(p);
});
async function getOut(e) {
  await call('GoDownload', e.id);
  waiting = await call('Waiting');
  paint();
}
// The player already has the file of a mod, and says which one it is.
async function giveFile(e) {
  const [file, ...more] = (await call('PickFiles', t('addFileHint', { n: e.name }))) || [];
  if (!file) return;
  const got = await alone(async () => {
    if (isProgram(file)) {
      const n = await job(() => call('KeepProgram', file, e.id));
      if (n) await openSetup(n);
      return n;
    }
    let p = await job(() => call('StageFile', file, false));
    if (!p) return;
    try {
      const other = p.catalog && p.catalog !== e.id && cat.find((x) => x.id === p.catalog);
      if (!other || (p.catalog !== e.id && await dialog(t('wh_title', { n: e.name }), h('p', null, t('wh_looks', { f: baseName(file), o: other.name })), [[t('wh_leave', { o: other.name }), null], [t('wh_yes'), true, 'main']]))) p = await call('ItIs', p.id, e.id);
      return await confirmInstall(p);
    } catch (err) { call('DropStage', p.id); await tell(errText(err)); }
  });
  waiting = await call('Waiting');
  paint();
  add(more.map((f) => ({ file: f })));
  return got;
}
on('downloaded', (d) => add([{ file: d.file, came: true }]));
on('waiting-over', () => { waiting = []; paint(); });

const awaitedNames = (l) => l.map((id) => cat.find((x) => x.id === id)?.name).filter(Boolean).join(', ');
async function confirmInstall(p) {
  const page = cat.find((e) => e.id === p.catalog);
  if (page?.installer || p.problem === 'installer') {
    const what = await dialog(t('own_title', { n: page?.name || p.name }), [h('p', null, t('su_keepText')), page?.installer && h('p.dim', { style: 'margin-top:10px' }, t('own_any'))], [[t('cancel'), null], page?.installer && p.parts.length > 0 && [t('own_go'), 'mod'], [t('su_keep'), 'keep', 'main']].filter(Boolean));
    if (what === 'keep') { const n = await job(() => call('KeepStage', p.id)); if (n) await openSetup(n); return n; }
    if (!what) { call('DropStage', p.id); return; }
  }
  const known = p.parts.some((x) => x.kind === 'livery' && x.dest.includes('?')) ? await call('LiveryUnits') : [];
  if (p.problem) p.parts = [{ src: '', dest: '', target: page?.install === 'main-folder' ? 'main' : 'saved', kind: 'manual', on: true, sure: false, files: 0, size: 0 }];
  const family = page && p.name !== page.name && !p.existing ? true : !!byName(p.existing)?.family;
  const label = family ? p.name : page?.name || p.name, whole = !p.patch;
  const upd = !!p.existing;
  const name = h('input', { type: 'text', id: 'st-n', value: !whole ? baseName(p.file).replace(/\.\w+$/, '') : p.name, spellcheck: 'false' });
  const ver = h('input', { type: 'text', id: 'st-v', value: p.version || '' });
  const rep = h('input', { type: 'checkbox', checked: upd && whole, onchange: () => { nameField.hidden = rep.checked; } });
  const nameField = h('.field', { hidden: upd && whole }, h('label', { for: 'st-n' }, t('st_name')), name);
  const act = h('input', { type: 'checkbox', checked: true });
  const actRow = h('label.check', null, act, h('span', null, t('st_enable')));
  const rows = p.parts.map((x, i) => {
    const target = h('select', { 'aria-label': t('where'), onchange: () => { x.target = target.value; } }, ['saved', 'main'].map((k) => h('option', { value: k, selected: x.target === k }, t('t_' + k))));
    let dest;
    if (x.kind === 'livery' && x.dest.includes('?')) {
      dest = h('select', { 'aria-label': t('st_livery'), onchange: () => { x.unit = dest.value; p.parts.forEach((o, j) => { if (o.kind === 'livery' && o.dest.includes('?') && !o.unit) { o.unit = x.unit; rows[j].querySelectorAll('select')[1].value = x.unit; } }); } }, h('option', { value: '' }, t('st_choose')), known.map((u) => h('option', { value: u }, units[u.toLowerCase()] ? units[u.toLowerCase()] + ' (' + u + ')' : u)));
    } else dest = h('input', { type: 'text', value: x.dest.replaceAll('/', '\\'), placeholder: t('st_top'), 'aria-label': t('st_dest'), spellcheck: 'false', onchange: () => { x.dest = dest.value.replaceAll('\\', '/'); } });
    const box = h('input', { type: 'checkbox', checked: x.on, onchange: () => {
      x.on = box.checked;
      el.classList.toggle('offp', !x.on);
      if (x.on && x.variant) p.parts.forEach((o, j) => { if (j !== i && o.on && o.target === x.target && o.kind === x.kind) { o.on = false; rows[j].querySelector('input[type=checkbox]').checked = false; rows[j].classList.add('offp'); } });
      if (!x.on) x.variant = true;
    } });
    const what = x.kind === 'manual' ? t('st_whole') : x.src ? x.src.split('/').pop() : t('st_whole');
    const el = h('.part' + (x.on ? '' : '.offp'), null,
      h('label.check', null, p.parts.length > 1 && box, h('span', null, h('span.lbl', null, what), x.files > 0 && h('span.small.num', null, '  ' + files(x.files) + ', ' + size(x.size)))),
      h('.where', null, target, dest),
      x.variant && h('p.small', null, t('st_variant')),
      !x.sure && x.kind === 'root' && h('.hd.small', null, t('st_unsure')));
    return el;
  });
  const res = await dialog(t(upd && whole ? 'st_updTitle' : 'st_title', { n: label }), [
    p.notIt?.length > 0 && h('.box', null, h('.hd', null, icon('info'), h('span', null, t('wh_other', { n: awaitedNames(p.notIt) })))),
    p.problem && h('.box', null, h('.hd', null, icon('triangle-alert'), h('span', null, t('st_manual'))), h('span.small', null, t('st_contains', { x: p.top.slice(0, 12).join(', ') }))),
    p.patch && h('.box', null, h('.hd', null, icon('info'), h('span', null, t('st_patch')))),
    upd && h('label.check', null, rep, h('span', null, t('st_replace', { n: title(byName(p.existing) || { name: p.existing }) }), h('br'), h('span.small', null, t('st_replaceText')))),
    nameField,
    h('.field', null, h('span.lbl', null, t('st_what')), h('.parts', null, rows)),
    h('.field', { style: 'max-width:260px' }, h('label', { for: 'st-v' }, t('st_version')), ver, h('span.small', null, t(p.guess ? 'st_guess' : 'st_versionHint'))),
    actRow,
  ], [[t('cancel'), null], [t(upd && whole ? 'st_doUpd' : 'st_do'), () => {
    for (const [i, x] of p.parts.entries()) if (x.on && x.kind === 'livery' && x.dest.includes('?') && !x.unit) { rows[i].querySelectorAll('select')[1].focus(); return undefined; }
    return true;
  }, 'main']]);
  if (!res) { call('DropStage', p.id); return; }
  const replace = upd && rep.checked ? p.existing : '';
  const wasOn = replace && byName(replace)?.on;
  const parts = p.parts.map((x) => ({ ...x, dest: x.unit ? x.dest.replace('?', x.unit) : x.dest }));
  const got = await job(() => call('CommitStage', { id: p.id, name: name.value, version: ver.value, catalog: p.catalog, replace, parts }), (n) => t(replace ? 'd_updated' : 'd_installed', { n: title(byName(n) || { name: n }) }));
  if (!got || got === true) { call('DropStage', p.id); return; }
  const m = byName(got);
  if (m?.skins) seeSkins(got);
  else { view = 'mods'; sel = got; f.q = ''; f.show = 'all'; paint(); }
  if (act.checked && m && !m.on && !wasOn) await toggle(m);
  return got;
}

async function linkMod(m) {
  const res = await dialog(t('whichOne'), (end) => {
    const list = h('.pickrows');
    const q = h('input', { type: 'search', placeholder: t('searchCat'), 'aria-label': t('searchCat'), value: m.name.replace(/[_\-.]+/g, ' ').replace(/\bv?\d+( \d+)*\b/g, '').trim() });
    const fill = () => {
      const words = plain(q.value).split(/\s+/).filter(Boolean);
      const hit = cat.map((e) => [words.filter((w) => plain(e.name + ' ' + e.id + ' ' + e.author).includes(w)).length, e]).filter(([n]) => !words.length || n > 0).sort((a, b) => b[0] - a[0]).slice(0, 30);
      list.replaceChildren(...hit.map(([, e]) => h('button.pickrow', { type: 'button', onclick: () => end(e.id) }, h('span', null, e.name), h('span.small', null, e.author))));
    };
    q.addEventListener('input', fill);
    fill();
    return [h('p.dim', null, t('whichText')), q, list];
  }, [[t('cancel'), null], [t('none'), '-']]);
  if (res) job(() => call('Link', m.name, res));
}

// ---------- pieces ----------
const sw = (m) => h('button.sw', { type: 'button', role: 'switch', 'aria-checked': String(m.on), 'aria-label': t(m.on ? 'turnOff' : 'turnOn', { n: title(m) }), disabled: !m.on && m.elsewhere, onclick: () => toggle(m) });
const hurt = (m) => m.damage.changed + m.damage.missing > 0;
const places = (m) => m.targets.map((x) => t('t_' + x)).join(' + ');

function note(ic, text, ...acts) { return h('.note' + (ic === 'check' ? '.good' : ''), null, icon(ic), h('.txt', null, text), acts); }

function notices() {
  const out = setupNotice();
  if (up) out.push(note('download', t('ap_new', { v: up.version, o: S.version }), btn('quiet', null, t('ap_what'), () => call('OpenURL', up.page)), btn('main', null, t('ap_do'), () => updateApp(false))));
  if (S.running) out.push(note('triangle-alert', t('nRunning')));
  if (S.hunt) out.push(note('search', t('nHunt'), btn('main', null, t('nHuntGo'), () => go('trouble'))));
  if (S.dcsBefore && S.dcs && S.dcsBefore !== S.dcs) {
    const bad = S.mods.filter(hurt).length;
    out.push(note(bad ? 'triangle-alert' : 'check', [h('strong', null, t('nDcs', { a: S.dcsBefore, b: S.dcs })), ' ', bad ? t('nDcsBad', { n: modsN(bad) }) + ' ' : onCount() ? t('nDcsOk') + ' ' : '', onCount() > 0 && t('nDcsTip')], btn('', null, t('ok'), () => job(() => call('AckDCS')))));
  }
  if (S.paused.length) out.push(note('pause', t('nPaused', { n: modsN(S.paused.length) }), btn('quiet', null, t('forget'), () => job(() => call('ForgetPaused'))), btn('main', 'play', t('resume'), () => job(() => call('ResumeMain')))));
  if (recovered.length) {
    const bad = recovered.find((x) => x.startsWith('!'));
    out.push(note(bad ? 'triangle-alert' : 'check', bad ? t('nRecoverBad') + ' ' + errText(bad.slice(1)) : t('nRecovered', { n: recovered.join(', ') }), btn('', null, t('ok'), () => { recovered = []; paint(); })));
  }
  if (waiting.length) out.push(note('download', t('waiting', { n: awaitedNames(waiting) }), waiting.length === 1 && cat.some((e) => e.id === waiting[0]) && btn('', 'folder-open', t('addFile'), () => giveFile(cat.find((e) => e.id === waiting[0]))), btn('', null, t('stopWaiting'), () => { waiting = []; call('StopWaiting'); paint(); })));
  return out;
}
let recovered = [];

function modRow(m) {
  const flags = [];
  const flag = (ic, x) => flags.push(h('span.flag', null, icon(ic), x));
  if (m.gone) flag('triangle-alert', t('gone'));
  if (hurt(m)) flag('triangle-alert', t(m.targets.includes('main') ? 'damaged' : 'missing'));
  if (m.update === 'new') flag('download', t('newVersion', { v: m.page.version || '' }));
  if (m.elsewhere) flag('hand', t('elsewhere'));
  const c = m.clashes;
  if (c.length) flags.push(h('span', null, c.length > 1 ? t('clashes', { n: c.length }) : t('clash', { n: title(byName(c[0].mod) || { name: c[0].mod }) })));
  return h('li.row' + (m.on ? '' : '.is-off') + (sel === m.name ? '.sel' : ''), null,
    h('button.open', { type: 'button', 'aria-label': title(m), 'aria-pressed': String(sel === m.name), onclick: () => { sel = m.name; paint(); } }),
    h('.pic', null, photo(m.page)),
    h('.body', null, h('h3', null, title(m)), h('.facts', null, m.meta.version && h('span.num', null, m.meta.version), h('span', null, m.archive ? t('zipped') : places(m)), h('span.num', null, size(m.size)), flags)),
    m.archive ? btn('', 'package-open', t('prepare'), () => prepare(m)) : sw(m));
}
async function prepare(m) {
  await alone(async () => { const p = await job(() => call('StageArchive', m.name)); if (p) await confirmInstall(p); });
}

function viewMods() {
  const words = plain(f.q).split(/\s+/).filter(Boolean);
  const pass = { all: () => true, on: (m) => m.on, off: (m) => !m.on, updates: (m) => m.update === 'new' || hurt(m) };
  const list = S.mods.filter((m) => pass[f.show](m) && words.every((w) => plain(m.name + ' ' + title(m) + ' ' + (m.page?.author || '')).includes(w)));
  const segs = ['all', 'on', 'off', 'updates'].filter((k) => k !== 'updates' || S.mods.some(pass.updates) || f.show === k);
  const body = !S.mods.length
    ? h('.empty', null, icon('package-open'), h('h2', null, t('emptyMods')), h('p', null, t('emptyModsText')), btn('main', 'external-link', t('seeCatalog'), searchWeb), btn('', 'library', t('ov_btn'), fromOvGME))
    : list.length ? h('ul.rows', null, list.map(modRow))
      : h('.empty', null, h('h2', null, t('noMatch')), btn('', null, t('clear'), () => { f.q = ''; f.show = 'all'; paint(); }));
  return h('.split', null,
    h('main.list', { 'data-scroll': 'mods' }, notices(), askNote(), risingList(),
      h('.bar.mine', null, h('h2', null, t('mods')),
        h('.acts.push', null, btn('quiet', 'warehouse', t('hg'), hangar), btn('quiet', 'wrench', t('updateDcs'), beforeUpdate), btn('quiet', 'refresh-cw', t('refreshMods'), refreshMods), btn('main', 'plus', t('install'), pickAndInstall))),
      S.mods.length > 0 && setsBar(),
      pendingList(),
      S.mods.length > 0 && h('.bar.seek', null, search('q', 'searchMods'),
        h('.seg', { role: 'group' }, segs.map((k) => h('button', { type: 'button', 'aria-pressed': String(f.show === k), onclick: () => { f.show = k; paint(); } }, t(k), h('span.num', null, S.mods.filter(pass[k]).length))))),
      body,
      setupList(),
      S.loose.length > 0 && h('section.loose', null, h('h2', null, t('loose')), h('p.dim', null, t('looseText') + ' ' + t('looseOv')),
        S.loose.map((l) => h('.plain', null, h('.txt', null, h('h3', null, l.name), h('.small.num', null, l.path.replaceAll('/', '\\') + ', ' + size(l.size))), btn('', 'library', t('bring'), () => job(() => call('Adopt', l.path), (n) => t('d_brought', { n }))))))),
    h('aside.side', { 'data-scroll': 'side' }, sel ? sideMod(byName(sel)) : h('.none', null, icon('plane'), h('p', null, t('pick')))));
}

function box(text, ...acts) { return h('.box', null, h('.hd', null, icon('triangle-alert'), h('span', null, text)), acts); }

function sideMod(m) {
  const p = m.page, su = S.setups.find((s) => s.switch && s.name === m.name);
  const openSu = su && btn('', 'external-link', t('su_open'), () => openSetup(su.name));
  const row = (a, b) => b && [h('dt', null, a), h('dd', null, b)];
  return [h('.shot', null, photo(p, true)), h('.in', null,
    h('div', null, p && h('.type', { style: `--c:var(--c-${p.type})` }, t('ty_' + p.type)), h('h2', null, title(m)), p && title(m) !== m.name && h('.small', null, m.name)),
    !m.archive && h('.state', null, h('span', null, h('.lamp' + (m.on ? (hurt(m) ? '.warn' : '.on') : '')), t(m.on ? 'isOn' : 'isOff')), sw(m)),
    m.archive && box(t('zippedText'), btn('', 'package-open', t('prepare'), () => prepare(m))),
    p?.script && box(t('su_script', { x: p.script }), btn('', 'folder-open', t('folder'), () => call('OpenSaved', 'Mods/tech'))),
    su && (su.part || su.stale ? box(t(su.part ? 'su_part' : 'su_stale'), openSu) : h('.box', null, h('span', null, t('su_switch')), openSu)),
    m.gone && box(t('goneText')),
    m.elsewhere && box(t('elseText')),
    hurt(m) && !su?.stale && box(m.targets.includes('main') ? t('damagedText', { c: files(m.damage.changed + m.damage.missing) }) : t('damagedSaved', { m: files(m.damage.missing) }), !m.gone && btn('', 'refresh-cw', t('repair'), () => job(() => call('Repair', m.name)))),
    m.clashes.map((c) => box(t(c.wins ? 'sharesUnder' : 'sharesOver', { f: files(c.files), n: title(byName(c.mod) || { name: c.mod }) }), c.wins && !m.gone && btn('', 'arrow-up', t('raise'), () => job(() => call('Raise', m.name))))),
    m.update === 'new' && btn('main', 'download', t('update') + (p.version ? ' ' + p.version : ''), () => getMod(p)),
    m.update === 'new' && btn('quiet', 'external-link', t('whatsNew'), () => web(p.page[lang], '#versions')),
    h('dl', null,
      row(t('version'), m.meta.version || t('unknown')),
      p?.version && row(t('latest'), [p.version, m.update === 'ok' && ' (' + t('upToDate').toLowerCase() + ')']),
      p && row(t('author'), p.author), row(t('where'), places(m)), row(t('size'), size(m.size) + (m.files ? ', ' + files(m.files) : ''))),
    m.targets.includes('main') ? h('p.small', null, t('icWarn')) : p?.integrity === 'fails' && h('p.small', null, t('icMaybe')),
    !p && !m.archive && m.meta.catalog !== '-' && h('.box', null, h('span', null, t('whichText')), btn('', 'link', t('linkIt'), () => linkMod(m))),
    h('.menu', null,
      m.kinds.includes('liveries') && !m.gone && btn('quiet', 'palette', t('sk_see'), () => seeSkins(m.name)),
      p && btn('quiet', 'external-link', t('page'), () => web(p.page[lang])),
      p?.version && m.update !== 'ok' && btn('quiet', 'check', t('haveLatest'), () => job(() => call('MarkCurrent', m.name))),
      !m.gone && btn('quiet', 'folder-open', t('folder'), () => call('OpenFolder', m.name)),
      p && btn('quiet', 'link', t('notThis'), () => linkMod(m)),
      !m.on && (!su || su.swaps) && btn('quiet', 'trash-2', t('del'), () => remove(m))))];
}

// ---------- skins ----------
const unitName = (u) => units[u.toLowerCase()] || u;
const skinsN = (n) => t(n === 1 ? 'skin1' : 'skinsN', { n: n2(n) });
function seeSkins(pack) { Object.assign(f, { pack, unit: '', sq: '', sshow: 'all', many: 200 }); go('skins'); }

async function setSkins(list, on) {
  const ids = new Set(list.map((s) => s.id));
  // Skins that stay on and would lose the textures they borrow.
  const hurtBy = on ? [] : [...new Set(list.flatMap((s) => s.usedBy))].filter((n) => !list.some((s) => s.name === n));
  if (hurtBy.length && !(await dialog(t('sk_usedTitle'), h('p', null, t('sk_usedText', { x: hurtBy.slice(0, 6).join(', ') + (hurtBy.length > 6 ? '…' : '') })), [[t('cancel'), null], [t('sk_offAnyway'), true, 'main']]))) return;
  if (list.length > 20 && !(await dialog(t(on ? 'sk_onAll' : 'sk_offAll', { n: skinsN(list.length) }), h('p', null, t(on ? 'sk_manyOn' : 'sk_manyOff', { z: size(list.reduce((n, s) => n + s.size, 0)) })), [[t('cancel'), null], [t(on ? 'sk_onAll' : 'sk_offAll', { n: skinsN(list.length) }), true, 'main']]))) return;
  job(() => call('SetSkins', [...ids], on));
}
async function deleteSkin(s) {
  if (await dialog(t('dl_title', { n: s.name }), h('p', null, t('sk_delText') + (s.usedBy.length ? ' ' + t('sk_usedText', { x: s.usedBy.join(', ') }) : '')), [[t('cancel'), null], [t('sk_del'), true, 'danger']])) job(() => call('DeleteSkins', [s.id]), t('d_deleted', { n: s.name }));
}

// Their little pictures: made when the row is about to be seen, two at a time, and remembered while the skin doesn't change.
const thumbs = new Map(), line = [];
let making = 0;
const thumbKey = (s) => s.id + '|' + s.size + '|' + s.files;
const seen = new IntersectionObserver((l) => { for (const e of l) if (e.isIntersecting) { seen.unobserve(e.target); line.push(e.target); } nextThumb(); }, { rootMargin: '300px' });
async function nextThumb() {
  while (making < 2 && line.length) {
    const el = line.pop(); // the last to come in is what is being looked at
    if (!el.isConnected) continue;
    making++;
    const k = thumbKey(el.skin);
    call('SkinThumb', el.skin.id).catch(() => '').then((u) => {
      thumbs.set(k, u);
      for (const x of document.querySelectorAll('.th')) if (thumbKey(x.skin) === k) fillThumb(x);
    }).finally(() => { making--; nextThumb(); });
  }
}
function fillThumb(el) {
  const u = thumbs.get(thumbKey(el.skin));
  if (u) el.replaceChildren(h('img', { src: u, alt: '' }));
  el.disabled = !u;
}
function thumb(s) {
  const el = h('button.th', { type: 'button', 'aria-label': t('sk_look', { n: s.name }), title: t('sk_look', { n: s.name }), onclick: () => lookAt(s) }, icon('palette'));
  el.skin = s;
  if (thumbs.has(thumbKey(s))) fillThumb(el); else { el.disabled = true; seen.observe(el); }
  return el;
}
async function lookAt(s) {
  const pics = h('.pics', { role: 'status' }, h('p.dim', null, t('b_wait')));
  call('SkinPictures', s.id).catch(() => []).then((l) => pics.replaceChildren(...(l.length ? l.map((p) => h('figure', null, h('img', { src: p.data, alt: '' }), h('figcaption.small.selectable', null, p.name))) : [h('p.dim', null, t('sk_noPics'))])));
  const what = await dialog(s.name, [h('p.dim', null, t('sk_flat')), pics], [[t('close'), null], !(s.elsewhere && !s.on) && [t(s.on ? 'sk_turnOff' : 'pl_do'), true, 'main']].filter(Boolean));
  if (what) setSkins([s], !s.on);
}

function skinRow(s, showUnit) {
  const only = s.countries.length;
  const small = (ic, label, fn) => h('button.btn.quiet.sq', { type: 'button', title: label, 'aria-label': label + ': ' + s.name, onclick: fn }, icon(ic));
  return h('li.skin' + (s.on ? '' : '.is-off'), null, thumb(s),
    h('.body', null, h('h3', { title: s.path.replaceAll('/', '\\') }, s.name),
      h('.facts', null, showUnit && h('span', null, unitName(s.unit)), h('span', null, s.mod ? title(byName(s.mod) || { name: s.mod }) : t('sk_hand')), h('span.num', null, size(s.size)),
        only > 0 && h('span', { title: s.countries.join(', ') }, t('sk_only', { x: s.countries.slice(0, 3).join(', ') + (only > 3 ? '… (' + only + ')' : '') })),
        s.elsewhere && h('span.flag', null, icon('hand'), t('sk_else')))),
    h('.acts', null, small('folder-open', t('folder'), () => call('OpenSkin', s.id)), small('trash-2', t('del'), () => deleteSkin(s)),
      h('button.sw', { type: 'button', role: 'switch', 'aria-checked': String(s.on), 'aria-label': t(s.on ? 'turnOff' : 'turnOn', { n: s.name }) + ', ' + unitName(s.unit), disabled: s.elsewhere && !s.on, title: s.elsewhere ? t('sk_elseText') : null, onclick: () => setSkins([s], !s.on) })));
}

function viewSkins() {
  if (!K) return h('main.list', null, h('.empty', { role: 'status' }, icon('palette'), h('p', null, t('sk_loading'))));
  const words = plain(f.sq).split(/\s+/).filter(Boolean);
  if (f.pack && !K.some((s) => s.mod === f.pack)) f.pack = '';
  const pass = { all: () => true, on: (s) => s.on, off: (s) => !s.on };
  const found = K.filter((s) => (!f.pack || s.mod === f.pack) && words.every((w) => plain([s.name, s.folder, s.unit, unitName(s.unit), s.mod, s.countries.join(' ')].join(' ')).includes(w)));
  const by = new Map();
  for (const s of found) { const k = s.unit.toLowerCase(); if (!by.has(k)) by.set(k, []); by.get(k).push(s); }
  if (f.unit && !by.has(f.unit)) f.unit = '';
  const here = f.unit ? by.get(f.unit) : found;
  const list = here.filter(pass[f.sshow]);
  const canOn = list.filter((s) => !s.on && !s.elsewhere), canOff = list.filter((s) => s.on);
  const pickUnit = (k, name, l) => h('button', { type: 'button', 'aria-pressed': String(f.unit === k), onclick: () => { f.unit = k; f.many = 200; paint(); $('[data-scroll=skins]').scrollTop = 0; } }, h('span', null, name), h('span.num', null, l.filter((s) => s.on).length + ' / ' + l.length));
  const packs = S.loose.filter((l) => l.skins).map((l) => note('hand', t('sk_pack', { n: l.name, s: skinsN(l.skins), z: size(l.size) }), btn('', 'library', t('bring'), () => job(() => call('Adopt', l.path), (n) => t('d_brought', { n })))));
  if (!K.length) return h('main.list', null, notices(), packs, h('.empty', null, icon('palette'), h('h2', null, t('sk_empty')), h('p', null, t('sk_emptyText')), btn('main', 'plus', t('sk_install'), pickAndInstall)));
  return h('.split.skins', null,
    h('nav.units', { 'data-scroll': 'units', 'aria-label': t('sk_units') }, pickUnit('', t('sk_all'), found),
      [...by].sort((a, b) => unitName(a[1][0].unit).localeCompare(unitName(b[1][0].unit), lang, { numeric: true })).map(([k, l]) => pickUnit(k, unitName(l[0].unit), l))),
    h('main.list', { 'data-scroll': 'skins' }, notices(), packs,
      h('.bar', null, search('sq', 'sk_search'),
        h('.seg', { role: 'group' }, ['all', 'on', 'off'].map((k) => h('button', { type: 'button', 'aria-pressed': String(f.sshow === k), onclick: () => { f.sshow = k; paint(); } }, t('sk_' + k + 'F'), h('span.num', null, here.filter(pass[k]).length)))),
        h('.acts.push', null, btn('main', 'plus', t('sk_install'), pickAndInstall))),
      h('.bar.head', null, h('h2', null, f.unit ? unitName(here[0].unit) : t('sk_all')), f.pack && btn('', 'x', title(byName(f.pack) || { name: f.pack }), () => { f.pack = ''; paint(); }, { title: t('clear') }),
        h('.acts.push', null, canOn.length > 1 && btn('', null, t('sk_onAll', { n: skinsN(canOn.length) }), () => setSkins(canOn, true)), canOff.length > 1 && btn('', null, t('sk_offAll', { n: skinsN(canOff.length) }), () => setSkins(canOff, false)))),
      list.length ? h('ul.rows', null, list.slice(0, f.many).map((s) => skinRow(s, !f.unit)))
        : h('.empty', null, h('h2', null, t('sk_none')), btn('', null, t('clear'), () => { Object.assign(f, { sq: '', sshow: 'all', pack: '', unit: '' }); paint(); })),
      list.length > f.many && h('.foot', null, btn('', null, t('sk_more', { n: list.length - f.many }), () => { f.many += 400; paint(); })),
      list.some((s) => !s.mod) && h('p.small', { style: 'margin-top:20px;max-width:70ch' }, t('sk_handText'))));
}

function search(key, label) {
  return h('.find', null, icon('search'), h('input', { type: 'search', 'data-key': key, value: f[key], placeholder: t(label), 'aria-label': t(label), oninput: (e) => { f[key] = e.target.value; paint(); } }));
}

/** The pages of the website, saying that the visit comes from here. */
const web = (url, where = '') => call('OpenURL', url + '?from=manager' + where);
const searchWeb = () => web(S.site + (lang === 'es' ? '/es' : '') + '/mods/');
const isMod = (e) => e.install === 'saved-games' || e.install === 'main-folder';

/** What can be done from here with a mod of the website: the button and what it says about it, or only the text. */
function wayIn(e) {
  if (e.upcoming) return { text: t('upcomingText') };
  if (e.paused) return { text: t('pausedText') };
  if (!isMod(e)) return { text: t(e.install === 'mission' ? 'missionText' : 'programText') };
  return { go: t(e.fetch ? 'su_get' : e.direct ? 'get' : 'getOut'), text: t(e.fetch ? 'su_getText' : e.installer ? 'su_outText' : e.direct ? 'directText' : 'outText'), more: e.script ? t('su_script', { x: e.script }) : e.installer && t('own_patch') };
}
/** One mod sent from its page on the website. */
async function offer(e) {
  const kept = S.setups.find((s) => s.catalog === e.id), mine = S.mods.find((m) => m.page?.id === e.id && !m.family);
  if (mine) { view = 'mods'; sel = mine.name; f.q = ''; f.show = 'all'; paint(); if (mine.update !== 'new') return toast(t('haveIt', { n: e.name })); }
  else if (kept?.files) { go('mods'); return toast(t('haveIt', { n: e.name })); }
  const way = wayIn(e);
  const need = e.requires?.length > 0 && h('dl', null, h('dt', null, t('needs')), h('dd', null, h('ul', null, e.requires.map((r) => h('li', null, r.name + (r.paid ? ' (' + t('paid') + ')' : ''))))));
  const yes = await dialog(e.name, [h('.offer', null, h('.shot', null, photo(e, true)), h('div', null, h('.type', { style: `--c:var(--c-${e.type})` }, t('ty_' + e.type)), h('p', null, e.summary[lang]), h('p.small', null, [e.author, e.version].filter(Boolean).join(', ')))),
    need, mine && h('p', null, t('haveOld', { o: mine.meta.version || t('unknown').toLowerCase(), v: e.version || '' })), h('p.dim', null, way.text), way.more && h('p.small', null, way.more),
    way.go && (e.install === 'main-folder' ? h('p.small', null, t('icWarn')) : e.integrity === 'fails' && h('p.small', null, t('icMaybe')))],
  way.go ? [[t('cancel'), null], [mine ? t('update') : way.go, true, 'main']] : [[t('close'), null]]);
  if (!yes) return;
  if (!mine) want.add(e.id);
  paint();
  await getMod(e);
}
/** The mods brought from the website that are still to be installed. */
function pendingList() {
  const l = missing();
  return l.length > 0 && h('section.loose.todo', null, h('h2', null, t('pe_title')), h('p.dim', null, t('pe_text')),
    l.map((e) => h('.plain', null, h('.txt', null, h('h3', null, e.name), h('.small', null, e.author)),
      btn('', e.direct || e.fetch ? 'download' : 'external-link', wayIn(e).go || t('page'), () => (canInstall(e) ? getMod(e) : web(e.page[lang]))),
      canInstall(e) && btn('', 'folder-open', t('addFile'), () => giveFile(e), { title: t('addFileHint', { n: e.name }) }),
      btn('quiet', 'x', h('span.sr', null, t('pe_drop', { n: e.name })), () => { want.delete(e.id); paint(); }, { title: t('pe_drop', { n: e.name }) }))));
}

// ---------- what brings the player back to the website ----------
const kept = (k) => JSON.parse(localStorage.getItem(k) || '[]');
const keep = (k, l) => localStorage.setItem(k, JSON.stringify(l));
/** Three mods that rise this week on Modhangar and the player doesn't have; or the featured ones, if they are fewer. Put away for a week. */
/** Closed with its cross, the list comes back in a week. Settings hides it for good, or brings it back. */
const risingShown = () => Date.now() - (kept('risingGone')[0] || 0) >= 7 * 864e5;
function risingList() {
  if (!risingShown()) return null;
  const have = here();
  const some = (ids) => ids.map((id) => cat.find((e) => e.id === id)).filter((e) => e && canInstall(e) && !have.has(e.id)).slice(0, 3);
  const up = some(S.rising), rises = up.length === 3, l = rises ? up : some(S.featured);
  if (!l.length) return null;
  // Not on the test copy of the website: nobody visits it, so nothing rises there.
  const all = () => call('OpenURL', 'https://modhangar.com' + (lang === 'es' ? '/es' : '') + '/mods/?sort=rising&from=manager');
  return h('section.fresh', null, h('.hd', null, h('h2', null, t(rises ? 'ri_title' : 'ri_best')), rises && btn('quiet', 'external-link', t('ri_all'), all), btn('quiet', 'x', h('span.sr', null, t('ri_hide')), () => { keep('risingGone', [Date.now()]); paint(); toast(t('ri_gone')); }, { title: t('ri_hide') })),
    h('ul', null, l.map((e) => h('li', null, h('button', { type: 'button', onclick: () => web(S.site + new URL(e.page[lang]).pathname) }, h('span.pic', null, photo(e)), h('span.tx', null, h('span.type', { style: `--c:var(--c-${e.type})` }, t('ty_' + e.type)), h('span.n', null, e.name)))))));
}
/** «Does it work for you?», once per mod, some days after installing it and one a day at most. The answer is given on its page. */
const ASK_AFTER = 3 * 864e5;
function askNote() {
  if (S.hunt || S.running || kept('askedDay')[0] === new Date().toDateString()) return [];
  const asked = kept('asked');
  const old = (m) => { const at = Date.parse(m.meta.installed || ''); return at > 1e12 && Date.now() - at > ASK_AFTER; };
  const m = S.mods.find((x) => x.on && x.page && !x.guessed && !x.family && !hurt(x) && x.update !== 'new' && !asked.includes(x.page.id) && old(x));
  if (!m) return [];
  const end = (where) => () => { keep('asked', [...asked, m.page.id]); keep('askedDay', [new Date().toDateString()]); if (where) web(m.page.page[lang], where); paint(); };
  return [note('message-circle', [h('strong', null, t('as_q', { n: m.page.name })), ' ', t('as_text')], btn('quiet', null, t('as_later'), end()), btn('', null, t('as_no'), end('#no-funciona')), btn('main', null, t('as_yes'), end('#funciona')))];
}

// ---------- mods with their own installer ----------
const setupBy = (n) => S.setups.find((s) => s.name === n);
/** The file that came is a program: whose is it? */
async function keepProgram(file, came) {
  const list = (came ? await call('Waiting') : []).map((id) => cat.find((e) => e.id === id)).filter((e) => e?.installer);
  let id = await call('WhichProgram', file);
  if (!cat.find((e) => e.id === id)?.installer || (came && !list.some((e) => e.id === id))) id = '';
  if (!id && list.length) {
    id = await dialog(t('wh_which'), (end) => [h('p.dim', null, t('su_which', { f: baseName(file) })), h('.pickrows', null, list.map((e) => h('button.pickrow', { type: 'button', onclick: () => end(e.id) }, e.name)))], [[t('su_none'), null]]);
    if (!id) return;
  }
  const n = await job(() => call('KeepProgram', file, id));
  waiting = await call('Waiting');
  paint();
  if (n) await openSetup(n);
  return n;
}
async function fetchSetup(e) {
  const r = await job(() => call('Files', e.id), null, async (err) => { if (notDirect(err)) getOut(e); else tell(errText(err)); });
  if (!r) return;
  let a = r.assets[0];
  if (r.assets.length > 1) a = await dialog(t('choose'), (end) => [h('p.dim', null, t('chooseText', { v: r.version })), h('.pickrows', null, r.assets.map((x) => h('button.pickrow', { type: 'button', onclick: () => end(x) }, h('span', null, x.name), h('span.small.num', null, size(x.size)))))], [[t('cancel'), null]]);
  if (!a) return;
  const n = await job(() => call('FetchSetup', e.id, r.version, a));
  if (n) await openSetup(n);
  return n;
}
async function openSetup(name) {
  const s = setupBy(name), page = cat.find((e) => e.id === s?.catalog);
  if (!s) return;
  if (!s.programs.length) return tell(t('su_lost', { n: s.name }));
  if (s.switch && !s.on && !s.stale && !s.swaps) {
    if (!(await dialog(t('su_title', { n: s.name }), h('p', null, t('su_offFirst')), [[t('cancel'), null], [t('su_onFirst'), true, 'main']]))) return;
    if (!(await job(() => call('Enable', s.name)))) return;
  }
  const miss = h('p.miss', { role: 'alert', hidden: true }, t('su_hadMiss'));
  const had = h('select', { id: 'had', onchange: () => { miss.hidden = true; } }, h('option', { value: '' }, t('su_hadPick')), h('option', { value: 'no' }, t('su_hadNo')), h('option', { value: 'yes' }, t('su_hadYes')));
  const pick = h('select', { id: 'su' }, s.programs.map((p) => h('option', { value: p, selected: p === s.exe }, p.replaceAll('/', '\\'))));
  const go = await dialog(t('su_title', { n: s.name }), [s.swaps && s.on && h('p', { style: 'margin-bottom:10px' }, h('b', null, t('su_swaps'))), s.another && !s.swaps && !s.stale && h('p', { style: 'margin-bottom:10px' }, h('b', null, t('su_another'))), h('p', null, t('su_text')), h('p.dim', { style: 'margin:10px 0 16px' }, t('su_safe')),
    !s.seen && h('.field', { style: 'margin-bottom:14px' }, h('label', { for: 'had' }, t('su_had')), had, miss, h('p.small', null, t('su_hadText'))),
    h('.field', null, h('label', { for: 'su' }, t('su_program')), pick),
    page && h('p', { style: 'margin-top:14px' }, btn('quiet', 'external-link', t('su_steps'), () => web(page.page[lang])))], [[t('cancel'), null], [t('su_go'), () => { if (!s.seen && !had.value) { miss.hidden = false; had.focus(); return undefined; } return pick.value; }, 'main']]);
  if (!go) return;
  view = 'mods';
  await job(() => call('OpenSetup', s.name, go, had.value === 'yes'));
}
async function endSetup(s) {
  const is = await dialog(t('su_isTitle', { n: s.name }), h('p', null, t('su_isText')), [[t('su_notYet'), null], [t('su_isNo'), 'no'], [t('su_isYes'), 'yes', 'main']]);
  if (!is) return;
  const d = await job(() => call('EndSetup', s.name, is === 'yes'));
  if (!d) return;
  const did = [d.added && t('su_added', { n: files(d.added) }), d.changed && t('su_changed', { n: files(d.changed) }), d.removed && t('su_removed', { n: files(d.removed) })].filter(Boolean).join(' ');
  const now = S.setups.find((x) => x.name === (d.name || s.name));
  const why = is === 'no' ? [d.before && t('su_prev'), d.unsure && t('su_unsure'), d.bad > 0 && t('su_bad', { n: files(d.bad) })]
    : d.switch ? [did && t('su_canSwitch')]
      : d.files ? [d.clash ? t('su_noClash') : now?.dirty ? t('su_noDirty') : d.missing ? t('su_noOrig', { n: files(d.missing) }) : ''] : [];
  if (d.switch) { sel = d.name; f.q = ''; f.show = 'all'; paint(); }
  tell([is === 'no' ? t('su_isOut', { n: s.name }) : did ? t('su_isIn', { n: s.name }) : t(d.files ? 'su_same' : 'su_nothing', { n: s.name }), did, ...why].filter(Boolean).join(' '));
}
// Mods that were already in: maybe the originals can be found without taking them out.
async function giveSwitch(s) {
  const d = await job(() => call('GiveSwitch', s.name));
  if (!d) return;
  if (d.switch) { sel = d.name; f.q = ''; f.show = 'all'; paint(); }
  tell(d.switch ? s.name + ': ' + t('su_canSwitch') : t(d.clash ? 'su_noClash' : 'su_noOrig', { n: files(d.missing) }));
}
async function forgetSetup(s) {
  if (await dialog(t('su_forgetT', { n: s.name }), h('p', null, t(s.files ? 'su_forgetIn' : 'su_forgetOut')), [[t('cancel'), null], [t('su_forget'), true, 'danger']])) job(() => call('ForgetSetup', s.name));
}
const broken = (s) => s.damage.missing + s.damage.changed;
const setupState = (s) => (s.open ? t('su_isOpen') : s.part ? t('su_part') : s.switch ? (s.stale ? t('su_stale') : t(s.on ? 'su_swOn' : 'su_swOff')) : !s.files ? t('su_off') : broken(s) ? t('su_broken', { n: files(broken(s)) }) : t('su_on', { n: files(s.files) }));
function setupNotice() {
  const s = S.setups.find((x) => x.open);
  return s ? [note('hand', t('su_wait', { n: s.name }), btn('main', 'check', t('su_done'), () => endSetup(s)))] : [];
}
function setupList() {
  return S.setups.length > 0 && h('section.loose', null, h('h2', null, t('su_list')), h('p.dim', null, t('su_listText')),
    S.setups.map((s) => h('.plain.setup', null, h('.txt', null, h('h3', null, s.name), h('.small', null, s.files > 0 && h('.lamp' + (broken(s) || s.stale || s.part ? '.warn' : '.on')), setupState(s))),
      !s.open && !s.switch && s.files > 0 && !s.dirty && !broken(s) && btn('main', null, t('su_give'), () => giveSwitch(s)),
      s.open ? btn('main', 'check', t('su_done'), () => endSetup(s)) : btn('', 'external-link', t('su_open'), () => openSetup(s.name)),
      btn('quiet', 'folder-open', h('span.sr', null, t('folder') + ': ' + s.name), () => call('SetupFolder', s.name), { title: t('folder') }),
      !s.open && !s.switch && btn('quiet', 'trash-2', h('span.sr', null, t('su_forget') + ': ' + s.name), () => forgetSetup(s), { title: t('su_forget') }))));
}

// ---------- «My hangar» of the website ----------
/** Mods of the hangar that were not here when its link was opened; the ones that have come since no longer count. */
const want = new Set(JSON.parse(localStorage.getItem('want') || '[]'));
const canInstall = (e) => (e.install === 'saved-games' || e.install === 'main-folder') && !e.upcoming && !e.paused;
const here = () => new Set([...S.mods.filter((m) => m.page).map((m) => m.page.id), ...S.setups.filter((s) => s.files).map((s) => s.catalog)]);
function missing() {
  const have = here();
  for (const id of want) if (have.has(id)) want.delete(id);
  localStorage.setItem('want', JSON.stringify([...want]));
  return cat.filter((e) => want.has(e.id));
}
async function hangar() {
  const n = here().size;
  const link = h('input', { type: 'text', id: 'hg', placeholder: 'https://modhangar.com/es/hangar/#h=…', spellcheck: 'false' });
  const wrong = h('p.small', { role: 'alert' });
  const read = async (end) => {
    const l = await call('ReadHangar', link.value).catch((e) => { wrong.textContent = errText(e); link.focus(); });
    if (l) end(l);
  };
  const r = await dialog(t('hg'), (end) => [
    h('div', null, h('h3', null, t('hg_out')), h('p.dim', { style: 'margin:4px 0 12px' }, n ? t(n === 1 ? 'hg_out1' : 'hg_outText', { n }) : t('hg_outNone')), n > 0 && btn('main', 'external-link', t('hg_send'), () => end('send'))),
    h('div', { style: 'margin-top:22px' }, h('h3', null, t('hg_in')), h('p.dim', { style: 'margin:4px 0 12px' }, t('hg_inText')),
      h('.field', null, h('label', { for: 'hg' }, t('hg_link')), h('div', { style: 'display:flex;gap:10px' }, link, btn('', null, t('hg_read'), () => read(end)))), wrong)], [[t('close'), null]]);
  if (r === 'send') return job(() => call('SendHangar'), t('hg_sent'));
  if (r) return arrived(r);
}
async function arrived(list) {
  const have = here();
  const known = list.map((x) => cat.find((e) => e.id === x.id)).filter(Boolean);
  if (list.length === 1 && known.length) return offer(known[0]);
  const got = known.filter((e) => have.has(e.id)), left = known.filter((e) => !have.has(e.id));
  const auto = left.filter((e) => canInstall(e) && e.direct), out = left.filter((e) => canInstall(e) && !e.direct && !e.installer), no = left.filter((e) => !canInstall(e)), own = left.filter((e) => canInstall(e) && e.installer);
  if (!known.length) return tell(t(list.length === 1 ? 'hg_unknown' : 'hg_empty'));
  if (!auto.length && !out.length && !own.length) return tell(t('hg_all') + (no.length ? ' ' + t('hg_no') + ' ' + no.map((e) => e.name).join(', ') + '.' : ''));
  const off = new Set();
  const part = (l, text) => l.length > 0 && h('div', { style: 'margin-bottom:18px' }, h('p', { style: 'margin-bottom:8px' }, text), h('.pickrows', null, l.map((e) => h('label.pickrow', null, h('span', { style: 'display:flex;gap:10px;align-items:center' }, h('input', { type: 'checkbox', checked: true, onchange: (ev) => (ev.target.checked ? off.delete(e.id) : off.add(e.id)) }), e.name), h('span.small', null, e.author)))));
  const go = await dialog(t('hg_got'), [h('p.dim', { style: 'margin-bottom:16px' }, t('hg_count', { n: known.length, m: got.length })),
    part(auto, t('hg_auto')), part(out, t('hg_outs')), part(own, t('hg_own')), no.length > 0 && h('p.small', null, t('hg_no') + ' ' + no.map((e) => e.name).join(', ') + '.')], [[t('cancel'), null], [t('hg_go'), true, 'main']]);
  if (!go) return;
  const on = (e) => !off.has(e.id);
  for (const e of [...auto, ...out, ...own].filter(on)) want.add(e.id);
  view = 'mods';
  missing();
  paint();
  add(auto.filter(on).map((entry) => ({ entry })));
}
/** The website has opened the app with a hangar: it waits until nothing else is half way. */
async function lookAtLink() {
  if (!S?.config.ready || !cat.length) return;
  if (document.querySelector('dialog') || working || flow) { setTimeout(lookAtLink, 700); return; }
  const l = await call('TakeLink');
  if (l) arrived(await call('ReadHangar', l));
}
on('hangar', lookAtLink);

function viewProfiles() {
  const name = h('input', { type: 'text', id: 'pr', placeholder: t('pr_ph'), maxlength: '60' });
  const save = async () => {
    const n = name.value.trim();
    if (!n) { name.focus(); return; }
    if (S.profiles.some((p) => p.name.toLowerCase() === n.toLowerCase()) && !(await dialog(t('pr_over'), h('p', null, t('pr_overText', { n })), [[t('cancel'), null], [t('pr_over'), true, 'main']]))) return;
    job(() => call('SaveProfile', n));
  };
  return h('main.wide', null, h('div', null, h('h1', null, t('profiles')), h('p.dim', { style: 'margin:8px 0 24px' }, t('pr_text')),
    h('.field', null, h('label', { for: 'pr' }, t('pr_name')), h('div', { style: 'display:flex;gap:10px' }, name, btn('main', 'save', t('pr_save') + ' (' + onCount() + ')', save))),
    h('.dirs', null, S.profiles.length ? S.profiles.map((p) => {
      const using = p.inUse;
      const use = () => job(() => call('ApplyProfile', p.name), (miss) => t('pr_done', { n: p.name }) + (miss.length ? '. ' + t('pr_missing', { x: miss.join(', ') }) : ''));
      return h('.dir', null, h('h3', null, p.name, h('span.small.num', null, '  ' + modsN(p.mods.length) + (p.skinsOff ? ', ' + t(p.skinsOff === 1 ? 'pr_skin1' : 'pr_skins', { n: skinsN(p.skinsOff) }) : ''))),
        h('.p', null, p.mods.map((x) => title(byName(x) || { name: x })).join(', ') || t('pr_none')),
        h('.acts', { style: 'flex-wrap:nowrap' }, using ? h('span', { style: 'display:flex;align-items:center;gap:8px;padding:0 10px' }, h('.lamp.on'), t('pr_using'))
          : btn('', null, t('pr_use'), use),
          btn('', 'plane-takeoff', t('fly'), async () => { if (using || await use()) fly(); }, { disabled: !!S.running, 'aria-label': t('flyWith', { n: p.name }) }),
          btn('quiet', 'trash-2', h('span.sr', null, t('del') + ' ' + p.name), () => job(() => call('DeleteProfile', p.name)))));
    }) : h('p.dim', null, t('pr_empty')))));
}

const fly = () => job(() => call('Fly'), t('flying'));

// ---------- what fails ----------
const when = (d) => new Date(d).toLocaleString(lang, { day: 'numeric', month: 'long', hour: '2-digit', minute: '2-digit' });
const huntName = (x) => (x.startsWith('@') ? x.split('/').pop() : title(byName(x) || { name: x }));

function viewTrouble() {
  return h('main.wide', { 'data-scroll': 'trouble' }, h('.trouble', null, h('h1', null, t('tr_title')),
    S.running && !S.hunt && note('triangle-alert', t('tr_running')), S.hunt ? hunt(S.hunt) : [report(), h('section', null, h('h2', null, t('hu_title')), h('p.dim', null, t('hu_text')), h('p.dim', null, t('hu_text2')),
      h('.acts', null, btn('main', 'search', t('hu_start'), startHunt, { disabled: !!S.running || !(onCount() + S.loose.length) })))]));
}
async function startHunt() {
  const n = onCount() + S.loose.length;
  if (await dialog(t('hu_title'), [h('p', null, t('hu_ask', { n: modsN(n), k: Math.ceil(Math.log2(n)) + 2 })), S.loose.length > 0 && h('p', null, t('hu_askLoose', { x: S.loose.map((l) => l.name).join(', ') }))], [[t('cancel'), null], [t('hu_start'), true, 'main']])) job(() => call('HuntStart'));
}

function report() {
  if (!L) return h('p.dim', { role: 'status' }, t('b_wait'));
  const r = L.report;
  if (r.empty) return h('p.dim', null, t('tr_noLog'));
  const cause = r.cause ? 'tr_' + r.cause : r.ended ? 'tr_fine' : 'tr_open';
  const mod = r.suspects.find((s) => s.reasons.some((x) => x.kind === 'crash'));
  return [h('section', null,
    h('.field', { style: 'max-width:420px' }, h('label', { for: 'log' }, t('tr_which')), h('select', { id: 'log', onchange: (e) => { f.log = e.target.value; load().catch((x) => tell(errText(x))); } },
      L.list.map((x) => h('option', { value: x.id, selected: x.id === r.id }, when(x.at) + (x.crashed ? ', ' + t('tr_crashed') : ''))))),
    h('.verdict', null, icon(r.cause ? 'triangle-alert' : 'check'), h('div', null, h('h2', null, t(cause, { x: mod ? suspectName(mod) : r.module })), h('p.dim', null, t(cause + 'T', { x: r.module })),
      r.dcs && h('p.small.num', null, 'DCS ' + r.dcs))),
    r.crash.length > 0 && raw(r.crash)),
  h('section', null, h('h2', null, t('tr_mods')), h('p.dim', null, t(r.suspects.length ? 'tr_modsText' : 'tr_noMods')),
    r.suspects.length > 0 && h('ul.suspects', null, r.suspects.map(suspect)))];
}
const raw = (lines) => h('details', null, h('summary', null, t('tr_raw')), h('pre.selectable', null, lines.join('\n')));
const suspectName = (s) => (s.mod ? title(byName(s.mod) || { name: s.mod }) : s.name);
function suspect(s) {
  const m = s.mod && byName(s.mod), loose = S.loose.find((l) => l.path === s.path);
  return h('li.suspect', null,
    h('.sh', null, h('h3', null, suspectName(s)), h('span.lv' + (s.level > 1 ? '.hot' : ''), null, t('tr_l' + s.level))),
    s.reasons.map((r) => [h('p', null, t('tr_' + r.kind + 'Why') + (r.count > 1 ? ' ' + t('tr_times', { n: n2(r.count) }) : '')), raw(r.lines)]),
    h('.acts', null, m && m.on && btn('', null, t('turnOff', { n: '' }).trim(), () => toggle(m), { 'aria-label': t('turnOff', { n: title(m) }) }),
      m && btn('quiet', null, t('tr_see'), () => { sel = m.name; f.q = ''; f.show = 'all'; go('mods'); }),
      m?.page && btn('quiet', 'external-link', t('page'), () => call('OpenURL', m.page.page[lang])),
      loose && btn('', 'library', t('bring'), () => job(() => call('Adopt', loose.path), (n) => t('d_brought', { n })), { title: t('tr_bring') }),
      !s.mod && s.on && btn('quiet', 'folder-open', t('folder'), () => call('OpenSaved', s.path)),
      !s.on && h('span.small', null, t('tr_notNow'))));
}

function hunt(x) {
  const names = (l) => h('ul.names', null, l.map((n) => h('li', null, huntName(n), n.startsWith('@') && h('span.small', null, ' ' + t('sk_hand').toLowerCase()))));
  const end = (out, cls, label) => btn(cls, null, t(label), () => job(() => call('HuntEnd', out), t('hu_back')), { disabled: !!S.running });
  const one = x.suspects.length === 1 ? huntName(x.suspects[0]) : '';
  if (x.phase === 'done') return h('section.hunt', null, h('h2', null, t('hu_' + x.result, { n: one })), h('p', null, t('hu_' + x.result + 'T', { n: one })),
    x.result !== 'others' && x.suspects[0].startsWith('@') && h('p.dim', null, t('hu_looseOut')),
    h('.acts', null, x.result === 'others' ? end(false, 'main', 'hu_all') : [end(true, 'main', 'hu_out'), end(false, '', 'hu_all')]));
  if (!x.ready) return h('section.hunt', null, h('h2', null, t('hu_cut')), h('p', null, t('hu_cutT')), h('.acts', null, btn('main', 'refresh-cw', t('hu_retry'), () => job(() => call('HuntRetry')), { disabled: !!S.running }), end(false, 'quiet', 'hu_stop')));
  return h('section.hunt', null, h('p.small.num', null, t('hu_step', { n: x.tries + 1 }) + '. ' + t(x.left === 1 ? 'hu_left1' : 'hu_left', { n: x.left })),
    h('h2', null, t('hu_p_' + x.phase, { n: one })), x.phase === 'halves' && [h('p.dim', null, t('hu_with')), names(x.testing)],
    h('ol', null, h('li', null, t('hu_1')), h('li', null, t('hu_2')), h('li', null, t('hu_3'))),
    h('.acts', null, btn('main', 'plane-takeoff', t('hu_open'), fly, { disabled: !!S.running })),
    h('.ask', null, h('h3', null, t(S.running ? 'hu_close' : 'hu_q')), x.crashed && h('p.dim', null, t('hu_sawCrash')),
      h('.acts', null, btn('', 'triangle-alert', t('hu_yes'), () => job(() => call('HuntAnswer', true)), { disabled: !!S.running }), btn('', 'check', t('hu_no'), () => job(() => call('HuntAnswer', false)), { disabled: !!S.running }))),
    h('div', null, end(false, 'quiet', 'hu_stop')));
}

function dirRow(label, hint, path, change, open) {
  return h('.dir', null, h('h3', null, label), h('.p' + (path ? '.selectable' : '.no'), null, path || t('s_find')), h('.small', null, hint),
    h('.acts', { style: 'flex-wrap:nowrap' }, open && path && btn('quiet', 'folder-open', t('s_open'), () => call('OpenFolder', open)), change && btn('', null, t('s_change'), change)));
}
const langPick = (cb) => h('.seg', { role: 'group', 'aria-label': t('s_lang') }, [['es', 'Español'], ['en', 'English']].map(([k, n]) => h('button', { type: 'button', lang: k, 'aria-pressed': String(lang === k), onclick: () => cb(k) }, n)));

const tool = (name, text, label, fn) => h('.dir', null, h('h3', null, name), h('.p', null, text), h('.acts', null, btn('', null, label, fn)));
/** The licences of the pieces by other people inside the program. */
async function others() {
  const text = await (await fetch('licences.txt')).text();
  dialog(t('ab_others'), h('pre.licences', { tabindex: '0' }, text), [[t('close'), null, 'main']]);
}
function viewSettings() {
  const c = S.config;
  const set = (patch) => job(() => call('SetConfig', { ...c, ...patch }), t('s_savedOk'));
  const pick = (key, label) => async () => { const p = await call('PickFolder', t(label), c[key]); if (p && p !== c[key]) set({ [key]: p }); };
  const row = (key, label, hint) => dirRow(t(label), hint ? t(hint) : '', c[key], pick(key, label), '@' + key.replace('Dir', ''));
  return h('main.wide', null, h('div', null, h('h1', null, t('settings')), onCount() > 0 && h('p.dim', { style: 'margin-top:8px' }, t('s_locked')),
    h('.dirs', null, row('savedDir', 's_saved', 's_savedHint'), row('mainDir', 's_main', 's_mainHint'), row('libSaved', 's_libSaved'), row('libMain', 's_libMain'), row('backupDir', 's_backup', 's_backupHint'),
      dirRow(t('s_down'), '', c.downloads, pick('downloads', 's_down'))),
    h('.dirs', null, tool(t('sp_title'), t('sp_hint'), t('sp_see'), space), tool(t('ov_title'), t('ov_hint'), t('ov_btn'), fromOvGME)),
    h('.field', null, h('span.lbl', null, t('s_lang')), h('div', null, langPick((k) => { lang = k; set({ lang: k }); }))),
    h('label.check', { style: 'margin-top:28px' }, h('input', { type: 'checkbox', checked: !c.noLinks, onchange: (e) => set({ noLinks: !e.target.checked }) }), h('span', null, t('hg_links'), h('.small', null, t('hg_linksHint')))),
    h('.dirs', null, up ? tool(t('ap_title'), t('ap_new', { v: up.version, o: S.version }), t('ap_do'), () => updateApp(false)) : tool(t('ap_title'), t('ap_have', { v: S.version }), t('ap_look'), askForUpdate)),
    h('label.check', null, h('input', { type: 'checkbox', checked: c.autoUpdate, onchange: (e) => set({ autoUpdate: e.target.checked }) }), h('span', null, t('ap_auto'), h('.small', null, t('ap_autoHint')))),
    h('label.check', { style: 'margin-top:14px' }, h('input', { type: 'checkbox', checked: risingShown(), onchange: (e) => { keep('risingGone', e.target.checked ? [] : [8e15]); paint(); } }), h('span', null, t('ri_show'), h('.small', null, t('ri_showHint')))),
    h('h2', { style: 'margin-top:36px' }, t('cl_title')),
    h('.checks', null, [['noTray', 1, 'cl_min'], ['closeTray', 0, 'cl_close'], ['noNotices', 1, 'cl_news', 'cl_newsHint'], ['atLogin', 0, 'cl_login', 'cl_loginHint']].map(([k, not, label, hint]) =>
      [h('label.check', null, h('input', { type: 'checkbox', checked: !!not !== !!c[k], onchange: (e) => set({ [k]: !!not !== e.target.checked }) }), h('span', null, t(label), hint && h('.small', null, t(hint)))),
        k === 'noNotices' && S.muted && !c.noNotices && note('triangle-alert', t('cl_muted'), btn('', null, t('cl_mutedDo'), () => call('NoticeSettings')))])),
    h('section', { style: 'margin-top:36px;padding-bottom:12px' }, h('h2', null, t('ab_title')), h('p', { style: 'margin-top:10px' }, t('ab_by', { v: S.version })), h('p.small', { style: 'margin-top:6px;max-width:68ch' }, t('ab_licence')), h('p.small', { style: 'margin-top:6px;max-width:68ch' }, t('ab_mods')),
      h('div', { style: 'display:flex;gap:10px;margin-top:14px' }, btn('', 'external-link', 'modhangar.com', () => web('https://modhangar.com/' + (lang === 'es' ? 'es/' : ''))), btn('', null, t('ab_others'), others)),
      h('p.small', { style: 'margin-top:18px;max-width:68ch' }, t('ab_tipText')), h('div', { style: 'margin-top:8px' }, btn('quiet', 'coffee', t('ab_tip'), () => call('OpenURL', 'https://ko-fi.com/modhangar'))))));
}

// ---------- first start ----------
let W;
async function welcome() {
  const d = await call('Detect');
  lang = S.config.lang || (navigator.language.startsWith('es') ? 'es' : 'en');
  const eq = (a, b) => a && b && a.toLowerCase().replace(/[\\/]+$/, '') === b.toLowerCase().replace(/[\\/]+$/, '');
  W = { d, saved: d.saved[0] || '', main: d.main[0] || '', lib: d.library, ov: d.ovgme.length > 0, eq };
  paintWelcome();
}
function paintWelcome() {
  const { d } = W;
  document.documentElement.lang = lang;
  const pick = (key, label) => async () => { const p = await call('PickFolder', t(label), W[key]); if (p) { W[key] = p; paintWelcome(); } };
  const ovS = d.ovgme.find((o) => W.eq(o.root, W.saved)), ovM = d.ovgme.find((o) => W.eq(o.root, W.main));
  const active = d.ovgme.reduce((n, o) => n + o.on.length, 0);
  const sep = W.lib.includes('\\') ? '\\' : '/';
  const start = () => job(() => call('SetConfig', {
    savedDir: W.saved, mainDir: W.main, downloads: d.downloads, lang, ready: true,
    libSaved: (W.ov && ovS?.mods) || W.lib + sep + 'Saved Games', libMain: (W.ov && ovM?.mods) || W.lib + sep + 'DCS World', backupDir: W.lib + sep + 'Backups',
  })).then(async (ok) => { if (ok) { cat = await call('Catalog'); refreshQuietly(); lookAtLink(); } });
  $('#app').replaceChildren(h('main.welcome', { style: 'grid-row:1/-1' }, h('div', null,
    h('div', { style: 'display:flex;justify-content:space-between;align-items:flex-start' }, brand(), langPick((k) => { lang = k; paintWelcome(); })),
    h('h1', null, t('w_title')), h('p.dim', null, t(W.saved ? 'w_text' : 'w_noSaved')),
    h('.dirs', null, dirRow(t('s_saved'), t('s_savedHint'), W.saved, pick('saved', 's_saved')), dirRow(t('s_main'), t('s_mainHint'), W.main, pick('main', 's_main')), dirRow(t('s_lib'), t('s_libHint'), W.lib, pick('lib', 's_lib')),
      (ovS || ovM) && h('.dir', { style: 'display:block' }, h('h3', null, t('w_ov')), h('p.dim', { style: 'margin:4px 0 10px' }, t('w_ovText')),
        h('label.check', null, h('input', { type: 'checkbox', checked: W.ov, onchange: (e) => { W.ov = e.target.checked; } }), h('span', null, t('w_ovUse'), [ovS, ovM].filter(Boolean).map((o) => h('.small', null, o.mods)))),
        active > 0 && h('p.small', { style: 'margin-top:10px' }, t('w_ovOn', { n: modsN(active) })))),
    btn('main', null, t('w_go'), start, { disabled: !W.saved, style: 'min-height:44px;padding-inline:28px;font-size:16px' }))));
}

// ---------- painting ----------
function go(v) {
  view = v;
  paint();
  if (v === 'skins' || v === 'trouble') load().catch((e) => tell(errText(e)));
}
const views = { mods: viewMods, skins: viewSkins, profiles: viewProfiles, trouble: viewTrouble, settings: viewSettings };
// Never draw between pressing and releasing: the button under the pointer would be a new one, and the click would be lost.
let held = false, owed = false;
addEventListener('pointerdown', () => { held = true; }, true);
for (const n of ['pointerup', 'pointercancel', 'blur']) addEventListener(n, (e) => (n !== 'blur' || e.target === window) && setTimeout(() => { held = false; if (owed) paint(); }), true);
// What the pane that scrolls on its own is about: if that changes, it starts from the top.
const side = () => (view === 'mods' ? sel : '');
function paint() {
  owed = held;
  if (held) return;
  if (!S.config.ready) return paintWelcome();
  lang = S.config.lang || lang;
  document.documentElement.lang = lang;
  const app = $('#app');
  // The whole view is drawn again; what the player was doing (scroll, focus, cursor) stays.
  const keep = Object.fromEntries([...app.querySelectorAll('[data-scroll]')].map((e) => [e.dataset.scroll, e.scrollTop]));
  const sameSide = app.dataset.side === view + side();
  const a = document.activeElement;
  const key = a?.dataset?.key, cur = key && [a.selectionStart, a.selectionEnd];
  const path = !key && a && app.contains(a) && [a.getAttribute('aria-label') || a.textContent, a.className];
  const nUp = S.mods.filter((m) => m.update === 'new').length;
  app.replaceChildren(
    h('header.top', null, brand(), h('nav.tabs', null, Object.keys(views).map((v) => h('button', { type: 'button', 'aria-current': v === view && 'page', onclick: () => go(v) }, t(v))), h('button.out', { type: 'button', title: t('seeCatalog'), onclick: searchWeb }, t('searchWeb'), icon('external-link'))),
      h('.dcs.num', null, h('.lamp' + (S.running ? '.warn' : S.dcs ? '.on' : '')), S.dcs ? 'DCS ' + S.dcs : t('s_main') + ': ' + t('s_find').toLowerCase()),
      S.dcs && btn('fly', 'plane-takeoff', t('fly'), fly, { disabled: !!S.running, title: t('flyHint') })),
    views[view]());
  app.dataset.side = view + side();
  for (const e of app.querySelectorAll('[data-scroll]')) if (e.dataset.scroll !== 'side' || sameSide) e.scrollTop = keep[e.dataset.scroll] || 0;
  if (key) { const i = app.querySelector(`[data-key=${key}]`); if (i) { i.focus(); i.setSelectionRange(...cur); } }
  else if (path) [...app.querySelectorAll('button,input')].find((e) => (e.getAttribute('aria-label') || e.textContent) === path[0] && e.className.split(' ')[0] === path[1].split(' ')[0])?.focus({ preventScroll: true });
}

// ---------- a new version of this program ----------
let up = null;
async function lookForUpdate() { try { up = await call('CheckUpdate'); } catch { /* the next time */ } }
const updateApp = (alone) => (pending().length ? tell(t('ap_queue')) : job(() => call('UpdateApp', alone)));
async function askForUpdate() {
  const ok = await job(async () => { up = await call('CheckUpdate'); });
  if (!ok) return;
  paint();
  if (!up) toast(t('ap_none', { v: S.version }));
}

async function refreshQuietly() {
  await lookForUpdate();
  try { await call('RefreshCatalog'); cat = await call('Catalog'); if (!working) { await load(); paint(); } } catch { /* no connection: yesterday's will do */ }
}

// ---------- dropping files ----------
const drop = $('#drop');
let over = 0;
const ready = () => S?.config.ready;
addEventListener('dragenter', (e) => { e.preventDefault(); if (ready() && !over++) { drop.replaceChildren(icon('package-open'), t('drop')); drop.hidden = false; } });
addEventListener('dragleave', () => { if (over && !--over) drop.hidden = true; });
addEventListener('dragover', (e) => e.preventDefault());
addEventListener('drop', (e) => { e.preventDefault(); over = 0; drop.hidden = true; });
function dropped(files) { over = 0; drop.hidden = true; if (ready() && files?.length) add([...files].map((file) => ({ file }))); }
if (wails) window.runtime.OnFileDrop((x, y, files) => dropped(files), false); else window.devDrop = dropped;
addEventListener('contextmenu', (e) => { if (!e.target.closest('input,.selectable')) e.preventDefault(); });
addEventListener('keydown', (e) => { if (e.ctrlKey && e.key === 'f') { e.preventDefault(); $('[data-key]')?.focus(); } });

// Coming back from DCS or from Explorer: look again.
let looked = 0;
// The program looks every hour, also with the window put away.
let news = false;
async function takeNews() {
  if (!S?.config.ready) return;
  if (!idle()) { news = true; return; }
  news = false;
  await lookForUpdate();
  try { cat = await call('Catalog'); await load(); paint(); } catch { /* the next time */ }
}
on('news', takeNews);
setInterval(() => { if (news) takeNews(); }, 5e3);
on('notice', () => { if (S?.config.ready && !document.querySelector('dialog')) go('mods'); });
addEventListener('focus', () => { if (S?.config.ready && !working && Date.now() - looked > 4000) { looked = Date.now(); load().catch(() => {}); } });

(async () => {
  S = await call('State');
  if (S.fatal) { $('#app').replaceChildren(h('main.welcome', null, h('div', null, brand(), h('p.selectable', null, errText(S.fatal))))); return; }
  recovered = S.recovered;
  if (!S.config.ready) { await welcome(); return; }
  cat = await call('Catalog');
  await load();
  refreshQuietly().then(() => { if (up && S.config.autoUpdate && idle()) updateApp(true); });
  lookAtLink();
})();
