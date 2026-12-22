package web

import (
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"runtime"
	"runtime/debug"
	"sync"
	"time"

	smppsandbox "github.com/legaress/smpp-sandbox"
)

// staticFS embeds every frontend asset (CSS, JS, the vendored Alpine.js
// build) so the UI needs no network access and the binary stays
// self-contained -- same reasoning as FAVICON_DATA_URI below. Served
// under /static/ by mux() via http.FileServerFS.
//
//go:embed static/*.css static/*.js
var staticFS embed.FS

// templatesFS embeds the page HTML, parsed once at package init time
// into pageTemplates (keyed by file name, e.g. "app.html").
//
//go:embed templates/*.html
var templatesFS embed.FS

var pageTemplates = template.Must(template.ParseFS(templatesFS, "templates/*.html"))

// FAVICON_DATA_URI is a tiny inline envelope SVG (the same Tabler "mail"
// icon paths as the Dockerfile's dev.dozzle.icon/io.artifacthub.package.
// logo-url labels, minus their broadcast-wave accent, which turned into an
// illegible blur at 16x16 -- a favicon has to read at that size), percent-
// encoded so it doesn't depend on the document's assumed charset. Kept as
// a Go constant rather than a file -- it's a one-line attribute value,
// not a page asset -- and works unmodified under the distroless image,
// which has no static files besides the binary. It's only the *initial*
// favicon; static/messages.js redraws over it on a <canvas> once loaded
// to add the unread-count badge.
const FAVICON_DATA_URI = `data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 24 24' fill='none' stroke='%232969c9' stroke-width='2.2' stroke-linecap='round' stroke-linejoin='round'%3E%3Cpath d='M3 7a2 2 0 0 1 2 -2h14a2 2 0 0 1 2 2v10a2 2 0 0 1 -2 2h-14a2 2 0 0 1 -2 -2v-10z'/%3E%3Cpath d='M3 7l9 6l9 -6'/%3E%3C/svg%3E`

type Server struct {
	Smsc *smppsandbox.Smsc

	// ListenAddr is set by Serve once the web port is actually bound, the
	// same way Smsc.ListenAddr is -- read by apiStatusHandler so /api/
	// status can report it without main.go threading the port through
	// separately.
	ListenAddr string
}

type appTplVars struct {
	// template.URL, not string: html/template's URL-attribute filter
	// replaces any plain string value in an href with the "#ZgotmplZ"
	// sentinel for a data: scheme, since it has no way to know the
	// constant is developer-authored and not attacker input. template.URL
	// marks it as trusted so the actual favicon renders instead of that
	// sentinel -- caught by rendering the real page in a test and
	// checking the href that comes out, not just the Go source.
	Favicon template.URL
}

func NewServer(smsc *smppsandbox.Smsc) Server {
	return Server{Smsc: smsc}
}

// noStoreHandler forces every /static/ response to skip the browser
// cache. embed.FS files all carry a zero mtime, so without this a
// browser's conditional (If-Modified-Since) request could get served a
// stale cached asset from a previous run of the binary even though the
// file's actual content changed between builds -- these assets are tiny
// and local, so there's no real cost to just always refetching them.
func noStoreHandler(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		h.ServeHTTP(w, r)
	})
}

func (webServer *Server) mux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/", appPageHandler())
	mux.HandleFunc("/mo", appPageHandler())
	mux.HandleFunc("/api/messages", apiMessagesHandler(webServer.Smsc))
	mux.HandleFunc("/api/mo", apiMoHandler(webServer.Smsc))
	mux.HandleFunc("/api/reset", apiResetHandler(webServer.Smsc))
	mux.HandleFunc("/api/status", apiStatusHandler(webServer))
	mux.Handle("/static/", noStoreHandler(http.FileServerFS(staticFS)))
	return mux
}

// Serve serves the web UI on ln until it's closed. Split out of Start the
// same way Smsc.Listen/Serve are, so a caller (main, in particular) can
// bind the port itself and know it succeeded before printing a "ready"
// banner.
func (webServer *Server) Serve(ln net.Listener) {
	webServer.ListenAddr = ln.Addr().String()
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

// appPageHandler serves the same single-page app shell for both "/" and
// "/mo" -- there is no longer a server-rendered difference between the
// two; the client reads location.pathname on load to decide which view
// (messages or MO) to show initially, and switches between them with
// history.pushState instead of a real navigation (see static/app.js).
// Keeping both routes (instead of just "/") means a bookmark or a
// freshly opened "/mo" link still lands on the right view.
func appPageHandler() func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" && r.URL.Path != "/mo" {
			http.NotFound(w, r)
			return
		}
		if err := pageTemplates.ExecuteTemplate(w, "app.html", appTplVars{
			Favicon: FAVICON_DATA_URI,
		}); err != nil {
			slog.Warn("error rendering app.html", "error", err)
		}
	}
}

