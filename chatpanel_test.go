package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// chatSetup is submitSetup (a/b#3 done at abc123) with a chat manager whose agent is codex.
func chatSetup(t *testing.T) (http.Handler, *reviewQueue, *job, *chatManager) {
	h, q, j, _ := submitSetup(t, "")
	m, _, _ := testChat(t)
	q.chat = m
	return h, q, j, m
}

func ask(h http.Handler, item, question string) (int, string) {
	return send(h, http.MethodPost, "/pr/a/b/3/chat", url.Values{"item": {item}, "question": {question}})
}

// chatErrorRunner is a runner that fails like runChat would.
func chatRunnerOf(answer string, kind string, err error) chatRunner {
	return func(ctx context.Context, agent, model, sessionID string, first bool, input, dir, tmp string) (string, string, *agentUsage, string, error) {
		return answer, "t-1", nil, kind, err
	}
}

func TestChatAsk(t *testing.T) {
	h, _, _, m := chatSetup(t)
	m.run = chatRunnerOf("Use <b>x</b>\nsee b.go:20", "", nil)
	code, body := ask(h, "f2", "Why <i>?")
	if code != http.StatusOK {
		t.Fatalf("ask = %d %s", code, body)
	}
	mustContain(t, body, `<aside id="chat-panel"`, "Ask the AI reviewer", `<p class="chat-a">Use &lt;b&gt;x&lt;/b&gt;`+"\nsee b.go:20</p>",
		`<p class="chat-q">Why &lt;i&gt;?</p>`, "codex · 0 ms · cost unknown", `<input type="hidden" name="item" value="f2">`, "b.go:20")
	// the indicator is a live region above the box; an answered question leaves the box empty
	mustContain(t, body, `hx-disabled-elt="find textarea, find button" hx-indicator="find .chat-wait"`,
		`<p class="chat-wait" aria-live="polite"><span>Reviewer is thinking…</span></p>
<textarea name="question" rows="3" aria-label="Your question about the selected item"></textarea>`)
	if strings.Contains(body, "<b>x</b>") || strings.Contains(body, " hidden>") {
		t.Errorf("answer not escaped or panel hidden: %s", body)
	}
	// the page renders the panel from the transcript, open
	page := pageOf(t, h)
	mustContain(t, page, `<aside id="chat-panel" class="chat-panel" aria-labelledby="chat-title">`, "Use &lt;b&gt;x&lt;/b&gt;")
	// GET selects another item and keeps the transcript
	code, body = send(h, http.MethodGet, "/pr/a/b/3/chat?item=f3", nil)
	if code != http.StatusOK {
		t.Fatalf("GET = %d", code)
	}
	mustContain(t, body, `value="f3"`, "Use &lt;b&gt;x&lt;/b&gt;")
}

func TestChatPanelClosedWithoutSession(t *testing.T) {
	h, _, _, _ := chatSetup(t)
	mustContain(t, pageOf(t, h), `<aside id="chat-panel" class="chat-panel" aria-labelledby="chat-title" hidden>`)
	code, body := send(h, http.MethodGet, "/pr/a/b/3/chat", nil)
	if code != http.StatusOK || !strings.Contains(body, `<ol class="chat-turns">
</ol>`) {
		t.Errorf("GET = %d %s", code, body)
	}
}

func TestChatRefused(t *testing.T) {
	h, q, j, m := chatSetup(t)
	m.run = chatRunnerOf("ok", "", nil)
	for _, tc := range []struct {
		name, item, question string
		code                 int
		want                 string
	}{
		{"blank", "f2", " \n", http.StatusBadRequest, "Enter a question"},
		{"too long", "f2", strings.Repeat("x", maxChatQuestion+1), http.StatusBadRequest, "The question is over 8 KiB"},
		{"unknown item", "zz", "Q", http.StatusNotFound, "No such item in the review results"},
	} {
		code, body := ask(h, tc.item, tc.question)
		if code != tc.code || !strings.Contains(body, tc.want) || !strings.Contains(body, `id="chat-panel"`) {
			t.Errorf("%s: %d %s", tc.name, code, body)
		}
	}
	if code, body := ask(h, "f2", strings.Repeat("x", maxChatQuestion)); code != http.StatusOK {
		t.Errorf("8 KiB question = %d %s", code, body)
	}
	if code, body := send(h, http.MethodGet, "/pr/a/b/3/chat?item=zz", nil); code != http.StatusNotFound || !strings.Contains(body, "No such item") {
		t.Errorf("GET unknown item = %d %s", code, body)
	}

	q.mu.Lock()
	j.Status = statusFailed
	q.mu.Unlock()
	if code, body := ask(h, "f2", "Q"); code != http.StatusConflict || !strings.Contains(body, "Chat needs a finished review") {
		t.Errorf("not done = %d %s", code, body)
	}
}

