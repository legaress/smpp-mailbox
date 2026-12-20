// This IIFE runs synchronously (this script is loaded without "defer"),
// before first paint, so a remembered dark/light choice applies
// immediately instead of flashing the default theme first.
(function () {
  try {
    var saved = localStorage.getItem('smpp-sandbox-theme');
    if (saved) document.documentElement.setAttribute('data-theme', saved);
  } catch (e) {}
})();

// Registered on 'alpine:init' (fired right before Alpine scans the DOM)
// so it works regardless of script load order relative to alpine.min.js.
// Exposes theme state as an Alpine store so the toggle button -- and
// anything else on the page -- can react to it declaratively via
// $store.theme, instead of imperative DOM/localStorage calls scattered
// around onclick handlers.
document.addEventListener('alpine:init', function () {
  Alpine.store('theme', {
    value: document.documentElement.getAttribute('data-theme') ||
      (window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light'),
    toggle() {
      this.value = this.value === 'dark' ? 'light' : 'dark';
      document.documentElement.setAttribute('data-theme', this.value);
      try { localStorage.setItem('smpp-sandbox-theme', this.value); } catch (e) {}
    },
  });
});
