//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// startCore starts a private herdr-core (the Herdr app's terminals) with its
// own HOME, state folder and session name, so the core you work in is never
// touched, and points avocado-park at it. No app window runs: avocado-park
// takes names from the terminals' labels and opens tabs through the core.
func startCore(t *testing.T) (*env, string) {
	t.Helper()
	hcBin, err := exec.LookPath("hc")
	if err != nil {
		if home, herr := os.UserHomeDir(); herr == nil {
			hcBin = filepath.Join(home, ".local", "bin", "hc")
		}
		if _, err := os.Stat(hcBin); err != nil {
			t.Skip("hc (herdr-core) is not installed")
		}
	}
	e := start(t)
	state := filepath.Join(e.home, ".local", "state")
	// Built from nothing like start's: no HERDR_* (that would pick the TUI)
	// and no HC_* from the terminal running the test (the real core).
	e.vars = []string{
		"HOME=" + e.home,
		"XDG_CONFIG_HOME=" + filepath.Join(e.home, ".config"),
		"XDG_STATE_HOME=" + state,
		"XDG_RUNTIME_DIR=" + filepath.Join(e.dir, "run"),
		"HC_SESSION=avocado-e2e",
		"PATH=" + strings.Join([]string{filepath.Dir(e.park), filepath.Dir(hcBin), "/usr/bin", "/bin"}, ":"),
		"TERM=xterm-256color",
		"SHELL=/bin/zsh",
		"CLAUDE_CONFIG_DIR=" + filepath.Join(e.home, ".claude"),
		"FAKE_AGENT_LOG=" + filepath.Join(e.dir, "agent.log"),
	}
	e.run(hcBin, "server", "start")
	t.Cleanup(func() { _ = e.cmd(hcBin, "server", "stop").Run() })
	// Nothing below runs unless this is really the private core: its state
	// is in the private folder, and it has no terminals yet.
	if _, err := os.Stat(filepath.Join(state, "herdr-core", "avocado-e2e", "core.json")); err != nil {
		t.Fatalf("not talking to a private herdr-core: %v", err)
	}
	if ls := e.run(hcBin, "ls", "--json"); !strings.Contains(ls, `"terminals":[]`) {
		t.Fatalf("the private herdr-core already has terminals:\n%s", ls)
	}
	return e, hcBin
}

// shell starts a shell in a new pane of the app's e2e space and tab.
func shell(e *env, hcBin, name string) string {
	e.t.Helper()
	var r struct {
		Address string `json:"address"`
	}
	out := e.run(hcBin, "run", "--bg", "--json", "--keep", "--no-parent", "--cwd", e.home, "--name", name,
		"--label", "herdr.space=spe2e", "--label", "herdr.tab=tbe2e", "--label", "where=e2e-ws / e2e-tab", "--", "/bin/zsh")
	if err := json.Unmarshal([]byte(out), &r); err != nil || r.Address == "" {
		e.t.Fatalf("hc run: %v\n%s", err, out)
	}
	return r.Address
}

func TestLifecycleCore(t *testing.T) {
	e, hcBin := startCore(t)
	hc := func(args ...string) string { t.Helper(); return e.run(hcBin, args...) }
	live := func() []string {
		var r struct {
			Terminals []struct {
				Address string `json:"address"`
			} `json:"terminals"`
		}
		if err := json.Unmarshal([]byte(hc("ls", "--json")), &r); err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, x := range r.Terminals {
			ids = append(ids, x.Address)
		}
		return ids
	}

	parkedFile := filepath.Join(e.home, ".local", "state", "avocado-park", "parked.json")
	write(t, parkedFile, read(t, filepath.Join("..", "testdata", "parked-v0.1.0.json")))

	pane := shell(e, hcBin, "e2e-pane")
	side := shell(e, hcBin, "e2e-side")

	const id = "e2e-session-0001"
	hc("send", pane, "claude")
	e.waitFor("the agent to be idle", func() bool {
		r, ok := e.session(id)
		return ok && r.Status == "idle"
	})
	r, _ := e.session(id)
	if r.PaneID != pane || r.Workspace != "e2e-ws" || r.Tab != "e2e-tab" || r.PaneLabel != "e2e-pane" {
		t.Fatalf("live row: %+v", r)
	}

	// Park: the agent exits, the pane stays.
	e.avocado("park", id)
	e.waitFor("the session to be parked", func() bool {
		r, ok := e.session(id)
		return ok && r.Status == "parked" && r.PaneExists
	})
	if !slices.Contains(live(), pane) {
		t.Fatal("park closed the pane")
	}

	// Unpark: the same session comes back in the same pane.
	e.avocado("unpark", id)
	e.waitFor("the session to be back", func() bool {
		r, ok := e.session(id)
		return ok && r.Status == "idle" && r.PaneID == pane
	})
	if log := read(t, filepath.Join(e.dir, "agent.log")); !strings.Contains(log, "--resume "+id) {
		t.Fatalf("not resumed:\n%s", log)
	}

	// Park again, then resume once its pane is gone: a new tab in the space.
	e.avocado("park", id)
	e.waitFor("the session to be parked", func() bool {
		r, ok := e.session(id)
		return ok && r.Status == "parked"
	})
	hc("kill", pane)
	e.waitFor("the pane to go", func() bool { return !slices.Contains(live(), pane) })
	before := live()
	e.avocado("unpark", id)
	var moved string
	e.waitFor("the session in a new tab", func() bool {
		r, ok := e.session(id)
		moved = r.PaneID
		return ok && r.Status == "idle" && !slices.Contains(before, r.PaneID)
	})
	if r, _ := e.session(id); r.Workspace != "e2e-ws" {
		t.Errorf("resumed outside its space: %+v", r)
	}

	// Close from the real panel, with real keys: x asks, n cancels, y closes.
	if out := e.avocado("close", "--dry-run", id); !strings.Contains(out, "would close") {
		t.Fatalf("dry run: %s", out)
	}
	hc("send", side, e.park+" panel")
	screen := func() string { return hc("read", side) }
	e.waitFor("the panel", func() bool { return strings.Contains(screen(), "e2e-agent") })
	hc("keys", side, "x")
	e.waitFor("the question", func() bool { return strings.Contains(screen(), "y/n") })
	hc("keys", side, "n")
	e.waitFor("the cancel", func() bool { return strings.Contains(screen(), "cancelled") })
	if !slices.Contains(live(), moved) {
		t.Fatal("n closed the pane")
	}
	hc("keys", side, "x")
	e.waitFor("the question", func() bool { return strings.Contains(screen(), "y/n") })
	hc("keys", side, "y")
	e.waitFor("the pane to close", func() bool { return !slices.Contains(live(), moved) })
	e.waitFor("the session to leave the list", func() bool {
		_, ok := e.session(id)
		return !ok
	})
	hc("keys", side, "q")

	if !slices.Contains(live(), side) {
		t.Error("the other pane was closed too")
	}
	for _, name := range []string{"eks-cluster", "no-kind"} {
		if s := read(t, parkedFile); !strings.Contains(s, fmt.Sprintf("%q", name)) {
			t.Errorf("%s is gone from the parked list:\n%s", name, s)
		}
	}
}
