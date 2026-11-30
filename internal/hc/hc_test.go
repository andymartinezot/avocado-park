package hc

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/andymartinezot/avocado-park/internal/herdr"
)

// fakeCore answers hc and herdr-app as herdr-core and the app window would,
// from a table of terminals.
type fakeCore struct {
	terms map[string]map[string]any // address → `hc get --json`
	app   string                    // `herdr-app ls` output; "" when no window
	calls []string
	// onSend runs on `hc send`, to play the agent.
	onSend func(t, text string)
}

func (f *fakeCore) run(name string, args ...string) ([]byte, error) {
	f.calls = append(f.calls, filepath.Base(name)+" "+strings.Join(args, " "))
	if filepath.Base(name) == "herdr-app" {
		switch args[0] {
		case "ls":
			return []byte(f.app), nil
		case "status":
			return []byte(`{"focused_pane":"p2"}`), nil
		case "do":
			if args[1] == "tab.new" {
				return []byte(`{"space":"s1","tab":"tb9","terminal":"t9"}`), nil
			}
			return []byte(`{}`), nil
		}
	}
	switch args[0] {
	case "ls":
		var ts []map[string]string
		for _, a := range slices.Sorted(func(yield func(string) bool) {
			for k := range f.terms {
				if !yield(k) {
					return
				}
			}
		}) {
			ts = append(ts, map[string]string{"address": a})
		}
		return json.Marshal(map[string]any{"terminals": ts})
	case "get":
		t, ok := f.terms[args[1]]
		if !ok {
			return []byte(`{"error":{"kind":"not_found","message":"` + args[1] + ` was removed"}}`), errors.New(args[1] + " was removed")
		}
		return json.Marshal(t)
	case "send":
		if _, ok := f.terms[args[1]]; !ok {
			return nil, errors.New("not_found")
		}
		if f.onSend != nil {
			f.onSend(args[1], args[2])
		}
		return nil, nil
	case "kill":
		delete(f.terms, args[1])
		return nil, nil
	case "run":
		return []byte(`{"address":"t20"}`), nil
	}
	return nil, fmt.Errorf("unexpected %v", args)
}

func term(addr, space, tab, where string, fg []string, pid int, status map[string]string) map[string]any {
	t := map[string]any{
		"address": addr, "state": "live", "cwd": "/home/u", "title": "a title", "name": nil,
		"labels":     map[string]string{"herdr.space": space, "herdr.tab": tab, "where": where},
		"foreground": map[string]any{"argv": fg, "pid": pid, "name": filepath.Base(fg[0]), "cwd": "/home/u/repo"},
		"status":     nil,
	}
	if status != nil {
		t["status"] = status
	}
	return t
}

func newClient(t *testing.T, f *fakeCore) *Client {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "sessions"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sessions", "42.json"), []byte(`{"pid":42,"sessionId":"sess-1234"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(0, 0)
	c := &Client{HC: "hc", ClaudeDir: dir, Run: f.run,
		Now: func() time.Time { return now }, Sleep: func(d time.Duration) { now = now.Add(d) }}
	if f.app != "" {
		c.App = "herdr-app"
	}
	return c
}

func core() *fakeCore {
	return &fakeCore{terms: map[string]map[string]any{
		"t1": term("t1", "s1", "tb1", "Work / api", []string{"claude", "-r"}, 42, map[string]string{"app": "claude-code", "state": "idle"}),
		"t2": term("t2", "s1", "tb2", "Work / shell", []string{"/bin/zsh", "-l"}, 7, nil),
		"t3": term("t3", "", "", "", []string{"claude"}, 43, map[string]string{"app": "claude-code", "state": "working"}), // a worker, in no tab
		"t4": term("t4", "s2", "tb3", "Home / notes", []string{"codex"}, 44, map[string]string{"app": "codex", "state": "working"}),
	}}
}

func TestAgentsAndPanes(t *testing.T) {
	f := core()
	c := newClient(t, f)
	agents, err := c.Agents()
	if err != nil {
		t.Fatal(err)
	}
	if len(agents) != 2 {
		t.Fatalf("agents: %+v", agents)
	}
	a := agents[0]
	if a.PaneID != "t1" || a.Agent != "claude" || a.AgentStatus != "idle" || a.SessionID() != "sess-1234" ||
		a.WorkspaceID != "s1" || a.TabID != "tb1" || a.ForegroundCwd != "/home/u/repo" || a.Cwd != "/home/u" {
		t.Errorf("claude pane: %+v", a)
	}
	if b := agents[1]; b.PaneID != "t4" || b.Agent != "codex" || b.SessionID() != "" {
		t.Errorf("codex pane: %+v", b)
	}
	panes, _ := c.Panes()
	if len(panes) != 3 || panes[1].Agent != "" {
		t.Errorf("panes: %+v", panes)
	}
}

func TestAgentFoundByProgramWithoutReport(t *testing.T) {
	f := core()
	f.terms["t2"] = term("t2", "s1", "tb2", "Work / old", []string{"/usr/local/bin/claude"}, 42, nil)
	p, err := newClient(t, f).Pane("t2")
	if err != nil {
		t.Fatal(err)
	}
	if p.Agent != "claude" || p.AgentStatus != "unknown" {
		t.Errorf("pane: %+v", p)
	}
}

