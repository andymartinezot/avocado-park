// Package hc lets avocado-park work in the Herdr desktop app, whose terminals
// run in herdr-core. It speaks to herdr-core through its `hc` command and to
// the app window through `herdr-app`, and answers in the herdr package's
// types, so the rest of avocado-park works on either backend.
//
// A terminal is a pane: its address (t7) is the pane id, and the app's
// herdr.space and herdr.tab labels give its workspace and tab. Terminals
// without a herdr.space label are not in any of the app's tabs (workers an
// agent started, another program's), so they are left out.
package hc

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/andymartinezot/avocado-park/internal/herdr"
)

// Labels the Herdr app puts on the terminals it shows.
const (
	labelSpace = "herdr.space"
	labelTab   = "herdr.tab"
	labelWhere = "where" // "Space name / Tab name"
)

// apps maps the program names agents report (OSC 7501 `app`) to agent kinds.
var apps = map[string]string{"claude-code": "claude", "claude": "claude", "codex": "codex", "opencode": "opencode"}

// Runner runs a program and returns its standard output.
type Runner func(name string, args ...string) ([]byte, error)

// Client talks to herdr-core and, when its window is open, the Herdr app.
type Client struct {
	HC  string // the hc binary
	App string // the herdr-app binary; "" when the window isn't reachable
	// ClaudeDir is Claude Code's config folder: its sessions/<pid>.json give
	// a Claude pane's session id, which herdr-core doesn't know.
	ClaudeDir string
	Run       Runner
	Now       func() time.Time
	Sleep     func(time.Duration)
}

// Available reports whether herdr-core can be used: hc is installed.
func Available() bool { return Binary() != "" }

// Binary is the hc to run: $HC_BIN, hc on PATH, or herdr-core's install folder.
func Binary() string {
	if b := os.Getenv("HC_BIN"); b != "" {
		return b
	}
	if b, err := exec.LookPath("hc"); err == nil {
		return b
	}
	if home, err := os.UserHomeDir(); err == nil {
		if b := filepath.Join(home, ".local", "bin", "hc"); isExec(b) {
			return b
		}
	}
	return ""
}

// AppBinary is the herdr-app to ask about spaces and tabs, or "" when no app
// window answers here: its socket in $HERDR_APP_HOME or ~/.config/herdr-app.
func AppBinary() string {
	home := os.Getenv("HERDR_APP_HOME")
	if home == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		home = filepath.Join(h, ".config", "herdr-app")
	}
	if _, err := os.Stat(filepath.Join(home, "herdr-app.sock")); err != nil {
		return ""
	}
	if b, err := exec.LookPath("herdr-app"); err == nil {
		return b
	}
	if h, err := os.UserHomeDir(); err == nil {
		if b := filepath.Join(h, ".local", "bin", "herdr-app"); isExec(b) {
			return b
		}
	}
	return ""
}

func isExec(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir() && st.Mode()&0o111 != 0
}

// New returns a client for herdr-core, failing early if hc is not installed.
func New(claudeDir string) (*Client, error) {
	b := Binary()
	if b == "" {
		return nil, errors.New("hc (herdr-core) not found: is the Herdr app installed?")
	}
	return &Client{HC: b, App: AppBinary(), ClaudeDir: claudeDir, Run: run, Now: time.Now, Sleep: time.Sleep}, nil
}

func run(name string, args ...string) ([]byte, error) {
	var out, errb bytes.Buffer
	c := exec.Command(name, args...)
	c.Stdout, c.Stderr = &out, &errb
	if err := c.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = strings.TrimSpace(out.String())
		}
		return out.Bytes(), &runError{err: err, msg: msg}
	}
	return out.Bytes(), nil
}

type runError struct {
	err error
	msg string
}

func (e *runError) Error() string {
	if e.msg == "" {
		return e.err.Error()
	}
	return e.msg
}

func (c *Client) hc(args ...string) ([]byte, error) { return c.Run(c.HC, args...) }

// terminal is the part of `hc get --json` avocado-park reads.
type terminal struct {
	Address    string            `json:"address"`
	State      string            `json:"state"`
	Cwd        string            `json:"cwd"`
	Name       *string           `json:"name"`
	Title      string            `json:"title"`
	Labels     map[string]string `json:"labels"`
	Foreground *struct {
		PID  int      `json:"pid"`
		Argv []string `json:"argv"`
		Name string   `json:"name"`
		Cwd  string   `json:"cwd"`
	} `json:"foreground"`
	Status *struct {
		App   string `json:"app"`
		State string `json:"state"`
	} `json:"status"`
}

