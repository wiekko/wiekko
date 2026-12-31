// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

// copyCommand copies what a button carries in data-copy: a CLI command
// (UR-172) or an invitation link (DF-183). The Clipboard API needs a
// secure context and permission; without them a hidden text field and
// execCommand still copy, and failing that the command is selected so
// the user can copy it with their keyboard.
function copyCommand(button) {
  var label = button.querySelector('[data-copy-label]');
  var text = button.dataset.copy;
  function show(msg) {
    label.textContent = msg;
    setTimeout(function() { label.textContent = 'Copy'; }, 2000);
  }
  function fallback() {
    var area = document.createElement('textarea');
    area.value = text;
    area.setAttribute('readonly', '');
    area.style.position = 'fixed';
    area.style.opacity = '0';
    document.body.appendChild(area);
    area.select();
    var ok = false;
    try { ok = document.execCommand('copy'); } catch (e) {}
    document.body.removeChild(area);
    if (ok) { show('Copied'); return; }
    var range = document.createRange();
    range.selectNodeContents(button.parentElement.querySelector('code'));
    var sel = window.getSelection();
    sel.removeAllRanges();
    sel.addRange(range);
    show('Selected');
  }
  if (navigator.clipboard && window.isSecureContext) {
    navigator.clipboard.writeText(text).then(function() { show('Copied'); }, fallback);
  } else {
    fallback();
  }
}