func TestGoneAndUntabbedArePaneNotFound(t *testing.T) {
	c := newClient(t, core())
	for _, id := range []string{"t99", "t3"} {
		if _, err := c.Pane(id); !herdr.IsCode(err, "pane_not_found") {
			t.Errorf("%s: %v", id, err)
		}
	}
	if _, err := c.ForegroundProcesses("t99"); !herdr.IsCode(err, "pane_not_found") {
		t.Errorf("foreground of a gone terminal: %v", err)
	}
}

func TestNamesFromWhereWithoutApp(t *testing.T) {
	c := newClient(t, core())
	ws, _ := c.Workspaces()
	tabs, _ := c.Tabs()
	got := map[string]string{}
	for _, w := range ws {
		got[w.WorkspaceID] = w.Label
	}
	for _, tb := range tabs {
		got[tb.TabID] = tb.Label
	}
	want := map[string]string{"s1": "Work", "s2": "Home", "tb1": "api", "tb2": "shell", "tb3": "notes"}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q (all: %v)", k, got[k], v, got)
		}
	}
}

func TestNamesAndFocusFromApp(t *testing.T) {
	f := core()
	f.app = `{"spaces":[{"id":"s1","name":"🌟 - Work / main","tabs":[{"id":"tb1","name":"api","terminals":[{"terminal":"t1","pane":"p1"}]},{"id":"tb2","name":"shell","terminals":[{"terminal":"t2","pane":"p2"}]}]}]}`
	f.terms["t2"] = term("t2", "s1", "tb2", "x / y", []string{"claude"}, 42, map[string]string{"app": "claude-code", "state": "idle"})
	c := newClient(t, f)
	ws, _ := c.Workspaces()
	if len(ws) != 1 || ws[0].Label != "🌟 - Work / main" {
		t.Errorf("workspaces: %+v", ws)
	}
	agents, _ := c.Agents()
	for _, a := range agents {
		if a.Focused != (a.PaneID == "t2") {
			t.Errorf("focus: %+v", a)
		}
	}
}

func TestStartAgentWaitsUntilReady(t *testing.T) {
	f := core()
	f.onSend = func(id, text string) {
		if text != "claude --resume sess-1234" {
			t.Errorf("typed %q", text)
		}
		f.terms[id] = term(id, "s1", "tb2", "Work / shell", []string{"claude", "--resume", "sess-1234"}, 42, map[string]string{"app": "claude-code", "state": "idle"})
	}
	c := newClient(t, f)
	if err := c.StartAgent("x", "claude", "t2", []string{"--resume", "sess-1234"}, time.Minute); err != nil {
		t.Fatal(err)
	}
}

func TestStartAgentTimesOut(t *testing.T) {
	c := newClient(t, core())
	err := c.StartAgent("x", "claude", "t2", []string{"--resume", "sess-1234"}, 5*time.Second)
	if err == nil || !strings.Contains(err.Error(), "did not start") {
		t.Fatalf("err = %v", err)
	}
}

func TestStartAgentRefusesUnsafeArgs(t *testing.T) {
	f := core()
	c := newClient(t, f)
	if err := c.StartAgent("x", "claude", "t2", []string{"--resume", "a;rm -rf ~"}, time.Second); err == nil {
		t.Fatal("typed an unsafe argument")
	}
	for _, call := range f.calls {
		if strings.HasPrefix(call, "hc send") {
			t.Fatalf("sent: %s", call)
		}
	}
}

func TestCreateTab(t *testing.T) {
	f := core()
	f.app = `{"spaces":[]}`
	c := newClient(t, f)
	pane, err := c.CreateTab("s1", "/home/u/repo", "api")
	if err != nil || pane != "t9" {
		t.Fatalf("app tab: %q %v", pane, err)
	}
	if last := f.calls[len(f.calls)-1]; last != "herdr-app do tab.new --focus false --space s1 --folder /home/u/repo --name api" {
		t.Errorf("call: %s", last)
	}

	// No window: herdr-core starts a shell labeled for a new tab in the space.
	f.app = ""
	c = newClient(t, f)
	pane, err = c.CreateTab("s1", "/home/u/repo", "api")
	if err != nil || pane != "t20" {
		t.Fatalf("core tab: %q %v", pane, err)
	}
	last := f.calls[len(f.calls)-1]
	if !strings.HasPrefix(last, "hc run --bg --json --keep --no-parent --label herdr.space=s1 --label herdr.tab=tb") || !strings.HasSuffix(last, "--cwd /home/u/repo") {
		t.Errorf("call: %s", last)
	}
	if _, err := c.CreateTab("", "/x", "y"); err == nil {
		t.Error("a tab with no space and no window")
	}
}

func TestClosePaneKillsTheTerminal(t *testing.T) {
	f := core()
	c := newClient(t, f)
	if err := c.ClosePane("t2"); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.terms["t2"]; ok {
		t.Error("terminal still there")
	}
}