func TestChatBusy(t *testing.T) {
	h, _, _, m := chatSetup(t)
	started, release := make(chan bool), make(chan bool)
	m.run = func(ctx context.Context, agent, model, sessionID string, first bool, input, dir, tmp string) (string, string, *agentUsage, string, error) {
		started <- true
		<-release
		return "first", "t-1", nil, "", nil
	}
	done := make(chan string)
	go func() { _, body := ask(h, "f2", "Q1"); done <- body }()
	<-started
	code, body := ask(h, "f3", "Q2")
	if code != http.StatusConflict || !strings.Contains(body, "Wait for the current answer") || !strings.Contains(body, "Thinking…") ||
		!strings.Contains(body, ">Q2</textarea>") {
		t.Errorf("busy = %d %s", code, body)
	}
	close(release)
	if body := <-done; !strings.Contains(body, "first") {
		t.Errorf("first answer: %s", body)
	}
}

func TestChatAgentErrorsRenderInPanel(t *testing.T) {
	for _, tc := range []struct {
		name, body, want string
		timeout          time.Duration
		noAgent          bool
	}{
		{"exit", `echo boom >&2; exit 2`, "codex exited with status 2: boom", 0, false},
		{"missing", "", "codex not found in PATH", 0, true},
		{"timeout", `sleep 30`, "No answer within 10 minutes", 100 * time.Millisecond, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.noAgent {
				t.Setenv("PATH", t.TempDir())
			} else {
				fakeAgent(t, "codex", tc.body)
			}
			h, _, _, m := chatSetup(t)
			if tc.timeout > 0 {
				m.timeout = tc.timeout
			}
			code, body := ask(h, "f2", "Q")
			if code != http.StatusOK || !strings.Contains(body, tc.want) || !strings.Contains(body, ">Q</textarea>") {
				t.Errorf("ask = %d %s", code, body)
			}
			if page := pageOf(t, h); !strings.Contains(page, tc.want) {
				t.Errorf("page lacks the error")
			}
		})
	}
}

func TestChatIcon(t *testing.T) {
	h, q, j, _ := chatSetup(t)
	const icon = `aria-label="Ask the AI reviewer about this item"`
	q.mu.Lock()
	j.Resolved = []earlierItem{{ID: "f9", Commit: "old1234", Title: "Gone"}}
	q.mu.Unlock()
	include(t, h, "f2") // a draft in review does not change the AI row
	page := pageOf(t, h)
	items := checkItems(newReport("a/b", 3, q.statuses()["a/b#3"]), q.statuses()["a/b#3"], pendingPR{})
	if n := strings.Count(page, icon); n != len(items) || n == 0 {
		t.Errorf("%d chat icons, want one per AI row (%d)", n, len(items))
	}
	mustContain(t, page, `hx-get="/pr/a/b/3/chat?item=f2" hx-target="#chat-panel"`, "Gone")
	if _, body := send(h, http.MethodGet, "/pr/a/b/3/points/f2?view=diff", nil); !strings.Contains(body, icon) {
		t.Error("the diff view's point body has no chat icon")
	}
	q.mu.Lock()
	j.Status = statusFailed
	q.mu.Unlock()
	if page := pageOf(t, h); strings.Contains(page, icon) {
		t.Error("chat icon on a failed result")
	}
}

func TestChatMetricsLine(t *testing.T) {
	cost := 0.04
	for _, tc := range []struct {
		turn chatTurn
		want string
	}{
		{chatTurn{Agent: "claude", Model: "opus", WallMs: 14_200, Usage: &agentUsage{CostUSD: &cost}}, "claude · opus · 14s · $0.04"},
		{chatTurn{Agent: "codex", WallMs: 9000, Usage: &agentUsage{Models: []modelUsage{{Model: "gpt-5"}}, tokens: tokens{InputTokens: 12_000, OutputTokens: 300}}}, "codex · gpt-5 · 9s · 12.3k tokens · no price"},
		{chatTurn{Agent: "claude", WallMs: 500}, "claude · 500 ms · cost unknown"},
	} {
		if got := chatMetrics(tc.turn); got != tc.want {
			t.Errorf("chatMetrics = %q, want %q", got, tc.want)
		}
	}
}

