package main

import "testing"

func TestPickBackend(t *testing.T) {
	cases := []struct {
		name          string
		env           map[string]string
		herdrUp, hcUp bool
		want          string
		wantErr       bool
	}{
		{name: "inside a herdr pane", env: map[string]string{"HERDR_PANE_ID": "w1:p1", "HC_TERMINAL_ID": "t1"}, hcUp: true, want: backendHerdr},
		{name: "a herdr plugin action", env: map[string]string{"HERDR_PLUGIN_ID": "x"}, want: backendHerdr},
		{name: "inside the Herdr app", env: map[string]string{"HC_TERMINAL_ID": "t7"}, herdrUp: true, hcUp: true, want: backendHC},
		{name: "outside both, TUI running", herdrUp: true, hcUp: true, want: backendHerdr},
		{name: "outside both, only the core", hcUp: true, want: backendHC},
		{name: "nothing running", want: backendHerdr},
		{name: "forced", env: map[string]string{"AVOCADO_PARK_BACKEND": "hc", "HERDR_PANE_ID": "w1:p1"}, want: backendHC},
		{name: "auto", env: map[string]string{"AVOCADO_PARK_BACKEND": "auto", "HC_TERMINAL_ID": "t7"}, want: backendHC},
		{name: "unknown", env: map[string]string{"AVOCADO_PARK_BACKEND": "tmux"}, wantErr: true},
	}
	for _, c := range cases {
		got, err := pickBackend(func(k string) string { return c.env[k] }, c.herdrUp, c.hcUp)
		if (err != nil) != c.wantErr || got != c.want {
			t.Errorf("%s: got %q, %v; want %q", c.name, got, err, c.want)
		}
	}
}