// notFound is how herdr reports a missing pane, which park checks for.
func notFound(id string) error {
	return &herdr.Error{Code: "pane_not_found", Message: "terminal " + id + " is gone"}
}

func (c *Client) get(id string) (terminal, error) {
	out, err := c.hc("get", id, "--json")
	var t terminal
	if err != nil {
		var r struct {
			Error struct {
				Kind string `json:"kind"`
			} `json:"error"`
		}
		if json.Unmarshal(out, &r) == nil && r.Error.Kind == "not_found" || strings.Contains(err.Error(), "not_found") ||
			strings.Contains(err.Error(), "was removed") || strings.Contains(err.Error(), "no terminal") {
			return t, notFound(id)
		}
		return t, fmt.Errorf("hc get %s: %w", id, err)
	}
	if err := json.Unmarshal(out, &t); err != nil {
		return t, fmt.Errorf("hc get %s: %w", id, err)
	}
	if t.State != "" && t.State != "live" {
		return t, notFound(id)
	}
	return t, nil
}

// live lists the live terminals that sit in one of the app's tabs.
func (c *Client) live() ([]terminal, error) {
	out, err := c.hc("ls", "--json")
	if err != nil {
		return nil, fmt.Errorf("hc ls: %w", err)
	}
	var r struct {
		Terminals []struct {
			Address string `json:"address"`
		} `json:"terminals"`
	}
	if err := json.Unmarshal(out, &r); err != nil {
		return nil, fmt.Errorf("hc ls: %w", err)
	}
	var ts []terminal
	for _, s := range r.Terminals {
		t, err := c.get(s.Address)
		if herdr.IsCode(err, "pane_not_found") {
			continue // gone since the listing
		}
		if err != nil {
			return nil, err
		}
		if t.Labels[labelSpace] != "" {
			ts = append(ts, t)
		}
	}
	return ts, nil
}

// pane turns a terminal into herdr's pane shape.
func (c *Client) pane(t terminal) herdr.Pane {
	p := herdr.Pane{
		PaneID:                t.Address,
		WorkspaceID:           t.Labels[labelSpace],
		TabID:                 t.Labels[labelTab],
		Cwd:                   t.Cwd,
		TerminalTitleStripped: t.Title,
	}
	if t.Name != nil {
		p.Label = *t.Name
	}
	var argv0 string
	if f := t.Foreground; f != nil {
		p.ForegroundCwd = f.Cwd
		if len(f.Argv) > 0 {
			argv0 = filepath.Base(f.Argv[0])
		}
	}
	// The agent's own report names it. herdr-core clears it once the shell is
	// back in front, so an agent that exited reads as a plain shell.
	if t.Status != nil {
		if kind, ok := apps[t.Status.App]; ok {
			p.Agent, p.AgentStatus = kind, t.Status.State
		}
	}
	// An agent that doesn't report: found by its program, its state unknown.
	if p.Agent == "" {
		if kind, ok := apps[argv0]; ok {
			p.Agent, p.AgentStatus = kind, "unknown"
		}
	}
	if p.Agent == "claude" && t.Foreground != nil {
		if id := c.claudeSession(t.Foreground.PID); id != "" {
			p.AgentSession = &herdr.AgentSession{Kind: "id", Value: id}
		}
	}
	return p
}

// claudeSession reads the session id Claude Code wrote for its process.
func (c *Client) claudeSession(pid int) string {
	if c.ClaudeDir == "" || pid <= 0 {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(c.ClaudeDir, "sessions", strconv.Itoa(pid)+".json"))
	if err != nil {
		return ""
	}
	var s struct {
		PID       int    `json:"pid"`
		SessionID string `json:"sessionId"`
	}
	if json.Unmarshal(b, &s) != nil || s.PID != pid {
		return ""
	}
	return s.SessionID
}

// focused is the terminal the app window shows focused, or "".
func (c *Client) focused() string {
	if c.App == "" {
		return ""
	}
	out, err := c.Run(c.App, "status")
	if err != nil {
		return ""
	}
	var s struct {
		FocusedPane string `json:"focused_pane"`
	}
	if json.Unmarshal(out, &s) != nil || s.FocusedPane == "" {
		return ""
	}
	l, err := c.layout()
	if err != nil {
		return ""
	}
	for _, sp := range l.Spaces {
		for _, tb := range sp.Tabs {
			for _, t := range tb.Terminals {
				if t.Pane == s.FocusedPane {
					return t.Terminal
				}
			}
		}
	}
	return ""
}

