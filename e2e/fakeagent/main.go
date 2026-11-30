// Command fakeagent stands in for an agent in the end-to-end tests. Built under
// the agent's name, it does what avocado-park relies on: it writes a session
// file, tells herdr its session id (or herdr-core its state), resumes the
// session it is given and quits on /exit.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func main() {
	id := "e2e-session-0001"
	if len(os.Args) == 3 && os.Args[1] == "--resume" {
		id = os.Args[2]
	}
	logf, err := os.OpenFile(os.Getenv("FAKE_AGENT_LOG"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		panic(err)
	}
	defer logf.Close()
	fmt.Fprintln(logf, strings.Join(os.Args[1:], " "))

	pid := os.Getpid()
	file := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "sessions", strconv.Itoa(pid)+".json")
	b, _ := json.Marshal(map[string]any{"pid": pid, "sessionId": id, "name": "e2e-agent", "updatedAt": time.Now().UnixMilli()})
	if err := os.WriteFile(file, b, 0o600); err != nil {
		panic(err)
	}
	defer os.Remove(file)

	// Like herdr's Claude integration (a SessionStart hook), report only the
	// session id. herdr finds the agent and its state from the process, so
	// the pane goes back to a plain shell as soon as this exits. Reporting
	// state with report-agent instead takes over the lifecycle, and herdr can
	// keep showing the agent after it has gone.
	if pane := os.Getenv("HERDR_PANE_ID"); pane != "" {
		report := exec.Command("herdr", "pane", "report-agent-session", pane,
			"--source", "e2e", "--agent", "claude", "--agent-session-id", id)
		if out, err := report.CombinedOutput(); err != nil {
			fmt.Fprintf(logf, "report-agent-session: %v: %s\n", err, out)
		}
	}

	fmt.Println("e2e agent ready")
	// In herdr-core (the Herdr app), an agent is a program that reports its
	// state with OSC 7501, as Claude Code does. The core clears it once the
	// shell is back in front.
	if os.Getenv("HC_TERMINAL_ID") != "" {
		fmt.Print("\x1b]7501;state=idle:app=claude-code\x1b\\")
	}
	in := bufio.NewScanner(os.Stdin)
	for in.Scan() {
		if strings.TrimSpace(in.Text()) == "/exit" {
			return
		}
	}
}
