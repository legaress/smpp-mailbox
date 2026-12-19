package main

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
)

const COMMON_STYLE = `
html, body {
  padding: 0;
  margin: 0;
  font-size: 16px;
  font-family: sans-serif;
  background: #f0f0f0;
  color: #394045;
}
nav {
  background: #3585f7;
  padding: 14px 24px;
}
nav a {
  color: #fff;
  text-decoration: none;
  font-weight: bold;
  text-transform: uppercase;
  font-size: 14px;
  margin-right: 24px;
  opacity: 0.75;
}
nav a.active, nav a:hover {
  opacity: 1;
}
#container {
  margin: 30px auto;
  max-width: 960px;
  padding: 10px 30px 30px;
  border-radius: 6px;
  box-shadow: 0 0 7px #dfdfdf;
  background: #fff;
}
h1 {
  color: #3585f7;
  font-size: 22px;
}
`

const MESSAGES_PAGE_TPL = `
<html lang="en">
<head>
  <meta charset="utf-8">
  <title>smscsim — sent messages</title>
  <style>
    {{ .Style }}
    .toolbar { display: flex; align-items: center; justify-content: space-between; }
    button { font: inherit; background: #eee; border: 1px solid #ccc; border-radius: 4px; padding: 6px 14px; cursor: pointer; }
    button:hover { background: #e2e2e2; }
    table { width: 100%; border-collapse: collapse; margin-top: 10px; font-size: 14px; }
    th, td { text-align: left; padding: 8px 10px; border-bottom: 1px solid #eee; vertical-align: top; }
    th { color: #657c89; text-transform: uppercase; font-size: 12px; }
    td.msg-text { font-family: monospace; white-space: pre-wrap; word-break: break-word; }
    td.empty { color: #899; text-align: center; padding: 30px 0; }
    .badge { display: inline-block; padding: 2px 8px; border-radius: 10px; font-size: 11px; font-weight: bold; color: #fff; }
    .badge-sent { background: #789; }
    .badge-pending { background: #d0a000; }
    .badge-delivered { background: #2e9e5b; }
    .badge-undeliverable { background: #d9534f; }
    .badge-rejected { background: #d9534f; }
  </style>
</head>
<body>
<nav>
  <a href="/" class="active">Messages</a>
  <a href="/mo">Send MO</a>
</nav>
<div id="container">
  <div class="toolbar">
    <h1>Sent messages (submit_sm)</h1>
    <button id="clearBtn" type="button">Clear</button>
  </div>
  <table>
    <thead>
      <tr><th>Time</th><th>System ID</th><th>From</th><th>To</th><th>Message</th><th>Status</th></tr>
    </thead>
    <tbody id="messagesBody">
      <tr><td colspan="6" class="empty">Loading…</td></tr>
    </tbody>
  </table>
</div>
<script>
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
async function refresh() {
  var body = document.getElementById('messagesBody');
  try {
    var res = await fetch('/api/messages');
    var msgs = await res.json();
    if (!msgs || msgs.length === 0) {
      body.innerHTML = '<tr><td colspan="6" class="empty">No messages yet. Point an SMPP client at this simulator and send a submit_sm.</td></tr>';
      return;
    }
    body.innerHTML = msgs.map(function (m) {
      var si = statusInfo(m);
      var time = new Date(m.time).toLocaleTimeString();
      return '<tr>' +
        '<td>' + esc(time) + '</td>' +
        '<td>' + esc(m.system_id) + '</td>' +
        '<td>' + esc(m.source) + '</td>' +
        '<td>' + esc(m.dest) + '</td>' +
        '<td class="msg-text">' + esc(m.text) + '</td>' +
        '<td><span class="badge badge-' + si[1] + '">' + si[0] + '</span></td>' +
        '</tr>';
    }).join('');
  } catch (e) {
    body.innerHTML = '<tr><td colspan="6" class="empty">Failed to load messages.</td></tr>';
  }
}
document.getElementById('clearBtn').addEventListener('click', async function () {
  await fetch('/api/messages', { method: 'DELETE' });
  refresh();
});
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
  <title>smscsim — send MO</title>
  <style>
    {{ .Style }}
    form { margin: 10px auto 0; color: #394045; }
    input, label, textarea { display: block; box-sizing: border-box; width: 100%; border: none; color: #657c89; }
    label { text-transform: uppercase; color: #657c89; font-size: 13px; font-weight: bold; padding: 0; margin-top: 16px; }
    input, textarea { background: #f0f0f0; font-size: 16px; padding: 10px; margin: 5px 0; border-radius: 3px; }
    textarea { resize: vertical; }
    select { min-width: 200px; }
    input[type="submit"] { font-weight: bold; font-size: 14px; color: #fff; text-transform: uppercase; background: #3585f7; margin-top: 20px; padding: 10px; cursor: pointer; }
    input[type="submit"]:disabled { background: #dfdfdf; cursor: default; }
    #message { color: #009688; margin-top: 16px; }
    .error { color: #f44336; }
    p.hint { color: #899; font-size: 13px; }
  </style>
</head>
<body>
<nav>
  <a href="/">Messages</a>
  <a href="/mo" class="active">Send MO</a>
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
    <sub class="error">No smpp sessions found. At least one smpp client should connect to smscsim</sub>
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

type WebServer struct {
	Smsc *Smsc
}

type MessagesTplVars struct {
	Style string
}

type MoTplVars struct {
	Style        string
	SystemIds    []string
	Message      string
	ErrorMessage string
	Sender       string
	Recipient    string
}

func NewWebServer(smsc *Smsc) WebServer {
	return WebServer{smsc}
}

func (webServer *WebServer) mux() *http.ServeMux {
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
func (webServer *WebServer) Serve(ln net.Listener) {
	if err := http.Serve(ln, webServer.mux()); err != nil {
		slog.Error("web server stopped", "error", err)
	}
}

// Start binds port itself and serves until the process exits. Kept for
// backward compatibility; Serve is preferred when the caller needs to
// control or inspect the listener.
func (webServer *WebServer) Start(port int, wg *sync.WaitGroup) {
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
		tpl.Execute(w, MessagesTplVars{Style: COMMON_STYLE})
	}
}

func apiMessagesHandler(smsc *Smsc) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			w.Header().Set("Content-Type", "application/json")
			msgs := smsc.Outbox.List()
			if msgs == nil {
				msgs = []SentMessage{}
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

func moPageHandler(smsc *Smsc) func(http.ResponseWriter, *http.Request) {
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
			tplVars := MoTplVars{COMMON_STYLE, systemIds, msg, errorMsg, sender, recipient}
			tpl.Execute(w, tplVars)
		}
	}
}

type apiMoRequest struct {
	Sender    string `json:"sender"`
	Recipient string `json:"recipient"`
	Message   string `json:"message"`
	SystemId  string `json:"system_id"`
}

type apiMoResponse struct {
	Ok    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// apiMoHandler lets a test or script inject an MO message without
// driving the HTML form -- the automatable counterpart to the /mo page.
func apiMoHandler(smsc *Smsc) func(http.ResponseWriter, *http.Request) {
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
		if err := smsc.SendMoMessage(req.Sender, req.Recipient, req.Message, req.SystemId); err != nil {
			w.WriteHeader(http.StatusUnprocessableEntity)
			json.NewEncoder(w).Encode(apiMoResponse{Error: err.Error()})
			return
		}
		json.NewEncoder(w).Encode(apiMoResponse{Ok: true})
	}
}
