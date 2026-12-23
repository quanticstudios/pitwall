(async () => {
  const out = {};
  try {
    const tab = (pane, state, label, seen) => ({ pane, tab: pane, agent: 'claude', state, label, send: true, seen });
    event('event: tabs\ndata: ' + JSON.stringify([
      tab('new', 'completed', 'Done'), tab('read', 'completed', 'Done', true), tab('pr', 'pr-open', 'PR open', true), tab('busy', 'working', 'Working'),
    ]));
    out.rows = [...document.querySelectorAll('#list .row')].map((r) => {
      const p = r.querySelector('.pill');
      return r.querySelector('.title').textContent + ':' + (p ? p.textContent : '');
    });
  } catch (e) {
    out.error = String((e && e.stack) || e);
  }
  await fetch('/result', { method: 'POST', body: JSON.stringify(out) });
})();