// TestChatSessionEnds runs a fake codex that hangs, then fires each session-end hook: the agent's process group
// is killed, its question gets "The chat ended", and the temp dir and the rollout are removed. COMMENT ends nothing.
func TestChatSessionEnds(t *testing.T) {
	for _, tc := range []struct {
		name string
		fire func(t *testing.T, h http.Handler, q *reviewQueue)
		ends bool
	}{
		{"approve", func(t *testing.T, h http.Handler, q *reviewQueue) {
			if code, msg, redirect := postReview(h, reviewForm(q, "APPROVE", "confirm", "1")); redirect == "" {
				t.Fatalf("approve = %d %s", code, msg)
			}
		}, true},
		{"request changes", func(t *testing.T, h http.Handler, q *reviewQueue) {
			if code, msg, redirect := postReview(h, reviewForm(q, "REQUEST_CHANGES", "body", "fix")); redirect == "" {
				t.Fatalf("request changes = %d %s", code, msg)
			}
		}, true},
		{"uncertain post", func(t *testing.T, h http.Handler, q *reviewQueue) {}, true}, // fired below with a timed-out submit
		{"dashboard", func(t *testing.T, h http.Handler, q *reviewQueue) { send(h, http.MethodGet, "/", nil) }, true},
		{"other PR", func(t *testing.T, h http.Handler, q *reviewQueue) { send(h, http.MethodGet, "/pr/a/b/4", nil) }, true},
		{"rerun", func(t *testing.T, h http.Handler, q *reviewQueue) {
			send(h, http.MethodPost, "/rerun", url.Values{"repo": {"a/b"}, "number": {"3"}})
		}, true},
		{"prune", func(t *testing.T, h http.Handler, q *reviewQueue) {
			q.prune([]string{"a/b"}, pollSnapshot{PRs: []pullRequest{{Repo: "a/b", Number: 4}}})
		}, true},
		{"comment", func(t *testing.T, h http.Handler, q *reviewQueue) {
			if code, msg, redirect := postReview(h, reviewForm(q, "COMMENT", "body", "note")); redirect == "" {
				t.Fatalf("comment = %d %s", code, msg)
			}
		}, false},
		{"same PR page and failed submit", func(t *testing.T, h http.Handler, q *reviewQueue) {
			send(h, http.MethodGet, "/pr/a/b/3", nil)
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("CODEX_HOME", home)
			rollout := home + "/sessions/2026/12/03/rollout-2026-12-03T10-00-00-t-42.jsonl"
			rec := fakeAgent(t, "codex", `mkdir -p `+filepath.Dir(rollout)+` && touch `+rollout+`
echo '{"type":"thread.started","thread_id":"t-42"}'; echo $$ > $rec/pid; touch $rec/started; sleep 30`)
			h, q, _, fs := submitSetup(t, "")
			m, _, _ := testChat(t)
			q.chat = m
			done := make(chan string)
			go func() { _, body := ask(h, "f2", "Q"); done <- body }()
			for _, err := os.Stat(rec + "/started"); err != nil; _, err = os.Stat(rec + "/started") {
				time.Sleep(10 * time.Millisecond)
			}
			tmp := filepath.Dir(strings.TrimSpace(readFile(t, rec+"/cwd")))
			switch tc.name {
			case "uncertain post":
				fs.fn = func(ctx context.Context) (string, error) { <-ctx.Done(); return "", ctx.Err() }
				old := reviewTimeout
				reviewTimeout = 50 * time.Millisecond
				t.Cleanup(func() { reviewTimeout = old })
				postReview(h, reviewForm(q, "APPROVE", "confirm", "1"))
			case "same PR page and failed submit":
				fs.fn = func(context.Context) (string, error) { return "", errors.New("gh failed") }
				postReview(h, reviewForm(q, "APPROVE", "confirm", "1"))
				tc.fire(t, h, q)
			default:
				tc.fire(t, h, q)
			}
			if !tc.ends {
				if m.transcript("a/b#3") == nil {
					t.Fatal("the chat ended")
				}
				m.endAll()
				<-done
				return
			}
			if m.transcript("a/b#3") != nil {
				t.Error("the chat is still there")
			}
			if body := <-done; !strings.Contains(body, "The chat ended") {
				t.Errorf("the waiting question got %s", body)
			}
			pgid, err := strconv.Atoi(strings.TrimSpace(readFile(t, rec+"/pid")))
			if err != nil {
				t.Fatal(err)
			}
			for deadline := time.Now().Add(3 * time.Second); syscall.Kill(-pgid, 0) != syscall.ESRCH; time.Sleep(20 * time.Millisecond) {
				if time.Now().After(deadline) {
					syscall.Kill(-pgid, syscall.SIGKILL)
					t.Fatal("a process in the agent's process group survived")
				}
			}
			for _, p := range []string{tmp, rollout} {
				if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("%s not removed: %v", p, err)
				}
			}
		})
	}
}

