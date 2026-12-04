package system

import (
	"encoding/base64"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"
)

func TestPickFolderArgs(t *testing.T) {
	t.Setenv("SystemRoot", `C:\Windows`)
	args := pickFolderArgs()
	if want := filepath.Join(`C:\Windows`, "System32", "WindowsPowerShell", "v1.0", "powershell.exe"); args[0] != want {
		t.Fatalf("exe %q", args[0])
	}
	for _, flag := range []string{"-NoProfile", "-NonInteractive", "-STA", "-EncodedCommand"} {
		if !slices.Contains(args, flag) {
			t.Errorf("missing %s", flag)
		}
	}
	// The encoded command is the fixed script, as UTF-16LE
	raw, err := base64.StdEncoding.DecodeString(args[len(args)-1])
	if err != nil || len(raw)%2 != 0 {
		t.Fatalf("encoded command: %v", err)
	}
	units := make([]uint16, len(raw)/2)
	for i := range units {
		units[i] = uint16(raw[2*i]) | uint16(raw[2*i+1])<<8
	}
	if got := string(utf16.Decode(units)); got != pickFolderScript {
		t.Fatalf("script %q", got)
	}
}

func TestParsePickOutput(t *testing.T) {
	cases := []struct {
		out       string
		path      string
		cancelled bool
		fails     bool
	}{
		{"OK:D:\\Vidéos\r\n", `D:\Vidéos`, false, false},
		{"CANCEL", "", true, false},
		{"OK:", "", false, true},
		{"", "", false, true},
		{"Exception calling ShowDialog", "", false, true},
	}
	for _, c := range cases {
		path, cancelled, err := parsePickOutput(c.out)
		if path != c.path || cancelled != c.cancelled || (err != nil) != c.fails {
			t.Errorf("%q: %q %v %v", c.out, path, cancelled, err)
		}
		if err != nil && !strings.Contains(err.Error(), "folder window") {
			t.Errorf("%q: error %v", c.out, err)
		}
	}
}
