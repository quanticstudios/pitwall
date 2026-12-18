(() => {
  const out = {};
  (async () => {
    const wait = (ms) => new Promise((r) => setTimeout(r, ms));
    try {
      await wait(300);
      const b = $('unpair').querySelector('button');
      out.shown = !$('unpair').hidden;
      out.label = b.textContent;
      const sent = [];
      const real = window.fetch;
      window.fetch = (url, o) => {
        if (String(url).includes('/api/unpair')) { sent.push(o && o.method); return Promise.resolve(new Response('{}', { status: 200 })); }
        return real(url, o);
      };
      b.click();
      out.armed = b.textContent;
      out.afterOne = sent.length;
      b.click();
      await wait(100);
      window.fetch = real;
      out.sent = sent;
      out.token = localStorage.getItem('pitwall-token');
      out.hidden = $('unpair').hidden;
      out.message = $('list').textContent;
    } catch (e) {
      out.error = String((e && e.stack) || e);
    }
    await fetch('/result', { method: 'POST', body: JSON.stringify(out) });
  })();
})();
