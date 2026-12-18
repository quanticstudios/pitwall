(() => {
  const out = {};
  (async () => {
    const wait = (ms) => new Promise((r) => setTimeout(r, ms));
    try {
      await wait(300);
      let streams = 0;
      const real = window.fetch;
      window.fetch = (url, o) => {
        if (String(url).includes('/api/stream')) { streams++; return Promise.reject(new TypeError('Failed to fetch')); }
        return real(url, o);
      };
      connect();
      await wait(50);
      const bar = document.querySelector('#home .offline');
      out.shown = !bar.hidden;
      out.text = bar.textContent;
      const b = bar.querySelector('button');
      out.button = b ? b.textContent : '';
      const before = streams;
      if (b) b.click();
      await wait(50);
      out.retried = streams - before;
      window.fetch = real;
    } catch (e) {
      out.error = String((e && e.stack) || e);
    }
    await fetch('/result', { method: 'POST', body: JSON.stringify(out) });
  })();
})();
