package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/findable-page/findable/internal/audit"
	"github.com/findable-page/findable/internal/fetch"
	"github.com/findable-page/findable/internal/report"
)

const (
	readHeaderTimeout = 10 * time.Second
	readTimeout       = 30 * time.Second
	writeTimeout      = 90 * time.Second
	maxScanBodyBytes  = 64 << 10
	healthJSON        = `{"status":"ok"}`
	jsonContentType   = "application/json"
	scansPerWindow    = 10
	scanWindow        = time.Minute
)

type rateLimiter struct {
	mu          sync.Mutex
	limit       int
	window      time.Duration
	now         func() time.Time
	windowStart time.Time
	counts      map[string]int
}

func newRateLimiter(limit int, window time.Duration, now func() time.Time) *rateLimiter {
	return &rateLimiter{limit: limit, window: window, now: now, windowStart: now(), counts: map[string]int{}}
}

func (l *rateLimiter) allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if t := l.now(); t.Sub(l.windowStart) >= l.window {
		l.windowStart = t
		clear(l.counts)
	}
	l.counts[key]++
	return l.counts[key] <= l.limit
}

func clientKey(r *http.Request) string {
	ap, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	addr := ap.Addr().Unmap().WithZone("")
	if addr.Is6() {
		return netip.PrefixFrom(addr, 64).Masked().String()
	}
	return addr.String()
}

type scanRequest struct {
	URL       string `json:"url"`
	Keyphrase string `json:"keyphrase"`
	Format    string `json:"format"`
	Site      bool   `json:"site"`
}

var bareHost = regexp.MustCompile(`(?i)^[a-z0-9-]+(\.[a-z0-9-]+)+(:\d+)?([/?#].*)?$`)

func withScheme(target string) string {
	target = strings.TrimSpace(target)
	if bareHost.MatchString(target) {
		return "https://" + target
	}
	return target
}

var formatContentTypes = map[report.Format]string{
	report.FormatCSV:   "text/csv; charset=utf-8",
	report.FormatSARIF: "application/sarif+json",
}

func NewMux(client *http.Client) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/", handleRoot)
	mux.HandleFunc("/i18n/", handleCheckText)
	mux.HandleFunc("/api/scan", scanHandler(client, newRateLimiter(scansPerWindow, scanWindow, time.Now)))
	mux.HandleFunc("/health", handleHealth)
	return mux
}

func NewServer(addr string) *http.Server {
	return &http.Server{Addr: addr, Handler: NewMux(fetch.NewGuardedClient()), ReadHeaderTimeout: readHeaderTimeout, ReadTimeout: readTimeout, WriteTimeout: writeTimeout}
}

func allowAnyOrigin(w http.ResponseWriter) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
}

func writeBody(w http.ResponseWriter, body string) {
	_, _ = w.Write([]byte(body)) // #nosec G705 -- bodies are the embedded UI, static assets, or CSV/SARIF served with a non-HTML content type
}

func handleRoot(w http.ResponseWriter, r *http.Request) {
	allowAnyOrigin(w)
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", uiPolicy)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	writeBody(w, localWebUIHTML)
}

func handleCheckText(w http.ResponseWriter, r *http.Request) {
	allowAnyOrigin(w)
	body, err := checkTextFS.ReadFile("web" + r.URL.Path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	writeBody(w, string(body))
}

func scanHandler(client *http.Client, limiter *rateLimiter) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		allowAnyOrigin(w)
		w.Header().Set("Access-Control-Allow-Methods", "POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		switch r.Method {
		case http.MethodOptions:
			w.WriteHeader(http.StatusOK)
			return
		case http.MethodPost:
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !limiter.allow(clientKey(r)) {
			http.Error(w, "too many scans, try again in a minute", http.StatusTooManyRequests)
			return
		}
		var req scanRequest
		err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxScanBodyBytes)).Decode(&req)
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		req.URL = withScheme(req.URL)
		if err != nil || req.URL == "" {
			http.Error(w, "bad request: missing url", http.StatusBadRequest)
			return
		}
		if msg := invalidTarget(req.URL); msg != "" {
			http.Error(w, "bad request: "+msg, http.StatusBadRequest)
			return
		}
		format := report.FormatJSON
		if req.Format != "" {
			f, err := report.ParseFormat(req.Format)
			if err != nil {
				http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
				return
			}
			format = f
		}
		res, err := fetch.Scan(client, req.URL, req.Keyphrase)
		if errors.Is(err, fetch.ErrBlockedAddress) {
			http.Error(w, "bad request: "+fetch.ErrBlockedAddress.Error(), http.StatusBadRequest)
			return
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if req.Site && fetch.IsHTTPURL(req.URL) {
			res.Site = fetch.SiteChecks(client, res.FinalURL)
			res.RefreshAccess()
		}
		if format == report.FormatJSON {
			w.Header().Set("Content-Type", jsonContentType)
			_ = json.NewEncoder(w).Encode(res)
			return
		}
		host, _ := report.HostName(req.URL)
		w.Header().Set("Content-Type", formatContentTypes[format])
		writeBody(w, report.PageReport(format, host, audit.Page{URL: req.URL, Scan: res}))
	}
}

// invalidTarget explains why target cannot be scanned, or returns "".
// A malformed URL is the caller's mistake, so it is a 400, not a fetch 500.
func invalidTarget(target string) string {
	if !fetch.IsHTTPURL(target) {
		return "url must start with http:// or https://"
	}
	if u, err := url.Parse(target); err != nil || u.Hostname() == "" {
		return "url is not a valid http(s) URL with a host"
	}
	return ""
}

func handleHealth(w http.ResponseWriter, _ *http.Request) {
	allowAnyOrigin(w)
	writeBody(w, healthJSON)
}
