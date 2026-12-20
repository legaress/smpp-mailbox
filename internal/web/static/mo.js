// Loaded WITHOUT "defer" -- see messages.js for why.
//
// The page no longer round-trips through a server-rendered <select> and
// a form POST+redirect (that was a real page reload per submission, the
// same "feels broken" problem the view-switching itself had). The
// available system IDs are now fetched client-side and kept fresh by
// polling, and sending goes through fetch('/api/mo') with the result
// shown inline -- no navigation at all.
document.addEventListener('alpine:init', () => {
  Alpine.data('moApp', () => ({
    systemIds: [],
    systemId: '',
    sender: '',
    recipient: '',
    text: '',
    sending: false,
    result: null, // { ok: bool, msg: string }
    _pollTimer: null,

    init() {
      this.refreshSystemIds();
      this.startPolling();
      document.addEventListener('visibilitychange', () => {
        if (document.hidden) {
          clearInterval(this._pollTimer);
          this._pollTimer = null;
        } else {
          this.refreshSystemIds();
          this.startPolling();
        }
      });
    },
    startPolling() {
      if (this._pollTimer) return;
      this._pollTimer = setInterval(() => this.refreshSystemIds(), 2000);
    },
    async refreshSystemIds() {
      try {
        const res = await fetch('/api/mo');
        const data = await res.json();
        this.systemIds = data.system_ids || [];
        if (!this.systemIds.includes(this.systemId)) {
          this.systemId = this.systemIds[0] || '';
        }
      } catch (e) {
        this.systemIds = [];
      }
    },
    async send() {
      if (this.sending || !this.systemId) return;
      this.sending = true;
      this.result = null;
      try {
        const res = await fetch('/api/mo', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({
            sender: this.sender,
            recipient: this.recipient,
            message: this.text,
            system_id: this.systemId,
          }),
        });
        const data = await res.json();
        if (data.ok) {
          this.result = { ok: true, msg: 'MO message sent' };
          this.text = '';
        } else {
          this.result = { ok: false, msg: data.error || 'Failed to send' };
        }
      } catch (e) {
        this.result = { ok: false, msg: 'Request failed' };
      } finally {
        this.sending = false;
      }
    },
  }));
});
