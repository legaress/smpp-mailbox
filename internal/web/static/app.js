// The shell around both views (messages/mo). Loaded WITHOUT "defer" --
// see messages.js for why that matters with this vendored Alpine build.
//
// Switching views used to mean a real navigation between "/" and "/mo"
// (two separate server-rendered pages), which visibly reloaded the
// document: a flash, the nav briefly resizing, and the canvas-drawn
// favicon badge (only ever drawn in memory, by messages.js) reverting to
// its default until the new page's JS ran again. Now there's one
// document; "view" just toggles which half of it is shown, and the real
// "/" <-> "/mo" URLs are kept in sync with history.pushState purely for
// bookmarking/back-forward, not because a navigation actually happens.
document.addEventListener('alpine:init', () => {
  Alpine.data('appShell', () => ({
    view: location.pathname === '/mo' ? 'mo' : 'messages',
    statusOpen: false,
    statusData: null,
    statusError: null,
    init() {
      window.addEventListener('popstate', () => {
        this.view = location.pathname === '/mo' ? 'mo' : 'messages';
        this.focusView(this.view);
      });
    },
    // /api/status is read-only and barely changes between opens, so this
    // fetches on demand rather than joining the inbox store's continuous
    // refresh() polling loop -- there's nothing here worth polling for.
    async openStatus() {
      this.statusOpen = true;
      this.statusError = null;
      Alpine.nextTick(() => {
        const heading = document.getElementById('statusHeading');
        if (heading) heading.focus({ preventScroll: true });
      });
      try {
        const res = await fetch('/api/status');
        if (!res.ok) throw new Error('HTTP ' + res.status);
        this.statusData = await res.json();
      } catch (e) {
        this.statusError = 'Could not load status: ' + e.message;
      }
    },
    closeStatus() {
      this.statusOpen = false;
    },
    // A nav link keeps a real href (so opening in a new tab, reloading,
    // or a no-JS fallback all still work); a plain click just swaps the
    // view and updates the URL instead of triggering a real navigation.
    go(e, view, path) {
      if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button === 1) return;
      e.preventDefault();
      if (this.view !== view) {
        this.view = view;
        history.pushState({}, '', path);
        this.focusView(view);
      }
    },
    // A view switch is a route change in everything but name, and a
    // screen reader user gets no other signal that the content under
    // them just changed -- moving focus to the new view's heading
    // (temporarily focusable via tabindex="-1") is the same pattern
    // SPA routers use for this.
    focusView(view) {
      Alpine.nextTick(() => {
        const heading = document.querySelector(`[data-view="${view}"] h1`);
        if (heading) {
          heading.setAttribute('tabindex', '-1');
          heading.focus({ preventScroll: true });
        }
      });
    },
    // Global keyboard shortcuts, the same two every similar inbox-style
    // tool (Mailpit, Gmail, GitHub...) supports: "/" focuses search,
    // Escape backs out of whatever's "open" (the message detail here).
    // Ignored while the user is actually typing in a field, Escape
    // excepted (leaving an input via Escape is itself normal).
    onKeydown(e) {
      const typing = ['input', 'textarea', 'select'].includes((e.target.tagName || '').toLowerCase());
      if (e.key === 'Escape') {
        if (this.statusOpen) {
          this.closeStatus();
          e.preventDefault();
        } else if (Alpine.store('inbox').detailMsg) {
          Alpine.store('inbox').closeDetail();
          e.preventDefault();
        }
        return;
      }
      if (e.key === '/' && !typing) {
        e.preventDefault();
        if (this.view !== 'messages' || Alpine.store('inbox').detailMsg) {
          this.view = 'messages';
          Alpine.store('inbox').closeDetail();
          history.pushState({}, '', '/');
        }
        Alpine.nextTick(() => {
          const input = document.querySelector('.nav-center input[type="search"]');
          if (input) input.focus();
        });
      }
    },
  }));
});
