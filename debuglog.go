package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"html/template"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
)

//go:embed debug.html
var debugHTML string

//go:embed static/debug.js
var debugJS []byte

var debugTmpl = template.Must(template.New("debug").Parse(debugHTML))

const (
	debugCap      = 1000 // entries kept
	debugMaxRunes = 2000 // per stored line
	debugMaxField = 500  // per field of a JS report
	debugMaxBody  = 8 << 10
	debugMaxLine  = 8 << 10 // bytes of a partial stderr line kept until its newline
)

// debugEntry is one line of the Debug page; Source is "app", "ui" or "skill".
type debugEntry struct {
	Time         time.Time
	Source, Text string
}

// debugBuf is the in-memory ring of the latest debugCap lines; next is the slot the next line overwrites once full.
var debugBuf struct {
	mu      sync.Mutex
	entries []debugEntry
	next    int
}

// debugRedactions run on every line before it is stored, so a secret never sits in the buffer.
var debugRedactions = []struct {
	re   *regexp.Regexp
	repl string
}{
	{regexp.MustCompile(`gh[pousr]_[A-Za-z0-9]{20,}`), "[redacted]"},
	{regexp.MustCompile(`github_pat_[A-Za-z0-9_]{20,}`), "[redacted]"},
	{regexp.MustCompile(`(?i)authorization\s*[:=].*`), "[redacted]"},
	{regexp.MustCompile(`(?i)\b(bearer|token)\s+[A-Za-z0-9._~+/=-]{16,}`), "[redacted]"},
	{regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{20,}`), "[redacted]"},
	{regexp.MustCompile(`(?i)(\w*(?:token|secret|password|api[_-]?key)\w*\s*[=:]\s*)\S+`), "${1}[redacted]"},
}

// debugClean redacts text, removes its control characters and cuts it to debugMaxRunes.
func debugClean(text string) string {
	for _, r := range debugRedactions {
		text = r.re.ReplaceAllString(text, r.repl)
	}
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, text)
	return cutRunes(text, debugMaxRunes)
}

// debugAdd stores text as a line from source; the oldest line goes once debugCap are kept.
func debugAdd(source, text string) {
	e := debugEntry{Time: time.Now(), Source: source, Text: debugClean(text)}
	debugBuf.mu.Lock()
	defer debugBuf.mu.Unlock()
	if len(debugBuf.entries) < debugCap {
		debugBuf.entries = append(debugBuf.entries, e)
		return
	}
	debugBuf.entries[debugBuf.next] = e
	debugBuf.next = (debugBuf.next + 1) % debugCap
}

// debugLines returns the stored lines, newest first.
func debugLines() []debugEntry {
	debugBuf.mu.Lock()
	defer debugBuf.mu.Unlock()
	n := len(debugBuf.entries)
	out := make([]debugEntry, n)
	for i := range n {
		out[i] = debugBuf.entries[(debugBuf.next+n-1-i)%n]
	}
	return out
}

func debugClear() {
	debugBuf.mu.Lock()
	defer debugBuf.mu.Unlock()
	debugBuf.entries, debugBuf.next = nil, 0
}

// debugTee writes everything to w and stores each complete line as an "app" line; a partial last line waits for its newline.
type debugTee struct {
	w       io.Writer
	partial []byte
}

func (t *debugTee) Write(p []byte) (int, error) {
	t.w.Write(p) // a failed file write is ignored: an error would stop io.Copy and every later stderr write would block
	rest := p
	for {
		i := bytes.IndexByte(rest, '\n')
		if i < 0 {
			break
		}
		debugAdd("app", string(append(t.partial, rest[:i]...)))
		t.partial, rest = t.partial[:0], rest[i+1:]
	}
	t.partial = append(t.partial, rest[:min(len(rest), max(0, debugMaxLine-len(t.partial)))]...)
	return len(p), nil
}

// hookStderr points os.Stderr at a pipe whose lines go to the old stderr (the log file) and into the buffer.
// fd 2 still points at the file, so panics go straight there.
// shortcut: lines still in the pipe when the process dies are lost from the file
func hookStderr() {
	r, w, err := os.Pipe()
	if err != nil {
		return
	}
	file := os.Stderr
	os.Stderr = w
	go io.Copy(&debugTee{w: file}, r)
}

func registerDebug(mux *http.ServeMux, ch *configHolder) {
	// on wraps a handler that exists only while show_debug is on.
	on := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !ch.get().ShowDebug {
				http.NotFound(w, r)
				return
			}
			h(w, r)
		}
	}
	mux.HandleFunc("GET /debug", on(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		debugTmpl.Execute(w, debugLines())
	}))
	mux.HandleFunc("POST /debug/clear", on(func(w http.ResponseWriter, r *http.Request) {
		debugClear()
		seeOther(w, r, "/debug")
	}))
	mux.HandleFunc("POST /debug/js", on(func(w http.ResponseWriter, r *http.Request) {
		var v struct{ Message, Page, Where string }
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, debugMaxBody)).Decode(&v); err != nil || v.Message == "" {
			http.Error(w, "bad report", http.StatusBadRequest)
			return
		}
		debugAdd("ui", cutRunes(v.Page, debugMaxField)+": "+cutRunes(v.Message, debugMaxField)+" ("+cutRunes(v.Where, debugMaxField)+")")
		w.WriteHeader(http.StatusNoContent)
	}))
	mux.HandleFunc("GET /static/debug.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Write(debugJS)
	})
}
