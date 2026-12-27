'use strict';

{
  const statusEl = document.getElementById('status');
  const alertEl = document.getElementById('alert');
  let lastMessage = '';
  let statusTimer;

  function show(el, message) {
    // VoiceOver skips a message that is identical to the last one, so make a
    // repeated message differ by an invisible character.
    if (message === lastMessage) message += '\u00a0';
    lastMessage = message;
    clearTimeout(statusTimer);
    statusEl.textContent = '';
    alertEl.textContent = '';
    el.textContent = message;
  }

  document.addEventListener('htmx:beforeRequest', () => {
    alertEl.textContent = '';
  });
  for (const type of ['htmx:responseError', 'htmx:sendError', 'htmx:timeout']) {
    document.addEventListener(type, () => show(alertEl, "Couldn't save your vote. Try again."));
  }

  // The clipboard only exists on HTTPS and localhost.
  if (navigator.clipboard) {
    for (const button of document.querySelectorAll('[data-copy-link]')) {
      button.hidden = false;
      button.addEventListener('click', async () => {
        try {
          await navigator.clipboard.writeText(new URL(button.dataset.copyLink, location.href).href);
          show(statusEl, 'Link copied.');
          statusTimer = setTimeout(() => { statusEl.textContent = ''; }, 4000);
        } catch {
          show(alertEl, "Couldn't copy the link.");
        }
      });
    }
  }
}
