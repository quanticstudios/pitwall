(() => {
  const out = {};
  (async () => {
    const wait = (ms) => new Promise((r) => setTimeout(r, ms));
    try {
      await wait(200);
      unpaired('');
      const form = list.querySelector('form'), input = form.querySelector('input'), go = form.querySelector('button');
      let answer = null, release;
      const real = window.fetch;
      window.fetch = (url, o) => {
        if (String(url).includes('/api/pair')) return new Promise((r) => { release = () => r(answer); });
        return real(url, o);
      };
      input.value = 'abcd 2345';
      form.requestSubmit();
      out.busy = go.disabled;
      out.busyLabel = go.textContent;
      answer = new Response('this pairing code is wrong, used or expired; pair again', { status: 401 });
      release();
      await wait(50);
      const form2 = list.querySelector('form');
      out.sameForm = form2 === form;
      out.kept = input.value;
      out.focused = document.activeElement === input;
      out.enabled = !go.disabled;
      out.note = (list.querySelector('.note.bad') || {}).textContent || '';
      answer = new Response('too many failed attempts; try again in a minute', { status: 429 });
      form.requestSubmit();
      release();
      await wait(50);
      out.limited = go.disabled;
      out.limitNote = (list.querySelector('.note.bad') || {}).textContent || '';
      window.fetch = real;
    } catch (e) {
      out.error = String((e && e.stack) || e);
    }
    await fetch('/result', { method: 'POST', body: JSON.stringify(out) });
  })();
})();
