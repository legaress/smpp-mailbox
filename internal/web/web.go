package web

import (
	"encoding/json"
	"fmt"
	"html/template"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"sync"

	"github.com/legaress/smpp-sandbox"
)

// FAVICON_DATA_URI is a tiny inline speech-bubble SVG (U+1F4AC), percent-
// encoded so it doesn't depend on the document's assumed charset. No
// separate asset file needed -- keeps the zero-dependency, single-binary
// story intact (and works unmodified under the distroless image, which
// has no static files besides the binary).
const FAVICON_DATA_URI = `data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 100 100'%3E%3Ctext y='.9em' font-size='90'%3E%F0%9F%92%AC%3C/text%3E%3C/svg%3E`

// COMMON_STYLE defines the shared look as CSS custom properties, so both
// pages pick up the OS-level dark/light preference automatically
// (@media prefers-color-scheme) and can also be flipped by hand via the
// nav bar's toggle button, which just sets data-theme on <html> and
// remembers it in localStorage (a per-browser UI preference, not data
// this server needs back).
const COMMON_STYLE = `
:root {
  --bg: #f0f0f0;
  --surface: #ffffff;
  --text: #394045;
  --muted: #657c89;
  --border: #e5e5e5;
  --accent: #3585f7;
  --accent-contrast: #ffffff;
  --row-hover: #f5f8fc;
  --new-highlight: #fff6cc;
  --danger: #d9534f;
}
@media (prefers-color-scheme: dark) {
  :root:not([data-theme="light"]) {
    --bg: #14171a;
    --surface: #1e2227;
    --text: #e4e7eb;
    --muted: #93a1ab;
    --border: #2c3138;
    --accent: #5b9dff;
    --accent-contrast: #0b0f14;
    --row-hover: #262b31;
    --new-highlight: #3a3312;
    --danger: #e0645f;
  }
}
:root[data-theme="dark"] {
  --bg: #14171a;
  --surface: #1e2227;
  --text: #e4e7eb;
  --muted: #93a1ab;
  --border: #2c3138;
  --accent: #5b9dff;
  --accent-contrast: #0b0f14;
  --row-hover: #262b31;
  --new-highlight: #3a3312;
  --danger: #e0645f;
}
* { box-sizing: border-box; }
html, body {
  padding: 0;
  margin: 0;
  font-size: 16px;
  font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif;
  background: var(--bg);
  color: var(--text);
}
nav {
  display: flex;
  align-items: center;
  justify-content: space-between;
  background: var(--accent);
  padding: 14px 24px;
}
nav .links a {
  color: var(--accent-contrast);
  text-decoration: none;
  font-weight: bold;
  text-transform: uppercase;
  font-size: 14px;
  margin-right: 24px;
  opacity: 0.75;
}
nav .links a.active, nav .links a:hover {
  opacity: 1;
}
#themeToggle {
  background: transparent;
  border: 1px solid color-mix(in srgb, var(--accent-contrast) 40%, transparent);
  color: var(--accent-contrast);
  border-radius: 999px;
  width: 32px;
  height: 32px;
  font-size: 15px;
  line-height: 1;
  cursor: pointer;
}
#container {
  margin: 30px auto;
  max-width: 960px;
  padding: 10px 30px 30px;
  border-radius: 6px;
  box-shadow: 0 0 7px color-mix(in srgb, var(--text) 10%, transparent);
  background: var(--surface);
}
h1 {
  color: var(--accent);
  font-size: 20px;
}
@media (max-width: 640px) {
  nav { padding: 12px 16px; }
  nav .links a { margin-right: 14px; font-size: 12px; }
  #container { margin: 16px auto; padding: 10px 16px 20px; border-radius: 0; }
  h1 { font-size: 17px; }
}
`

