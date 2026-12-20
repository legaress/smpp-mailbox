package web

import (
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"log/slog"
	"net"
	"net/http"
	"os"
	"sync"

	"github.com/legaress/smpp-sandbox"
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

// FAVICON_DATA_URI is a tiny inline speech-bubble SVG (U+1F4AC), percent-
// encoded so it doesn't depend on the document's assumed charset. Kept as
// a Go constant rather than a file -- it's a one-line attribute value,
// not a page asset -- and works unmodified under the distroless image,
// which has no static files besides the binary. It's only the *initial*
// favicon; static/messages.js redraws over it on a <canvas> once loaded
// to add the unread-count badge.
const FAVICON_DATA_URI = `data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 100 100'%3E%3Ctext y='.9em' font-size='90'%3E%F0%9F%92%AC%3C/text%3E%3C/svg%3E`

type Server struct {
	Smsc *smppsandbox.Smsc
}

type appTplVars struct {
	Favicon string
}

func NewServer(smsc *smppsandbox.Smsc) Server {
	return Server{smsc}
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
	mux.Handle("/static/", noStoreHandler(http.FileServerFS(staticFS)))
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
		pageTemplates.ExecuteTemplate(w, "app.html", appTplVars{
			Favicon: FAVICON_DATA_URI,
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
			json.NewEncoder(w).Encode(apiMoSystemIdsResponse{SystemIds: systemIds})
		case http.MethodPost:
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
		default:
			w.Header().Set("Allow", "GET, POST")
			w.WriteHeader(http.StatusMethodNotAllowed)
			json.NewEncoder(w).Encode(apiMoResponse{Error: "method not allowed"})
		}
	}
}
