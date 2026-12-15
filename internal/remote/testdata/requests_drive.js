(async () => {
  const results = [];
  const feed = (tabs) => event('event: tabs\ndata: ' + JSON.stringify(tabs));
  const form = {pane: 'a', state: 'working', send: true, inbox: [{kind: 'form', text: 'Choose a release'}]};
  const error = {pane: 'b', state: 'error', send: true};
  try {
    feed([error]);
    results.push(document.title);
    feed([form, error]);
    results.push(document.title, list.querySelector('.needs .ask')?.textContent);
    offline(true);
    results.push(document.title, list.querySelectorAll('.needs').length);
    feed([form, error]);
    results.push(document.title);
    openChat('a', false);
    results.push(asks.textContent.includes('Choose a release'));
    feed([{...form, inbox:[{kind:'approval', pane:'other', text:'Run tests?'}]}, error]);
    await asks.querySelector('button').onclick();
    results.push(asks.textContent.includes('Opened on desktop.'));
    offline(true);
    text.value = 'unsent';
    composer.requestSubmit();
    results.push(text.value);
    feed([form, error]);
    showList();
    openChat('b', false);
    results.push(text.value);
    openChat('a', false);
    results.push(text.value);
    feed([{pane:'a', state:'completed', inbox:[{kind:'ci'}]}, {pane:'b', state:'plan-ready'}]);
    results.push(document.title);
  } catch (error) {
    results.push(String(error));
  }
  await fetch('/result', {method:'POST',body: JSON.stringify(results)});
})();