// Agents lists the panes where an agent runs.
func (c *Client) Agents() ([]herdr.Pane, error) {
	ts, err := c.live()
	if err != nil {
		return nil, err
	}
	focus := c.focused()
	var out []herdr.Pane
	for _, t := range ts {
		if p := c.pane(t); p.Agent != "" {
			p.Focused = p.PaneID == focus
			out = append(out, p)
		}
	}
	return out, nil
}

// Panes lists every pane.
func (c *Client) Panes() ([]herdr.Pane, error) {
	ts, err := c.live()
	if err != nil {
		return nil, err
	}
	out := make([]herdr.Pane, len(ts))
	for i, t := range ts {
		out[i] = c.pane(t)
	}
	return out, nil
}

// Pane returns one pane. A terminal that is gone, or not in any tab, is
// reported as herdr's pane_not_found.
func (c *Client) Pane(id string) (herdr.Pane, error) {
	t, err := c.get(id)
	if err != nil {
		return herdr.Pane{}, err
	}
	if t.Labels[labelSpace] == "" {
		return herdr.Pane{}, notFound(id)
	}
	return c.pane(t), nil
}

// ForegroundProcesses returns the pane's foreground program. herdr-core
// reports the process group's leader, which is what avocado-park checks.
func (c *Client) ForegroundProcesses(pane string) ([]herdr.Process, error) {
	t, err := c.get(pane)
	if err != nil {
		return nil, err
	}
	f := t.Foreground
	if f == nil {
		return nil, nil
	}
	p := herdr.Process{PID: f.PID, Name: f.Name, Cwd: f.Cwd}
	if len(f.Argv) > 0 {
		p.Argv0 = f.Argv[0]
	}
	return []herdr.Process{p}, nil
}

// appLayout is the part of `herdr-app ls` avocado-park reads.
type appLayout struct {
	Spaces []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		Tabs []struct {
			ID        string `json:"id"`
			Name      string `json:"name"`
			Terminals []struct {
				Terminal string `json:"terminal"`
				Pane     string `json:"pane"`
			} `json:"terminals"`
		} `json:"tabs"`
	} `json:"spaces"`
}

func (c *Client) layout() (appLayout, error) {
	var l appLayout
	if c.App == "" {
		return l, errors.New("the Herdr app window is not open")
	}
	out, err := c.Run(c.App, "ls")
	if err != nil {
		return l, fmt.Errorf("herdr-app ls: %w", err)
	}
	return l, json.Unmarshal(out, &l)
}

// names returns space and tab names by id: from the app window when it is
// open, else from the `where` label the app keeps on each terminal.
func (c *Client) names() (spaces, tabs map[string]string, err error) {
	spaces, tabs = map[string]string{}, map[string]string{}
	if l, lerr := c.layout(); lerr == nil {
		for _, s := range l.Spaces {
			spaces[s.ID] = s.Name
			for _, t := range s.Tabs {
				tabs[t.ID] = t.Name
			}
		}
		return spaces, tabs, nil
	}
	ts, err := c.live()
	if err != nil {
		return nil, nil, err
	}
	for _, t := range ts {
		space, tab, ok := strings.Cut(t.Labels[labelWhere], " / ")
		if !ok {
			continue
		}
		if id := t.Labels[labelSpace]; id != "" && spaces[id] == "" {
			spaces[id] = space
		}
		if id := t.Labels[labelTab]; id != "" && tabs[id] == "" {
			tabs[id] = tab
		}
	}
	return spaces, tabs, nil
}

// Workspaces lists the app's spaces.
func (c *Client) Workspaces() ([]herdr.Workspace, error) {
	spaces, _, err := c.names()
	if err != nil {
		return nil, err
	}
	out := make([]herdr.Workspace, 0, len(spaces))
	for id, name := range spaces {
		out = append(out, herdr.Workspace{WorkspaceID: id, Label: name})
	}
	return out, nil
}

// Tabs lists the app's tabs.
func (c *Client) Tabs() ([]herdr.Tab, error) {
	_, tabs, err := c.names()
	if err != nil {
		return nil, err
	}
	out := make([]herdr.Tab, 0, len(tabs))
	for id, name := range tabs {
		out = append(out, herdr.Tab{TabID: id, Label: name})
	}
	return out, nil
}

// send pastes text into a terminal and presses Enter. herdr-core waits for a
// quiet moment first, and refuses a program that is blocked on a question.
func (c *Client) send(t, text string) error {
	if _, err := c.hc("send", t, text); err != nil {
		if _, gerr := c.get(t); herdr.IsCode(gerr, "pane_not_found") {
			return gerr
		}
		return fmt.Errorf("hc send %s: %w", t, err)
	}
	return nil
}

