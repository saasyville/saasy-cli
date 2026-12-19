package chatgpt

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// WaitBound is how long a sign-in waits for its answer, and RemindAfter how
// long it waits with no answer before it says the way to give one again
// (WaitReminding).
var (
	WaitBound   = 15 * time.Minute
	RemindAfter = 2 * time.Minute
)

// page is what the browser is shown once its answer has reached saasy.
const page = `<!doctype html><meta charset="utf-8"><title>Saasyville</title><p>The sign-in's answer reached saasy. Go back to the terminal, which says what came of it; this page may be closed.</p>`

// Wait is the sign-in's answer, the query its redirect carries: the
// browser's, a GET of CallbackPath on ln, which is shown a short page sending
// the person back to the terminal; or a line of lines, the terminal's, taken
// only as an address of the attempt's redirect, any other line said through
// ignored and passed over. Whichever comes first is taken, and the other
// ignored; ln is closed when it returns. It ends when ctx ends, and after
// WaitBound, saying so. Neither the answer nor a line is said or logged.
func (a Attempt) Wait(ctx context.Context, ln net.Listener, lines <-chan string, ignored func(string)) (url.Values, error) {
	return a.WaitReminding(ctx, ln, lines, ignored, nil)
}

// WaitReminding is Wait, calling remind once where no answer has come
// RemindAfter after it began; nil reminds of nothing.
func (a Attempt) WaitReminding(ctx context.Context, ln net.Listener, lines <-chan string, ignored func(string), remind func()) (url.Values, error) {
	answers := make(chan url.Values, 1)
	srv := &http.Server{
		ReadHeaderTimeout: 10 * time.Second,
		ErrorLog:          log.New(io.Discard, "", 0),
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != CallbackPath {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			// The page goes out whole before the answer is handed over: Wait
			// closes the server once it has the answer, and a page still in
			// the response's buffer would never reach the browser.
			w.Header().Set("Content-Length", strconv.Itoa(len(page)))
			_, _ = io.WriteString(w, page)
			_ = http.NewResponseController(w).Flush()
			select {
			case answers <- r.URL.Query():
			default:
			}
		}),
	}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()
	bound := time.NewTimer(WaitBound)
	defer bound.Stop()
	var reminder <-chan time.Time
	if remind != nil {
		r := time.NewTimer(RemindAfter)
		defer r.Stop()
		reminder = r.C
	}
	for {
		select {
		case <-reminder:
			reminder = nil
			remind()
		case q := <-answers:
			return q, nil
		case line, open := <-lines:
			if !open {
				lines = nil
				continue
			}
			if q, ok := a.pasted(line); ok {
				return q, nil
			}
			if strings.TrimSpace(line) != "" {
				ignored("the line typed is not the address of the sign-in's answer, " + a.Redirect() + "?…, so it is not taken: paste the whole address the browser shows, or wait for the browser's answer")
			}
		case <-bound.C:
			return nil, errors.New("no answer of the sign-in came in " + WaitBound.String() + ", so nothing was signed in: run the command again")
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// pasted is the query of line where it is an address of the attempt's
// redirect, http://127.0.0.1:<port>/auth/callback?…, and nothing else.
func (a Attempt) pasted(line string) (url.Values, bool) {
	u, err := url.Parse(strings.TrimSpace(line))
	if err != nil || u.Scheme != "http" || u.Host != net.JoinHostPort("127.0.0.1", strconv.Itoa(a.Port)) || u.Path != CallbackPath || u.User != nil || u.RawQuery == "" {
		return nil, false
	}
	q, err := url.ParseQuery(u.RawQuery)
	return q, err == nil
}