// THEME_SCRIPT runs synchronously, before first paint, so a remembered
// dark/light choice applies immediately instead of flashing the default
// theme first.
const THEME_SCRIPT = `
<script>
(function () {
  try {
    var saved = localStorage.getItem('smpp-sandbox-theme');
    if (saved) document.documentElement.setAttribute('data-theme', saved);
  } catch (e) {}
})();
function toggleTheme() {
  var cur = document.documentElement.getAttribute('data-theme');
  var isDark = cur === 'dark' || (!cur && window.matchMedia('(prefers-color-scheme: dark)').matches);
  var next = isDark ? 'light' : 'dark';
  document.documentElement.setAttribute('data-theme', next);
  try { localStorage.setItem('smpp-sandbox-theme', next); } catch (e) {}
  var btn = document.getElementById('themeToggle');
  if (btn) btn.textContent = next === 'dark' ? '☀️' : '🌙';
}
document.addEventListener('DOMContentLoaded', function () {
  var btn = document.getElementById('themeToggle');
  if (!btn) return;
  var cur = document.documentElement.getAttribute('data-theme');
  var isDark = cur === 'dark' || (!cur && window.matchMedia('(prefers-color-scheme: dark)').matches);
  btn.textContent = isDark ? '☀️' : '🌙';
});
</script>
`