// writeJSON encodes v as the response body, logging (not failing -- the
// status/headers are usually already written by this point) if encoding
// itself errors out, which in practice only happens if the client
// disconnects mid-write.
func writeJSON(w http.ResponseWriter, v any) {
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Warn("error encoding JSON response", "error", err)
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
			writeJSON(w, msgs)
		case http.MethodDelete:
			smsc.Outbox.Clear()
			w.WriteHeader(http.StatusNoContent)
		default:
			w.Header().Set("Allow", "GET, DELETE")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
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

type apiMoSystemIdsResponse struct {
	SystemIds []string `json:"system_ids"`
}

// apiMoHandler is both how the MO view discovers which SMPP sessions it
// can send to (GET) and how it actually sends (POST) -- the page no
// longer round-trips through a server-rendered <select> and a form
// POST+redirect, since the whole UI is a single long-lived page now
// rather than one reloaded per submission.
func apiMoHandler(smsc *smppsandbox.Smsc) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case http.MethodGet:
			systemIds := smsc.BoundSystemIds()
			if systemIds == nil {
				systemIds = []string{}
			}
			writeJSON(w, apiMoSystemIdsResponse{SystemIds: systemIds})
		case http.MethodPost:
			var req apiMoRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				writeJSON(w, apiMoResponse{Error: "invalid JSON body: " + err.Error()})
				return
			}
			if err := smsc.SendMoMessage(req.Sender, req.Recipient, req.Message, req.SystemID); err != nil {
				w.WriteHeader(http.StatusUnprocessableEntity)
				writeJSON(w, apiMoResponse{Error: err.Error()})
				return
			}
			writeJSON(w, apiMoResponse{Ok: true})
		default:
			w.Header().Set("Allow", "GET, POST")
			w.WriteHeader(http.StatusMethodNotAllowed)
			writeJSON(w, apiMoResponse{Error: "method not allowed"})
		}
	}
}

// apiResetRequest's fields are pointers so the handler can tell "leave
// this alone" (nil, the field was absent) apart from "set it to false/
// zero" (present with that value) -- an empty/absent body changes
// nothing but still resets state (see apiResetHandler).
type apiResetRequest struct {
	FailedSubmits         *bool   `json:"failed_submits"`
	FailedBinds           *bool   `json:"failed_binds"`
	DLRDelayMs            *int    `json:"dlr_delay_ms"`
	EnquireLinkIntervalMs *int    `json:"enquire_link_interval_ms"`
	SilentSubmits         *bool   `json:"silent_submits"`
	FailedSubmitStatus    *uint32 `json:"failed_submit_status"`
	DLRStatus             *string `json:"dlr_status"`
}

type apiResetResponse struct {
	Ok                    bool   `json:"ok"`
	Error                 string `json:"error,omitempty"`
	FailedSubmits         bool   `json:"failed_submits"`
	FailedBinds           bool   `json:"failed_binds"`
	DLRDelayMs            int64  `json:"dlr_delay_ms"`
	EnquireLinkIntervalMs int64  `json:"enquire_link_interval_ms"`
	SilentSubmits         bool   `json:"silent_submits"`
	FailedSubmitStatus    uint32 `json:"failed_submit_status"`
	DLRStatus             string `json:"dlr_status"`
}

