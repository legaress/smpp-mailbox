// Registered as an Alpine.store, not Alpine.data: the nav bar (search
// input, pager) and the messages view live as siblings under the app
// shell now (see app.js/app.html), not inside one shared x-data
// component, so both need to reach this state via the globally
// accessible $store.inbox rather than a locally-scoped x-data. A store
// also means this keeps running continuously -- the refresh() polling
// loop, the unread count, the favicon badge -- even while the MO view
// is the one showing, instead of being torn down on "navigation" away
// from the inbox (there's no real navigation anymore; see app.js).
//
// Loaded WITHOUT "defer": alpine.min.js calls Alpine.start() (which
// fires 'alpine:init', then walks the DOM) essentially as soon as it
// finishes loading, so a *deferred* copy of this file would still be
// queued behind it in the browser's defer list and would miss that
// event, leaving Alpine.store() calls registered inside it unregistered
// when Alpine needs them.
document.addEventListener('alpine:init', () => {
  Alpine.store('inbox', {
    messages: [],
    query: '',
    detailId: null,
    loaded: false,
    toast: null,
    seenIds: new Set(),
    now: Date.now(),
    page: 1,
    pageSize: 20,
    // Read/unread is purely a per-browser viewing convenience (not
    // server state -- the outbox doesn't know or care who's looked at
    // what), so it's tracked in localStorage.
    readIds: new Set(JSON.parse(localStorage.getItem('smpp-sandbox-read-ids') || '[]')),

    _pollTimer: null,

    init() {
      this.refresh();
      this.startPolling();
      // The clock tick (for timeAgo()) is cheap and purely local, so it
      // keeps running regardless of tab visibility; only the network
      // polling below pauses, since that's the part actually worth not
      // doing while nobody's looking at a background tab.
      setInterval(() => { this.now = Date.now(); }, 1000);
      document.addEventListener('visibilitychange', () => {
        if (document.hidden) {
          this.stopPolling();
        } else {
          this.refresh();
          this.startPolling();
        }
      });
      this.updateFavicon();
    },
    startPolling() {
      if (this._pollTimer) return;
      this._pollTimer = setInterval(() => this.refresh(), 2000);
    },
    stopPolling() {
      clearInterval(this._pollTimer);
      this._pollTimer = null;
    },
    async refresh() {
      try {
        const res = await fetch('/api/messages');
        const data = (await res.json()) || [];
        this.messages = data.map(m => ({ ...m, _isNew: !this.seenIds.has(m.id) }));
        this.seenIds = new Set(data.map(m => m.id));
      } catch (e) {
        this.messages = [];
      }
      this.loaded = true;
      if (this.page > this.totalPages) this.page = this.totalPages;
      this.updateFavicon();
    },
    async clear() {
      await fetch('/api/messages', { method: 'DELETE' });
      this.seenIds = new Set();
      this.readIds = new Set();
      localStorage.removeItem('smpp-sandbox-read-ids');
      this.page = 1;
      this.detailId = null;
      await this.refresh();
      this.notify('Messages cleared');
    },
    notify(msg) {
      this.toast = msg;
      clearTimeout(this._toastTimer);
      this._toastTimer = setTimeout(() => { this.toast = null; }, 2000);
    },
    get filtered() {
      const q = this.query.trim().toLowerCase();
      if (!q) return this.messages;
      return this.messages.filter(m => [m.system_id, m.source, m.dest, m.text].some(v => (v || '').toLowerCase().includes(q)));
    },
    get totalPages() {
      return Math.max(1, Math.ceil(this.filtered.length / this.pageSize));
    },
    get paginated() {
      const start = (this.page - 1) * this.pageSize;
      return this.filtered.slice(start, start + this.pageSize);
    },
    get countLabel() {
      if (!this.messages.length) return '';
      return this.query.trim()
        ? this.filtered.length + ' of ' + this.messages.length + ' messages'
        : this.messages.length + ' message' + (this.messages.length === 1 ? '' : 's');
    },
    get unreadCount() {
      return this.messages.filter(m => !this.readIds.has(m.id)).length;
    },
    get counts() {
      const c = { unread: 0, total: this.messages.length, delivered: 0, pending: 0, issue: 0 };
      for (const m of this.messages) {
        if (!this.readIds.has(m.id)) c.unread++;
        if (m.rejected || m.dlr_status === 'undeliverable') c.issue++;
        else if (m.dlr_status === 'delivered') c.delivered++;
        else if (m.dlr_status === 'pending') c.pending++;
      }
      return c;
    },
    // The detail view reads live from `messages` (by id) rather than
    // holding on to the object it was opened with, so it keeps
    // reflecting e.g. a DLR status flipping from pending to delivered
    // while the user is looking at it.
    get detailMsg() {
      return this.messages.find(m => m.id === this.detailId) || null;
    },
    isUnread(m) {
      return !this.readIds.has(m.id);
    },
    markRead(m) {
      if (!this.readIds.has(m.id)) {
        this.readIds.add(m.id);
        localStorage.setItem('smpp-sandbox-read-ids', JSON.stringify([...this.readIds]));
        this.updateFavicon();
      }
    },
    statusInfo(m) {
      if (m.rejected) return { label: 'REJECTED', cls: 'rejected' };
      if (m.dlr_status === 'delivered') return { label: 'DELIVERED', cls: 'delivered' };
      if (m.dlr_status === 'undeliverable') return { label: 'UNDELIVERABLE', cls: 'undeliverable' };
      if (m.dlr_status === 'pending') return { label: 'DLR PENDING', cls: 'pending' };
      return { label: 'SENT', cls: 'sent' };
    },
    timeAgo(iso) {
      void this.now; // read so Alpine's reactivity re-evaluates this every tick
      const seconds = Math.max(0, Math.round((Date.now() - new Date(iso).getTime()) / 1000));
      if (seconds < 5) return 'just now';
      if (seconds < 60) return seconds + 's ago';
      if (seconds < 3600) return Math.floor(seconds / 60) + 'm ago';
      if (seconds < 86400) return Math.floor(seconds / 3600) + 'h ago';
      return new Date(iso).toLocaleDateString();
    },
    fullTime(iso) {
      return new Date(iso).toLocaleString();
    },
    prevPage() {
      if (this.page > 1) this.page--;
    },
    nextPage() {
      if (this.page < this.totalPages) this.page++;
    },
    showDetail(m) {
      this.detailId = m.id;
      this.markRead(m);
      this.focusHeading('.detail h2');
    },
    closeDetail() {
      this.detailId = null;
      this.focusHeading('[data-view="messages"] .page-header h1');
    },
    // Opening/closing the detail view swaps what's on screen the same
    // way a route change would, so move focus the same way app.js does
    // for the messages/MO switch -- otherwise a keyboard/screen-reader
    // user gets no indication the content under them just changed.
    focusHeading(selector) {
      // Alpine.nextTick alone isn't enough when the target is inside an
      // x-if (the detail <h2>, mounted/unmounted on open/close): the DOM
      // insertion can land a tick later than nextTick's callback runs.
      // requestAnimationFrame, chained after it, reliably lands after
      // that insertion has actually happened.
      Alpine.nextTick(() => requestAnimationFrame(() => {
        const heading = document.querySelector(selector);
        if (heading) {
          heading.setAttribute('tabindex', '-1');
          heading.focus({ preventScroll: true });
        }
      }));
    },
    // Mirrors Mailpit: an unread count in the tab title, and a red
    // badge drawn over the envelope favicon -- both computed from
    // the same per-browser readIds set, no server round trip needed.
    // Runs continuously regardless of which view is showing (see the
    // module comment above), so the badge/title never go stale or
    // revert just because the MO view is the one on screen.
    updateFavicon() {
      const count = this.unreadCount;
      document.title = (count > 0 ? '(' + (count > 99 ? '99+' : count) + ') ' : '') + 'SMPP Sandbox';
      try {
        // The icon's shape has exactly one source of truth: web.go's
        // FAVICON_DATA_URI, rendered server-side into the <link>'s
        // initial href. Load *that* into an Image and draw it, rather
        // than duplicating its path data here -- captured once, before
        // this function's own badge-drawing ever overwrites the href
        // below, and cached on the store so later calls (the badge
        // changing on markRead/refresh) reuse the same pristine source
        // instead of re-reading an already-badged href.
        if (!this._faviconImg) {
          this._faviconImg = new Image();
          this._faviconImg.src = document.getElementById('favicon').href;
        }
        if (!this._faviconImg.complete) {
          this._faviconImg.onload = () => this.updateFavicon();
          return;
        }
        const canvas = document.createElement('canvas');
        canvas.width = 64;
        canvas.height = 64;
        const ctx = canvas.getContext('2d');
        ctx.drawImage(this._faviconImg, 0, 0, 64, 64);
        if (count > 0) {
          ctx.beginPath();
          ctx.arc(47, 17, 17, 0, Math.PI * 2);
          ctx.fillStyle = '#d9534f';
          ctx.fill();
          ctx.fillStyle = '#fff';
          ctx.font = 'bold 20px sans-serif';
          ctx.textAlign = 'center';
          ctx.textBaseline = 'middle';
          ctx.fillText(count > 9 ? '9+' : String(count), 47, 18);
        }
        const link = document.getElementById('favicon');
        if (link) link.href = canvas.toDataURL('image/png');
      } catch (e) {
        // canvas/toDataURL can be blocked (strict CSP, some privacy
        // modes) -- the favicon just stays as-is, not worth surfacing.
      }
    },
  });
});