const MESSAGES_PAGE_TPL = `
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <link rel="icon" href="{{ .Favicon }}">
  <title>smpp-sandbox — sent messages</title>
  <style>
    {{ .Style }}
    .toolbar { display: flex; gap: 10px; align-items: center; justify-content: space-between; flex-wrap: wrap; }
    .toolbar-actions { display: flex; gap: 8px; align-items: center; }
    input[type="search"] {
      font: inherit; padding: 7px 12px; border-radius: 4px; border: 1px solid var(--border);
      background: var(--surface); color: var(--text); min-width: 220px;
    }
    button { font: inherit; background: var(--bg); border: 1px solid var(--border); color: var(--text); border-radius: 4px; padding: 6px 14px; cursor: pointer; }
    button:hover { filter: brightness(0.95); }
    .table-wrap { overflow-x: auto; margin-top: 10px; }
    table { width: 100%; border-collapse: collapse; font-size: 14px; min-width: 560px; }
    th, td { text-align: left; padding: 8px 10px; border-bottom: 1px solid var(--border); vertical-align: top; }
    th { color: var(--muted); text-transform: uppercase; font-size: 12px; }
    tbody tr { cursor: pointer; transition: background-color 1.8s ease; }
    tbody tr:hover { background: var(--row-hover); }
    tbody tr.new-row { background: var(--new-highlight); }
    td.msg-text { font-family: ui-monospace, Menlo, Consolas, monospace; white-space: pre-wrap; word-break: break-word; max-width: 320px; }
    td.empty { color: var(--muted); text-align: center; padding: 30px 0; cursor: default; }
    .badge { display: inline-block; padding: 2px 8px; border-radius: 10px; font-size: 11px; font-weight: bold; color: #fff; white-space: nowrap; }
    .badge-sent { background: #6c8ba0; }
    .badge-pending { background: #c99400; }
    .badge-delivered { background: #2e9e5b; }
    .badge-undeliverable { background: var(--danger); }
    .badge-rejected { background: var(--danger); }
    dialog { border: none; border-radius: 8px; padding: 0; background: var(--surface); color: var(--text); max-width: 480px; width: 90vw; }
    dialog::backdrop { background: rgba(0,0,0,0.4); }
    .detail { padding: 20px 24px; }
    .detail h2 { margin: 0 0 14px; font-size: 16px; color: var(--accent); }
    .detail dl { display: grid; grid-template-columns: auto 1fr; gap: 6px 14px; margin: 0; font-size: 13px; }
    .detail dt { color: var(--muted); text-transform: uppercase; font-size: 11px; align-self: start; padding-top: 2px; }
    .detail dd { margin: 0; word-break: break-word; }
    .detail .msg-text { font-family: ui-monospace, Menlo, Consolas, monospace; white-space: pre-wrap; }
    .detail .close-row { text-align: right; margin-top: 16px; }
    .count { color: var(--muted); font-size: 13px; }
  </style>
  {{ .ThemeScript }}
</head>
<body>
<nav>
  <div class="links">
    <a href="/" class="active">Messages</a>
    <a href="/mo">Send MO</a>
  </div>
  <button id="themeToggle" type="button" onclick="toggleTheme()" title="Toggle dark/light theme">🌙</button>
</nav>
<div id="container">
  <div class="toolbar">
    <h1>Sent messages (submit_sm)</h1>
    <div class="toolbar-actions">
      <input type="search" id="searchInput" placeholder="Filter by sender, recipient, system id or text…">
      <button id="clearBtn" type="button">Clear</button>
    </div>
  </div>
  <p class="count" id="countLabel"></p>
  <div class="table-wrap">
    <table>
      <thead>
        <tr><th>Time</th><th>System ID</th><th>From</th><th>To</th><th>Message</th><th>Status</th></tr>
      </thead>
      <tbody id="messagesBody">
        <tr><td colspan="6" class="empty">Loading…</td></tr>
      </tbody>
    </table>
  </div>
</div>

<dialog id="detailDialog">
  <div class="detail" id="detailBody"></div>
</dialog>

<script>
var allMessages = [];
var seenIds = new Set();

function esc(s) {
  var d = document.createElement('div');
  d.textContent = s == null ? '' : s;
  return d.innerHTML;
}
function statusInfo(m) {
  if (m.rejected) return ['REJECTED', 'rejected'];
  if (m.dlr_status === 'delivered') return ['DELIVERED', 'delivered'];
  if (m.dlr_status === 'undeliverable') return ['UNDELIVERABLE', 'undeliverable'];
  if (m.dlr_status === 'pending') return ['DLR PENDING', 'pending'];
  return ['SENT', 'sent'];
}
function timeAgo(iso) {
  var d = new Date(iso);
  var seconds = Math.max(0, Math.round((Date.now() - d.getTime()) / 1000));
  var label;
  if (seconds < 5) label = 'just now';
  else if (seconds < 60) label = seconds + 's ago';
  else if (seconds < 3600) label = Math.floor(seconds / 60) + 'm ago';
  else if (seconds < 86400) label = Math.floor(seconds / 3600) + 'h ago';
  else label = d.toLocaleDateString();
  return { label: label, title: d.toLocaleString() };
}
function matchesQuery(m, q) {
  if (!q) return true;
  q = q.toLowerCase();
  return [m.system_id, m.source, m.dest, m.text].some(function (v) {
    return (v || '').toLowerCase().indexOf(q) !== -1;
  });
}
function render() {
  var q = document.getElementById('searchInput').value.trim();
  var filtered = allMessages.filter(function (m) { return matchesQuery(m, q); });
  var body = document.getElementById('messagesBody');
  var countLabel = document.getElementById('countLabel');

  countLabel.textContent = allMessages.length === 0 ? '' :
    (q ? filtered.length + ' of ' + allMessages.length + ' messages' : allMessages.length + ' message' + (allMessages.length === 1 ? '' : 's'));

  if (filtered.length === 0) {
    body.innerHTML = '<tr><td colspan="6" class="empty">' +
      (allMessages.length === 0 ? 'No messages yet. Point an SMPP client at this simulator and send a submit_sm.' : 'No messages match your filter.') +
      '</td></tr>';
    return;
  }

  body.innerHTML = filtered.map(function (m) {
    var si = statusInfo(m);
    var ago = timeAgo(m.time);
    var isNew = !seenIds.has(m.id);
    return '<tr data-id="' + esc(m.id) + '" class="' + (isNew ? 'new-row' : '') + '">' +
      '<td title="' + esc(ago.title) + '">' + esc(ago.label) + '</td>' +
      '<td>' + esc(m.system_id) + '</td>' +
      '<td>' + esc(m.source) + '</td>' +
      '<td>' + esc(m.dest) + '</td>' +
      '<td class="msg-text">' + esc(m.text) + '</td>' +
      '<td><span class="badge badge-' + si[1] + '">' + si[0] + '</span></td>' +
      '</tr>';
  }).join('');

  Array.prototype.forEach.call(body.querySelectorAll('tr[data-id]'), function (tr) {
    tr.addEventListener('click', function () { showDetail(tr.dataset.id); });
  });
}
function showDetail(id) {
  var m = allMessages.find(function (x) { return x.id === id; });
  if (!m) return;
  var si = statusInfo(m);
  var dlrTime = m.dlr_time ? new Date(m.dlr_time).toLocaleString() : '—';
  document.getElementById('detailBody').innerHTML =
    '<h2>Message detail</h2>' +
    '<dl>' +
    '<dt>Status</dt><dd><span class="badge badge-' + si[1] + '">' + si[0] + '</span></dd>' +
    '<dt>Time</dt><dd>' + esc(new Date(m.time).toLocaleString()) + '</dd>' +
    '<dt>System ID</dt><dd>' + esc(m.system_id) + '</dd>' +
    '<dt>From</dt><dd>' + esc(m.source) + '</dd>' +
    '<dt>To</dt><dd>' + esc(m.dest) + '</dd>' +
    '<dt>Coding</dt><dd>' + esc(m.coding) + '</dd>' +
    '<dt>DLR requested</dt><dd>' + (m.dlr_requested ? 'yes' : 'no') + '</dd>' +
    '<dt>DLR time</dt><dd>' + esc(dlrTime) + '</dd>' +
    '<dt>Message ID</dt><dd>' + esc(m.id) + '</dd>' +
    '<dt>Text</dt><dd class="msg-text">' + esc(m.text) + '</dd>' +
    '</dl>' +
    '<div class="close-row"><button type="button" onclick="document.getElementById(\'detailDialog\').close()">Close</button></div>';
  document.getElementById('detailDialog').showModal();
}
async function refresh() {
  try {
    var res = await fetch('/api/messages');
    allMessages = await res.json() || [];
    render();
    seenIds = new Set(allMessages.map(function (m) { return m.id; }));
  } catch (e) {
    document.getElementById('messagesBody').innerHTML = '<tr><td colspan="6" class="empty">Failed to load messages.</td></tr>';
  }
}
document.getElementById('clearBtn').addEventListener('click', async function () {
  await fetch('/api/messages', { method: 'DELETE' });
  seenIds = new Set();
  refresh();
});
document.getElementById('searchInput').addEventListener('input', render);
refresh();
setInterval(refresh, 2000);
</script>
</body>
</html>
`