// Each turn shows its issue line, numbered, above the question; a turn without an item says "General question".
func TestChatTurnIssueLine(t *testing.T) {
	v := chatView{Repo: "o/r", Number: 7, Open: true, Turns: []chatTurn{
		{Item: reconciliationItem{ID: "f1", No: 3, Title: "Missing nil check", File: "server.go", Line: 120}, Question: "Q1"},
		{Question: "Q2"},
		{Item: reconciliationItem{ID: "f2", No: 2, Title: "No file"}, Question: "Q3"},
		{Item: reconciliationItem{ID: "f3", No: 4, Title: "<b>", File: "a<.go"}, Question: "Q4"},
	}}
	var b strings.Builder
	if err := detailsTmpl.ExecuteTemplate(&b, "chat", v); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	prefix := `<p class="chat-about"><span class="visually-hidden">Question about </span>`
	prev := -1
	for _, c := range []struct{ about, q string }{
		{"#3 Missing nil check · server.go:120", "Q1"},
		{"General question", "Q2"},
		{"#2 No file", "Q3"},
		{"#4 &lt;b&gt; · a&lt;.go", "Q4"},
	} {
		a, q := strings.Index(out, prefix+c.about+"</p>"), strings.Index(out, `<p class="chat-q">`+c.q+"</p>")
		if a < 0 || q < 0 || a > q || a < prev {
			t.Errorf("issue line %q not directly before question %q in\n%s", c.about, c.q, out)
		}
		prev = q
	}
}

// chatItems carries the list number, and the agent's JSON has it as "no"; checked marks do not renumber.
func TestChatItemsNo(t *testing.T) {
	st := chatStatus()
	items := chatItems(st)
	if len(items) == 0 {
		t.Fatal("no items")
	}
	first := chatFirstInput("P", chatPR, st, workspace{}, items, "")
	for i, it := range items {
		if it.No != i+1 {
			t.Errorf("item %d (%s): No = %d, want %d", i, it.ID, it.No, i+1)
		}
		no := fmt.Sprintf(`"no":%d`, i+1)
		if out := chatQuestion(it, "q"); !strings.Contains(out, no) {
			t.Errorf("chatQuestion(%s) has no %s: %s", it.ID, no, out)
		}
		if !strings.Contains(first, no) {
			t.Errorf("chatFirstInput has no %s", no)
		}
	}
	checked := checkItems(newReport("", 0, st), st, pendingPR{Checked: []pendingCheck{{items[0].ID, items[0].File, items[0].Line, items[0].Description}}})
	again := chatItems(st)
	for i, it := range items {
		if again[i].ID != it.ID || again[i].No != it.No || checked[i].ID != it.ID || checked[i].No != it.No {
			t.Errorf("row %d: %s/%d, again %s/%d, with checks %s/%d", i, it.ID, it.No, again[i].ID, again[i].No, checked[i].ID, checked[i].No)
		}
	}
}

// The reconciliation input never carries the chat's list number.
func TestReconciliationInputNoNumber(t *testing.T) {
	out := reconciliationInput("P", chatPR, "abc", "DESC", "", "DIFF", reconciliationItems(chatStatus()), nil)
	if !strings.Contains(out, `"id":"f0"`) || strings.Contains(out, `"no"`) {
		t.Errorf("reconciliation input has a \"no\" key or no items:\n%s", out)
	}
}