// apiResetHandler clears all state Smsc has accumulated (see Smsc.Reset)
// and, for whichever fields the request body sets, updates
// FailedSubmits/FailedBinds/DLRDelay/EnquireLinkInterval first -- the
// point is reusing one long-lived Smsc (e.g. one Testcontainers
// container) across many independent test cases, each wanting its own
// behavior, without restarting the process. An empty or absent body
// still resets state, it just leaves the current config alone.
func apiResetHandler(smsc *smppsandbox.Smsc) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			w.WriteHeader(http.StatusMethodNotAllowed)
			writeJSON(w, apiResetResponse{Error: "method not allowed"})
			return
		}

		var req apiResetRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil && err != io.EOF {
			w.WriteHeader(http.StatusBadRequest)
			writeJSON(w, apiResetResponse{Error: "invalid JSON body: " + err.Error()})
			return
		}

		if req.FailedSubmits != nil {
			smsc.FailedSubmits = *req.FailedSubmits
		}
		if req.FailedBinds != nil {
			smsc.FailedBinds = *req.FailedBinds
		}
		if req.DLRDelayMs != nil {
			smsc.DLRDelay = time.Duration(*req.DLRDelayMs) * time.Millisecond
		}
		if req.EnquireLinkIntervalMs != nil {
			smsc.EnquireLinkInterval = time.Duration(*req.EnquireLinkIntervalMs) * time.Millisecond
		}
		if req.SilentSubmits != nil {
			smsc.SilentSubmits = *req.SilentSubmits
		}
		if req.FailedSubmitStatus != nil {
			smsc.FailedSubmitStatus = smppsandbox.CommandStatusType(*req.FailedSubmitStatus)
		}
		if req.DLRStatus != nil {
			smsc.DLRStatus = *req.DLRStatus
		}

		smsc.Reset()

		writeJSON(w, apiResetResponse{
			Ok:                    true,
			FailedSubmits:         smsc.FailedSubmits,
			FailedBinds:           smsc.FailedBinds,
			DLRDelayMs:            smsc.DLRDelay.Milliseconds(),
			EnquireLinkIntervalMs: smsc.EnquireLinkInterval.Milliseconds(),
			SilentSubmits:         smsc.SilentSubmits,
			FailedSubmitStatus:    uint32(smsc.FailedSubmitStatus),
			DLRStatus:             smsc.DLRStatus,
		})
	}
}

type apiStatusResponse struct {
	Version               string `json:"version"`
	Commit                string `json:"commit"`
	BuiltAt               string `json:"built_at"`
	Dirty                 bool   `json:"dirty"`
	GoVersion             string `json:"go_version"`
	FailedSubmits         bool   `json:"failed_submits"`
	FailedBinds           bool   `json:"failed_binds"`
	DLRDelayMs            int64  `json:"dlr_delay_ms"`
	EnquireLinkIntervalMs int64  `json:"enquire_link_interval_ms"`
	SilentSubmits         bool   `json:"silent_submits"`
	FailedSubmitStatus    uint32 `json:"failed_submit_status"`
	DLRStatus             string `json:"dlr_status"`
	SmscAddr              string `json:"smsc_addr"`
	WebAddr               string `json:"web_addr"`
	BoundSessions         int    `json:"bound_sessions"`
}

// buildInfo is read once (not per-request -- it's fixed for the life of
// the process) from runtime/debug.ReadBuildInfo, which Go populates with
// the VCS revision/time/dirty-flag automatically for any binary built
// inside a git checkout, no -ldflags/-X injection or CI step required.
// Main.Version is itself a pseudo-version derived from the repo's tags
// (e.g. "v0.1.1-0.20261220141615-315e671fd7e4+dirty") when there's no
// exact tag on HEAD.
type buildInfo struct {
	Version   string
	Commit    string
	BuiltAt   string
	Dirty     bool
	GoVersion string
}

func readBuildInfo() buildInfo {
	info := buildInfo{GoVersion: runtime.Version()}
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return info
	}
	info.Version = bi.Main.Version
	for _, s := range bi.Settings {
		switch s.Key {
		case "vcs.revision":
			// Full hash, not truncated: the status panel links to
			// github.com/legaress/smpp-sandbox/commit/<this>, which
			// needs the whole thing -- it only displays a short prefix.
			info.Commit = s.Value
		case "vcs.time":
			info.BuiltAt = s.Value
		case "vcs.modified":
			info.Dirty = s.Value == "true"
		}
	}
	return info
}

// apiStatusHandler is read-only -- unlike apiResetHandler, it never
// mutates Smsc -- so it's safe to poll from the UI without side effects.
// It exists for the web UI's status panel and for anyone scripting
// against the sandbox who wants to confirm which build/config they're
// actually talking to before relying on its behavior.
func apiStatusHandler(webServer *Server) func(http.ResponseWriter, *http.Request) {
	bi := readBuildInfo()
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		smsc := webServer.Smsc
		writeJSON(w, apiStatusResponse{
			Version:               bi.Version,
			Commit:                bi.Commit,
			BuiltAt:               bi.BuiltAt,
			Dirty:                 bi.Dirty,
			GoVersion:             bi.GoVersion,
			FailedSubmits:         smsc.FailedSubmits,
			FailedBinds:           smsc.FailedBinds,
			DLRDelayMs:            smsc.DLRDelay.Milliseconds(),
			EnquireLinkIntervalMs: smsc.EnquireLinkInterval.Milliseconds(),
			SilentSubmits:         smsc.SilentSubmits,
			FailedSubmitStatus:    uint32(smsc.FailedSubmitStatus),
			DLRStatus:             smsc.DLRStatus,
			SmscAddr:              smsc.ListenAddr,
			WebAddr:               webServer.ListenAddr,
			BoundSessions:         len(smsc.BoundSystemIds()),
		})
	}
}