const MO_PAGE_TPL = `
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <link rel="icon" href="{{ .Favicon }}">
  <title>smpp-sandbox — send MO</title>
  <style>
    {{ .Style }}
    form { margin: 10px auto 0; }
    input, label, textarea { display: block; box-sizing: border-box; width: 100%; border: none; color: var(--text); }
    label { text-transform: uppercase; color: var(--muted); font-size: 13px; font-weight: bold; padding: 0; margin-top: 16px; }
    input, textarea, select { background: var(--bg); color: var(--text); font-size: 16px; padding: 10px; margin: 5px 0; border-radius: 3px; border: 1px solid var(--border); }
    textarea { resize: vertical; }
    select { min-width: 200px; }
    input[type="submit"] { font-weight: bold; font-size: 14px; color: var(--accent-contrast); text-transform: uppercase; background: var(--accent); border: none; margin-top: 20px; padding: 10px; cursor: pointer; }
    input[type="submit"]:disabled { background: var(--border); cursor: default; }
    #message { color: #2e9e5b; margin-top: 16px; }
    .error { color: var(--danger); }
    p.hint { color: var(--muted); font-size: 13px; }
    code { background: var(--bg); padding: 1px 5px; border-radius: 3px; }
  </style>
  {{ .ThemeScript }}
</head>
<body>
<nav>
  <div class="links">
    <a href="/">Messages</a>
    <a href="/mo" class="active">Send MO</a>
  </div>
  <button id="themeToggle" type="button" onclick="toggleTheme()" title="Toggle dark/light theme">🌙</button>
</nav>
<div id="container">
  <h1>Send mobile-originated (MO) message</h1>
  <p class="hint">Simulates a handset sending an SMS that the network delivers to a
    bound SMPP session (deliver_sm). Also available as an API for scripting:
    <code>POST /api/mo</code> with a JSON body of
    <code>{"sender","recipient","message","system_id"}</code>.</p>
  <form action="/mo" method="POST">
    <label for="sender">Sender (MSISDN)</label>
    <input id="sender" type="text" name="sender" placeholder="sender" value="{{ .Sender }}">

    <label for="recipient">Recipient (short number)</label>
    <input id="recipient" type="text" name="recipient" placeholder="recipient" value="{{ .Recipient }}">

    <label for="system_id">System ID</label>
    {{ if not .SystemIds }}
    <sub class="error">No smpp sessions found. At least one smpp client should connect to smpp-sandbox</sub>
    {{ end }}
    <select id="system_id" name="system_id">
    {{ range $systemId := .SystemIds }}
      <option value="{{ $systemId }}">{{ $systemId }}</option>
    {{ end }}
    </select>

    <label for="short_message">Short message</label>
    <textarea id="short_message" name="message" placeholder="Short message..."></textarea>

    <input type="submit" value="Submit" {{ if not .SystemIds }} disabled {{ end }}>

    {{ if .Message }}
    <p id="message">{{ .Message }}</p>
    {{ end }}
    {{ if .ErrorMessage }}
    <p class="error">{{ .ErrorMessage }}</p>
    {{ end }}
  </form>
</div>
</body>
</html>
`

