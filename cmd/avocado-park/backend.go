package main

import (
	"fmt"
	"os"

	"github.com/andymartinezot/avocado-park/internal/hc"
	"github.com/andymartinezot/avocado-park/internal/herdr"
	"github.com/andymartinezot/avocado-park/internal/park"
)

// backend is what the commands need: parking, plus toasts.
type backend interface {
	park.Herdr
	Notify(title, body string) error
}

// Backend names, for $AVOCADO_PARK_BACKEND.
const (
	backendHerdr = "herdr" // the herdr TUI's server
	backendHC    = "hc"    // herdr-core, which runs the Herdr app's terminals
)

// pickBackend chooses where the sessions live: $AVOCADO_PARK_BACKEND when
// set; else the herdr TUI inside one of its panes, herdr-core inside one of
// its terminals (the Herdr app); else the TUI's server when it runs, then
// herdr-core.
func pickBackend(getenv func(string) string, herdrUp, hcUp bool) (string, error) {
	switch b := getenv("AVOCADO_PARK_BACKEND"); b {
	case backendHerdr, backendHC:
		return b, nil
	case "", "auto":
	default:
		return "", fmt.Errorf("AVOCADO_PARK_BACKEND is %q; use herdr, hc or auto", b)
	}
	switch {
	case getenv("HERDR_PANE_ID") != "" || getenv("HERDR_PLUGIN_ID") != "" || getenv("HERDR_SOCKET_PATH") != "":
		return backendHerdr, nil
	case getenv("HC_TERMINAL_ID") != "":
		return backendHC, nil
	case herdrUp:
		return backendHerdr, nil
	case hcUp:
		return backendHC, nil
	}
	return backendHerdr, nil // its error says what is missing
}

// connect opens the chosen backend.
func connect(claudeDir string) (backend, string, error) {
	_, err := os.Stat(herdr.SocketPath())
	name, err := pickBackend(os.Getenv, err == nil, hc.Available())
	if err != nil {
		return nil, "", err
	}
	if name == backendHC {
		c, err := hc.New(claudeDir)
		return c, name, err
	}
	c, err := herdr.New()
	return c, name, err
}

// selfPane is the pane this command runs in, never a target of a batch.
func selfPane(name string) string {
	if name == backendHC {
		return os.Getenv("HC_TERMINAL_ID")
	}
	return os.Getenv("HERDR_PANE_ID")
}