// Prompt submits text plus Enter to an agent.
func (c *Client) Prompt(target, text string) error { return c.send(target, text) }

// RunInPane types a command line into a pane and presses Enter.
func (c *Client) RunInPane(pane, line string) error { return c.send(pane, line) }

// StartAgent types the agent's command line into a pane that sits at a shell
// prompt, then waits until the agent reports that it is ready for input.
// name is herdr's agent name, which herdr-core has no use for.
func (c *Client) StartAgent(_, kind, pane string, args []string, timeout time.Duration) error {
	for _, a := range args {
		if a == "" || strings.ContainsAny(a, " \t\n'\"\\$`;&|<>()*?[]{}~#!") {
			return fmt.Errorf("refusing to type argument %q", a)
		}
	}
	if err := c.send(pane, strings.Join(append([]string{kind}, args...), " ")); err != nil {
		return err
	}
	deadline := c.Now().Add(timeout)
	for {
		p, err := c.Pane(pane)
		if err != nil {
			return err
		}
		if p.Agent == kind && (p.AgentStatus == "idle" || p.AgentStatus == "done") {
			return nil
		}
		if !c.Now().Before(deadline) {
			if p.Agent == "" {
				return fmt.Errorf("%s did not start in %s within %s", kind, pane, timeout)
			}
			return fmt.Errorf("%s in %s is %s, not ready, after %s", kind, pane, p.AgentStatus, timeout)
		}
		c.Sleep(250 * time.Millisecond)
	}
}

// CreateTab opens a new tab in a space and returns its terminal. Through the
// app window when it is open; else herdr-core starts a shell with the app's
// labels for a new tab, which the app shows once it opens.
func (c *Client) CreateTab(workspace, cwd, label string) (string, error) {
	if c.App != "" {
		args := []string{"do", "tab.new", "--focus", "false"}
		if workspace != "" {
			args = append(args, "--space", workspace)
		}
		if cwd != "" {
			args = append(args, "--folder", cwd)
		}
		if label != "" {
			args = append(args, "--name", label)
		}
		out, err := c.Run(c.App, args...)
		if err != nil {
			return "", fmt.Errorf("herdr-app tab.new: %w", err)
		}
		var r struct {
			Terminal string `json:"terminal"`
			Error    string `json:"error"`
		}
		if err := json.Unmarshal(out, &r); err != nil || r.Terminal == "" {
			return "", fmt.Errorf("herdr-app tab.new: %s", cmp.Or(r.Error, strings.TrimSpace(string(out))))
		}
		return r.Terminal, nil
	}
	if workspace == "" {
		return "", errors.New("no space given and the Herdr app window is not open")
	}
	args := []string{"run", "--bg", "--json", "--keep", "--no-parent",
		"--label", labelSpace + "=" + workspace,
		"--label", labelTab + "=tb" + strconv.FormatInt(c.Now().UnixNano(), 36)}
	if cwd != "" {
		args = append(args, "--cwd", cwd)
	}
	out, err := c.hc(args...)
	if err != nil {
		return "", fmt.Errorf("hc run: %w", err)
	}
	var r struct {
		Address string `json:"address"`
	}
	if err := json.Unmarshal(out, &r); err != nil || r.Address == "" {
		return "", fmt.Errorf("hc run: %s", strings.TrimSpace(string(out)))
	}
	// Give the shell a moment to show its prompt before anything is typed.
	c.Sleep(500 * time.Millisecond)
	return r.Address, nil
}

// FocusPane shows a terminal's pane in the app window.
func (c *Client) FocusPane(pane string) error {
	if c.App == "" {
		return errors.New("the Herdr app window is not open")
	}
	out, err := c.Run(c.App, "do", "pane.focus", "--terminal", pane)
	if err != nil {
		return fmt.Errorf("herdr-app pane.focus: %w", err)
	}
	var r struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(out, &r) == nil && r.Error != "" {
		return errors.New(r.Error)
	}
	return nil
}

// ClosePane ends a pane's terminal, which closes its pane (and its tab, when
// it was the last one).
func (c *Client) ClosePane(pane string) error {
	if _, err := c.hc("kill", pane); err != nil {
		if _, gerr := c.get(pane); herdr.IsCode(gerr, "pane_not_found") {
			return gerr
		}
		return fmt.Errorf("hc kill %s: %w", pane, err)
	}
	return nil
}

// Notify is a no-op: the Herdr app has no command for a toast from outside.
// Results still print where avocado-park was run.
func (c *Client) Notify(title, body string) error { return nil }