type Server struct {
	Smsc *smppsandbox.Smsc
}

type messagesTplVars struct {
	Style       template.CSS
	Favicon     string
	ThemeScript template.HTML
}

type moTplVars struct {
	Style        template.CSS
	Favicon      string
	ThemeScript  template.HTML
	SystemIds    []string
	Message      string
	ErrorMessage string
	Sender       string
	Recipient    string
}

func NewServer(smsc *smppsandbox.Smsc) Server {
	return Server{smsc}
}

func (webServer *Server) mux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/", messagesPageHandler())
	mux.HandleFunc("/api/messages", apiMessagesHandler(webServer.Smsc))
	mux.HandleFunc("/mo", moPageHandler(webServer.Smsc))
	mux.HandleFunc("/api/mo", apiMoHandler(webServer.Smsc))
	return mux
}

// Serve serves the web UI on ln until it's closed. Split out of Start the
// same way Smsc.Listen/Serve are, so a caller (main, in particular) can
// bind the port itself and know it succeeded before printing a "ready"
// banner.
func (webServer *Server) Serve(ln net.Listener) {
	if err := http.Serve(ln, webServer.mux()); err != nil {
		slog.Error("web server stopped", "error", err)
	}
}

// Start binds port itself and serves until the process exits. Kept for
// backward compatibility; Serve is preferred when the caller needs to
// control or inspect the listener.
func (webServer *Server) Start(port int, wg *sync.WaitGroup) {
	defer wg.Done()

	ln, err := net.Listen("tcp", fmt.Sprint(":", port))
	if err != nil {
		slog.Error("failed to bind web port", "port", port, "error", err)
		os.Exit(1)
	}
	slog.Info("web server listening", "port", port)
	webServer.Serve(ln)
}

