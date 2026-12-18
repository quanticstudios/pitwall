(() => {
  const feed = (tab) => event('event: tabs\ndata: ' + JSON.stringify([Object.assign({ pane: 'c', tab: 'pickers', state: 'completed', send: true }, tab)]));
  const sheetRows = (id) => $(id).hidden ? null : [...$(id).querySelectorAll('.btn')].map((b) => b.textContent + (b.classList.contains('on') ? '*' : ''));
  const open = () => {
    pick.click();
    return { pick: pick.hidden ? null : pick.textContent, models: sheetRows('models'), efforts: sheetRows('efforts'), modes: sheetRows('modes'), note: $('mnote').textContent };
  };
  const out = {};
  (async () => {
    const wait = (ms) => new Promise((r) => setTimeout(r, ms));
    try {
      await wait(200);
      feed({ agent: 'claude', picker: true, models: ['opus', 'sonnet'], efforts: ['low', 'high'], effort: 'high', modes: ['default', 'acceptEdits', 'plan'], mode: 'plan' });
      out.claude = open();
      const sent = [];
      const real = window.fetch;
      window.fetch = (url, o) => { if (String(url).includes('/api/command')) sent.push(JSON.parse(o.body)); return real(url, o); };
      [...$('modes').querySelectorAll('.btn')].find((b) => b.textContent === 'Accept edits').click();
      await wait(50);
      window.fetch = real;
      out.sent = sent;
      $('mclose').click();
      feed({ agent: 'codex', efforts: ['medium', 'xhigh'], effort: 'xhigh', modes: ['read-only', 'full-access'] });
      out.codex = open();
      $('mclose').click();
      feed({ agent: 'claude' });
      out.none = pick.hidden;
    } catch (e) {
      out.error = String((e && e.stack) || e);
    }
    await fetch('/result', { method: 'POST', body: JSON.stringify(out) });
  })();
})();
