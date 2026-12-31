(() => {
  const $ = (s, r = document) => r.querySelector(s), $$ = (s, r = document) => [...r.querySelectorAll(s)];
  $$('[data-toggle]').forEach(b => b.onclick = () => document.getElementById(b.dataset.toggle).classList.toggle('open'));
  $$('[data-submit]').forEach(s => s.onchange = () => s.form.submit());
  $$('[data-print]').forEach(b => b.onclick = () => print());
  const sent = new WeakMap();
  document.addEventListener('submit', e => {
    const b = e.submitter, f = e.target; if (b && b.dataset.confirm && !confirm(b.dataset.confirm)) return e.preventDefault();
    if (e.defaultPrevented || f.getAttribute('method') !== 'post') return;
    const what = [b?.getAttribute('formaction') || f.getAttribute('action'), ...[...new FormData(f)].map(([k, v]) => k + '=' + (v.name ?? v)), b?.name, b?.value].join('\n');
    if (sent.get(f) === what) return e.preventDefault(); // a double click sends the same form only once
    setTimeout(() => { if (!e.defaultPrevented) { sent.set(f, what); setTimeout(() => sent.delete(f), 10000); } });
  });
  const links = $$('aside nav a').filter(a => location.pathname === a.pathname || (!['/app', '/admin'].includes(a.pathname) && location.pathname.startsWith(a.pathname + '/')));
  if (links.length) links.at(-1).classList.add('on');
  if (document.body.classList.contains('app')) {
    const es = new EventSource('/app/live'); window.live = es;
    addEventListener('pagehide', () => es.close()); addEventListener('pageshow', e => { if (e.persisted) location.reload(); });
    es.addEventListener('notification', e => {
      const d = JSON.parse(e.data), u = $('#unread'); u.hidden = false; u.textContent = +(u.textContent || 0) + 1;
      const t = document.createElement('a'); t.className = 'toast'; t.textContent = d.title; t.href = d.href || '/app/notifications'; document.body.append(t); setTimeout(() => t.remove(), 6000);
    });
  }
})();
(() => {
  const $ = (s, r = document) => r.querySelector(s), $$ = (s, r = document) => [...r.querySelectorAll(s)];
  if (!document.body.classList.contains('app')) return;
  const el = (t, c, x) => { const e = document.createElement(t); if (c) e.className = c; if (x !== undefined) e.textContent = x; return e; };
  const post = (u, d) => fetch(u, { method: 'POST', body: d instanceof Blob ? d : new URLSearchParams(d) });
  const clock = ms => { const t = Math.max(0, Math.floor(ms / 1000)), p = n => String(n).padStart(2, '0'); return t >= 3600 ? `${Math.floor(t / 3600)}:${p(Math.floor(t / 60) % 60)}:${p(t % 60)}` : `${Math.floor(t / 60)}:${p(t % 60)}`; };
  const talk = $('#talk'), id = talk && +talk.dataset.id, base = '/app/talks/' + id;

  // the red sign: on every page while a device records or a microphone is on in any tab
  const sign = $('#onair'), title = document.title; let mics = 0, devices = [];
  const channel = 'BroadcastChannel' in window ? new BroadcastChannel('aforesaid') : null;
  const show = () => {
    const other = Date.now() - mics < 4000, dev = devices.filter(d => d.id !== id)[0], on = other || dev;
    if (sign) { sign.hidden = !on; sign.href = dev && !other ? '/app/talks/' + dev.id : mics.href || '/app/talks'; sign.textContent = other ? 'The microphone is on in another tab' : dev ? (dev.device || 'A device') + ' is recording' : ''; }
  };
  if (channel) channel.onmessage = e => { if (e.data === 'on') mics = Date.now(); else mics = 0; show(); };
  const now = () => fetch('/app/now').then(r => r.json()).then(d => { devices = d.open.filter(t => t.source === 'device' && t.state === 'live'); show(); }).catch(() => {});
  now(); setInterval(show, 1500); if (window.live) live.addEventListener('talk', now);

  // listen page
  const panes = $$('[data-pane]');
  if (panes.length) {
    const pick = w => { panes.forEach(p => p.hidden = p.dataset.pane !== w); $$('[data-way]').forEach(b => b.setAttribute('aria-selected', b.dataset.way === w)); };
    $$('[data-way]').forEach(b => b.onclick = () => pick(b.dataset.way)); pick((location.hash || '#type').slice(1));
    if (!$$('[data-pane]').some(p => !p.hidden)) pick('type');
    const ann = $('#ann'), said = () => { const o = ann.selectedOptions[0]; $('#anntext').textContent = o && o.dataset.text || 'Say who records, why, and that everyone may object.'; $('#showann').href = o && +o.value ? '/app/announcements/' + o.value : '/app/announcements'; };
    ann.onchange = said; said(); $('#speak').onclick = () => say($('#anntext').textContent, ann.selectedOptions[0] && ann.selectedOptions[0].dataset.lang);
    if (!(window.SpeechRecognition || window.webkitSpeechRecognition)) { const r = $('#browserway input'); r.disabled = true; r.checked = false; $('#nobrowser').hidden = false; }
  }
  const say = (text, lang) => { if (!window.speechSynthesis) return alert('This browser cannot read aloud.'); speechSynthesis.cancel(); const u = new SpeechSynthesisUtterance(text); if (lang) u.lang = lang; speechSynthesis.speak(u); };
  const aloud = $('#speakthis'); if (aloud) aloud.onclick = () => say($('#signtext').textContent, aloud.dataset.lang);

  // sound: 16 kHz, cut at short breaks so that words stay whole
  const RATE = 16000, FRAME = 480;
  const wav = s => { const b = new DataView(new ArrayBuffer(44 + s.length * 2)), w = (o, t) => { for (let i = 0; i < t.length; i++) b.setUint8(o + i, t.charCodeAt(i)); }; w(0, 'RIFF'); b.setUint32(4, 36 + s.length * 2, true); w(8, 'WAVEfmt '); b.setUint32(16, 16, true); b.setUint16(20, 1, true); b.setUint16(22, 1, true); b.setUint32(24, RATE, true); b.setUint32(28, RATE * 2, true); b.setUint16(32, 2, true); b.setUint16(34, 16, true); w(36, 'data'); b.setUint32(40, s.length * 2, true); s.forEach((v, i) => b.setInt16(44 + i * 2, Math.max(-1, Math.min(1, v)) * 32767, true)); return new Blob([b], { type: 'audio/wav' }); };
  const cutter = out => { let buf = [], rest = [], peak = 0, still = 0, loud = false, done = 0;
    const flush = () => { if (!buf.length) return; const at = done / RATE * 1000; done += buf.length; if (loud) out(Float32Array.from(buf), at); buf = []; still = 0; loud = false; };
    return { feed(x) { for (const v of x) { rest.push(v); if (rest.length < FRAME) continue; let sum = 0; for (const r of rest) sum += r * r; const l = Math.sqrt(sum / FRAME); peak = Math.max(peak * .995, l); if (l >= .0025) loud = true; still = l < Math.max(.0025, peak * .12) ? still + 30 : 0; for (const r of rest) buf.push(r); rest = []; const ms = buf.length / 16; if (ms >= 1800 && still >= 480 || ms >= 15000) flush(); } }, flush() { for (const r of rest) buf.push(r); rest = []; flush(); }, drop() { done += buf.length; buf = []; rest = []; still = 0; loud = false; } }; };
  const answer = async r => { let d = {}; try { d = await r.json(); } catch {} if (!r.ok) throw Object.assign(new Error(d.error || 'The server answered with status ' + r.status), { status: r.status }); return d; };

  // an uploaded recording is converted here and sent in pieces
  const file = $('#file');
  if (file && (window.OfflineAudioContext || window.webkitOfflineAudioContext)) file.form.onsubmit = async e => {
    e.preventDefault(); const f = file.files[0], p = $('#progress'), form = file.form, b = $('button', form); if (!f) return; b.disabled = true;
    try {
      if (f.size > 200e6) throw new Error('The file is larger than 200 MB.');
      p.textContent = 'Reading the file…'; const a = await new OfflineAudioContext(1, 1, RATE).decodeAudioData(await f.arrayBuffer()).catch(() => { throw new Error('This browser cannot read the file.'); });
      if (a.duration > 1800) throw new Error('The recording is longer than 30 minutes.');
      const mono = new Float32Array(a.length); for (let c = 0; c < a.numberOfChannels; c++) { const d = a.getChannelData(c); for (let i = 0; i < d.length; i++) mono[i] += d[i] / a.numberOfChannels; }
      const pieces = [], c = cutter((s, at) => pieces.push([s, at])); c.feed(mono); c.flush(); if (!pieces.length) throw new Error('Nobody speaks in this recording.');
      const d = { way: 'upload', answer: 'json', title: f.name.replace(/\.[^.]+$/, '') }; if ($('[name=keep]', form)?.checked) { d.keep = 1; d.days = $('[name=days]', form).value; }
      const r = await post('/app/talks', d); if (r.redirected) return location.assign(r.url); const t = (await answer(r)).talk;
      for (let i = 0; i < pieces.length; i++) { p.textContent = `Turning into text: ${i + 1} of ${pieces.length}`; await answer(await post(`/app/talks/${t}/audio?at=${Math.round(pieces[i][1])}`, wav(pieces[i][0]))); }
      await post(`/app/talks/${t}/end`, {}); location.assign('/app/talks/' + t);
    } catch (x) { p.textContent = x.message; b.disabled = false; }
  };

  // edited entries show a save button, and text fields grow with their text
  $$('.find textarea').forEach(t => { const fit = () => { t.style.height = 'auto'; t.style.height = t.scrollHeight + 'px'; }; fit(); t.addEventListener('input', fit); });
  $$('form.edit').forEach(f => f.addEventListener('input', () => { const s = $('.saver', f); if (s) s.hidden = false; }));

  if (!talk) return;
  const script = $('#script'), air = $('#air'), note = $('#micnote'), hearing = $('#hearing'), sayForm = $('#say');
  let state = talk.dataset.state, mic = null, last = Math.max(0, ...$$('li', script).map(l => +l.dataset.id));
  const started = Date.now() - +talk.dataset.running, timer = $('#timer'); if (timer && talk.dataset.source !== 'upload') setInterval(() => { timer.textContent = clock(Date.now() - started); }, 500);
  const speaker = () => { const r = $('[name=speaker]:checked', sayForm || document); return r ? r.value : 1; };
  const row = s => { const li = el('li', (s.fresh ? 'fresh' : '') + (s.kind === 'gap' ? ' gap' : '')); li.id = 's' + s.id; li.dataset.id = s.id; li.dataset.speaker = s.speaker; const w = el('span', 'who sp' + s.speaker, s.fresh ? s.who : ''), b = el('button', 'fixit'); b.type = 'button'; b.setAttribute('aria-label', 'Change this sentence'); b.innerHTML = '<svg class="i" viewBox="0 0 24 24" aria-hidden="true"><path d="M5 12h.1M12 12h.1M19 12h.1"/></svg>'; li.append(w, el('time', '', s.clock), el('p', '', s.text), b); return li; };
  const atEnd = () => innerHeight + scrollY > document.documentElement.scrollHeight - 220;
  let loading = Promise.resolve();
  const load = all => loading = loading.then(async () => {
    const r = await fetch(`${base}/since?after=${all ? 0 : last}`); if (!r.ok) return; const d = await r.json(), stay = atEnd();
    if (all) { script.replaceChildren(); last = 0; }
    for (const s of d.sentences) { if (document.getElementById('s' + s.id)) continue; const p = script.lastElementChild; s.fresh = !p || +p.dataset.speaker !== s.speaker; script.append(row(s)); last = Math.max(last, s.id); }
    if (d.sentences.length) { const n = $('#nothing'); if (n) n.remove(); if (stay) scrollTo({ top: document.documentElement.scrollHeight }); }
    if (d.state !== state) { state = d.state; if (mic) stop('The conversation is ' + (state === 'paused' ? 'paused.' : 'over.')); location.reload(); }
  }).catch(() => {});
  if (window.live) live.addEventListener('talk', e => {
    const d = JSON.parse(e.data); if (d.talk !== id) return;
    if (d.what === 'sentence') load(false); else if (d.what === 'forgot') load(true); else if (d.what === 'removed') { if (mic) stop(''); location.assign('/app/talks'); }
    else if (mic) load(false); else if (!document.activeElement || !document.activeElement.closest('form.edit,#fix,#say,.person') || !document.activeElement.value) location.reload();
  });
  if (talk.dataset.card === 'waiting' || talk.dataset.card === 'working') setInterval(() => location.reload(), 4000);

  // microphone
  const on = v => { air.classList.toggle('on', v); $('#airtext').textContent = v ? 'Recording' : 'Microphone is off'; document.title = (v ? '● Recording · ' : '') + title; if (!v && channel) channel.postMessage('off'); };
  const button = $('#mic'); let beat;
  const stop = why => { const m = mic; mic = null; clearInterval(beat); on(false); hearing.hidden = true; note.textContent = why || ''; if (button) button.textContent = 'Switch the microphone on'; return m ? m.stop() : Promise.resolve(); };
  const service = async () => {
    if (!navigator.mediaDevices) throw new Error('The browser gives access to the microphone only over HTTPS or on localhost.');
    const stream = await navigator.mediaDevices.getUserMedia({ audio: { echoCancellation: true, noiseSuppression: true } }).catch(() => { throw new Error('The browser did not allow the microphone.'); });
    const ac = new AudioContext({ sampleRate: RATE }); await ac.audioWorklet.addModule('/static/pcm.js'); await ac.resume();
    let queue = Promise.resolve(), open = 0, who = speaker(), gen = 0;
    const c = cutter(s => { const w = who, g = gen, b = wav(s); who = speaker(); open++; hearing.hidden = false; hearing.textContent = 'Turning speech into text…'; queue = queue.then(async () => { if (g === gen) try { await answer(await post(`${base}/audio?speaker=${w}`, b)); } catch (x) { if (x.status === 409) load(false); else note.textContent = x.message; if ([409, 429, 503].includes(x.status) && mic) stop(x.message); } open--; if (!open) hearing.hidden = true; }); });
    const src = ac.createMediaStreamSource(stream), node = new AudioWorkletNode(ac, 'pcm'); node.port.onmessage = e => { if (mic) c.feed(e.data); }; src.connect(node); node.connect(ac.destination);
    $$('[name=speaker]').forEach(r => r.addEventListener('change', () => { c.flush(); who = speaker(); }));
    stream.getTracks().forEach(t => t.onended = () => { if (mic) stop('The microphone was disconnected.'); });
    return { drop() { gen++; c.drop(); }, stop() { c.flush(); stream.getTracks().forEach(t => t.stop()); ac.close(); return queue; } };
  };
  const browser = async () => {
    const R = window.SpeechRecognition || window.webkitSpeechRecognition; if (!R) throw new Error('This browser has no speech recognition.');
    const r = new R(); r.continuous = true; r.interimResults = true; r.lang = navigator.language; let run = true, since = Date.now(), queue = Promise.resolve(), skip = false;
    r.onresult = e => { let part = ''; for (let i = e.resultIndex; i < e.results.length; i++) { const t = e.results[i][0].transcript; if (!e.results[i].isFinal) { part += t; continue; } if (skip) { skip = false; continue; } const ms = Date.now() - since, w = speaker(); since = Date.now(); if (t.trim()) queue = queue.then(async () => { try { await answer(await post(base + '/say', { answer: 'json', way: 'browser', text: t, speaker: w, ms })); } catch (x) { note.textContent = x.message; } }); } hearing.hidden = !part; hearing.textContent = part; };
    r.onspeechstart = () => { since = Date.now(); };
    r.onerror = e => { if (['not-allowed', 'service-not-allowed', 'audio-capture', 'language-not-supported', 'network'].includes(e.error)) { run = false; stop({ 'not-allowed': 'The browser did not allow the microphone.', network: 'The recognition of the browser needs its maker’s server, which could not be reached.' }[e.error] || 'The browser cannot recognise speech here.'); } };
    r.onend = () => { if (run && mic) r.start(); }; r.start();
    return { drop() { skip = true; hearing.hidden = true; }, stop() { run = false; return new Promise(done => { const t = setTimeout(done, 1500); r.addEventListener('end', () => { clearTimeout(t); done(); }); r.stop(); }).then(() => queue); } };
  };
  if (button) button.onclick = async () => {
    if (mic) return stop('The microphone is off. The conversation is still open.');
    button.disabled = true; note.textContent = '';
    try { mic = await (button.dataset.kind === 'browser' ? browser() : service()); on(true); button.textContent = 'Switch the microphone off'; const b = () => channel && channel.postMessage('on'); b(); beat = setInterval(b, 1500); } catch (x) { note.textContent = x.message; }
    button.disabled = false;
  };
  addEventListener('pagehide', () => { if (mic) stop(''); });
  for (const n of ['pause', 'end']) { const b = $('#' + n); if (b) b.form.addEventListener('submit', async e => { if (!mic) return; e.preventDefault(); await stop('Finishing the last sentence…'); b.form.submit(); }); }
  const forget = $('#forget'); if (forget) forget.form.addEventListener('submit', async e => { e.preventDefault(); if (!confirm('Delete the last five minutes with everything from them?')) return; if (mic) mic.drop(); const r = await fetch(forget.form.action, { method: 'POST' }); note.textContent = r.ok ? 'The last five minutes are gone.' : 'That did not work. Please try again.'; load(true); });

  // typing
  if (sayForm) {
    const t = $('textarea', sayForm);
    sayForm.onsubmit = async e => { e.preventDefault(); const text = t.value.trim(); if (!text) return; t.value = ''; try { await answer(await post(base + '/say', { answer: 'json', text, speaker: speaker() })); note.textContent = ''; load(false); } catch (x) { t.value = text; note.textContent = x.message; if (x.status === 409) load(false); } t.focus(); };
    t.onkeydown = e => { if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) { e.preventDefault(); sayForm.requestSubmit(); } };
    addEventListener('keydown', e => { if (e.altKey && e.code.startsWith('Digit')) { const r = $$('[name=speaker]', sayForm)[+e.code.slice(5) - 1]; if (r) { e.preventDefault(); r.checked = true; r.dispatchEvent(new Event('change')); } } });
    $('#addwho').onclick = async () => { const name = prompt('Name of the person'); if (!name || !name.trim()) return; try { const d = await answer(await post(base + '/speakers', { answer: 'json', label: 0, name })); const l = el('label'), r = el('input'); r.type = 'radio'; r.name = 'speaker'; r.value = d.label; r.checked = true; l.append(r, el('span', 'sp' + d.label, name.trim())); $('#addwho').before(l); r.dispatchEvent(new Event('change')); } catch (x) { note.textContent = x.message; } };
  }

  // change one sentence
  const fix = $('#fix');
  script.addEventListener('click', e => { const b = e.target.closest('.fixit'); if (!b) return; const li = b.closest('li'); fix.action = `${base}/sentences/${li.dataset.id}`; const p = $('p', li).cloneNode(true); $$('small', p).forEach(s => s.remove()); $('textarea', fix).value = p.textContent.trim(); $('select', fix).value = li.dataset.speaker; fix.hidden = false; li.append(fix); $('textarea', fix).focus(); });
  $('#unfix').onclick = () => { fix.hidden = true; $('.scriptside').append(fix); };
})();