func messagesPageHandler() func(http.ResponseWriter, *http.Request) {
	tpl, err := template.New("messages").Parse(MESSAGES_PAGE_TPL)
	if err != nil {
		slog.Error("cannot parse template of the messages page", "error", err)
		os.Exit(1)
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		tpl.Execute(w, messagesTplVars{
			Style:       template.CSS(COMMON_STYLE),
			Favicon:     FAVICON_DATA_URI,
			ThemeScript: template.HTML(THEME_SCRIPT),
		})
	}
}

func apiMessagesHandler(smsc *smppsandbox.Smsc) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			w.Header().Set("Content-Type", "application/json")
			msgs := smsc.Outbox.List()
			if msgs == nil {
				msgs = []smppsandbox.SentMessage{}
			}
			if err := json.NewEncoder(w).Encode(msgs); err != nil {
				slog.Warn("error encoding /api/messages response", "error", err)
			}
		case http.MethodDelete:
			smsc.Outbox.Clear()
			w.WriteHeader(http.StatusNoContent)
		default:
			w.Header().Set("Allow", "GET, DELETE")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	}
}

func moPageHandler(smsc *smppsandbox.Smsc) func(http.ResponseWriter, *http.Request) {
	if smsc == nil {
		slog.Error("nil Smsc provided to web handler")
		os.Exit(1)
	}
	tpl, err := template.New("mo").Parse(MO_PAGE_TPL)
	if err != nil {
		slog.Error("cannot parse template of the MO page", "error", err)
		os.Exit(1)
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			if err := r.ParseForm(); err != nil {
				slog.Warn("cannot parse POST params", "error", err)
				fmt.Fprintf(w, "Error. Cannot parse POST params")
			} else {
				params := r.Form
				sender := params.Get("sender")
				recipient := params.Get("recipient")
				message := params.Get("message")
				systemId := params.Get("system_id")
				err := smsc.SendMoMessage(sender, recipient, message, systemId)
				q := url.Values{}
				if err != nil {
					q.Add("error", err.Error())
				} else {
					q.Add("message", "MO message was successfully sent")
				}
				q.Add("sender", sender)
				q.Add("recipient", recipient)
				redirUrl := "/mo?" + q.Encode()
				http.Redirect(w, r, redirUrl, http.StatusSeeOther)
			}
		} else {
			q := r.URL.Query()
			errorMsg := q.Get("error")
			msg := q.Get("message")
			sender := q.Get("sender")
			recipient := q.Get("recipient")
			systemIds := smsc.BoundSystemIds()
			tplVars := moTplVars{
				Style:        template.CSS(COMMON_STYLE),
				Favicon:      FAVICON_DATA_URI,
				ThemeScript:  template.HTML(THEME_SCRIPT),
				SystemIds:    systemIds,
				Message:      msg,
				ErrorMessage: errorMsg,
				Sender:       sender,
				Recipient:    recipient,
			}
			tpl.Execute(w, tplVars)
		}
	}
}

type apiMoRequest struct {
	Sender    string `json:"sender"`
	Recipient string `json:"recipient"`
	Message   string `json:"message"`
	SystemID  string `json:"system_id"`
}

type apiMoResponse struct {
	Ok    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// apiMoHandler lets a test or script inject an MO message without
// driving the HTML form -- the automatable counterpart to the /mo page.
func apiMoHandler(smsc *smppsandbox.Smsc) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			w.WriteHeader(http.StatusMethodNotAllowed)
			json.NewEncoder(w).Encode(apiMoResponse{Error: "method not allowed"})
			return
		}
		var req apiMoRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(apiMoResponse{Error: "invalid JSON body: " + err.Error()})
			return
		}
		if err := smsc.SendMoMessage(req.Sender, req.Recipient, req.Message, req.SystemID); err != nil {
			w.WriteHeader(http.StatusUnprocessableEntity)
			json.NewEncoder(w).Encode(apiMoResponse{Error: err.Error()})
			return
		}
		json.NewEncoder(w).Encode(apiMoResponse{Ok: true})
	}
}
