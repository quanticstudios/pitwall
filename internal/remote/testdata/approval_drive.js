(async () => {
  const out = {};
  const wait = (ms) => new Promise((r) => setTimeout(r, ms));
  const feed = (tab) => event('event: tabs\ndata: ' + JSON.stringify([tab]));
  const btnLabels = () => [...asks.querySelectorAll('button')].map((b) => b.textContent);
  const btn = (label) => [...asks.querySelectorAll('button')].find((b) => b.textContent === label);
  try {
    await wait(200);
    // 1. No always option: only Allow and Deny.
    feed({ pane: 'p1', tab: 'worker', agent: 'claude', state: 'pending-approval', label: 'Approval', detail: 'Bash: go test', at: '41', answer: true });
    out.noAlways = btnLabels();

    // 2. Prompt with always option (arriving on the same at): Allow, Deny, Always allow.
    feed({ pane: 'p1', tab: 'worker', agent: 'claude', state: 'pending-approval', label: 'Approval', detail: 'Bash: go test', at: '41', answer: true, buttons: ['Allow always'] });
    out.withAlways = btnLabels();
    btn('Always allow').click();
    await wait(150);

    // 3. Guarded/blocked approval keeps Always allow disabled.
    feed({ pane: 'p1', tab: 'worker', agent: 'claude', state: 'pending-approval', label: 'Approval', detail: 'Bash: git push', at: '42', answer: true, allowBlocked: 'blocked by guard', buttons: ['Allow always'] });
    out.blockedLabels = btnLabels();
    const blockedAlways = btn('Always allow');
    out.blockedDisabled = !!blockedAlways && blockedAlways.disabled;
    if (blockedAlways) blockedAlways.click();
    await wait(150);
  } catch (e) {
    out.error = String((e && e.stack) || e);
  }
  await fetch('/result', { method: 'POST', body: JSON.stringify(out) });
})();
