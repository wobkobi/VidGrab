package main

import (
	"bufio"
	"io"
	"strings"
	"testing"
	"time"

	"vidgrab/internal/system"
)

func TestClassify(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"no args is a double-click", nil, modeDoubleClick},
		{"install", []string{"install"}, modeInstall},
		{"uninstall", []string{"uninstall"}, modeUninstall},
		{"serve", []string{"serve", "--idle-timeout", "300"}, modeServe},
		{"version", []string{"version"}, modeVersion},
		{"unknown command", []string{"frobnicate"}, modeUsage},
		{"flag only", []string{"--help"}, modeUsage},
		{"firefox launch", []string{`C:\Users\me\AppData\Local\VidGrab\vidgrab.json`, "yt-dl-firefox@local"}, modeNativeHost},
		{"manifest suffix is case-insensitive", []string{"/home/me/.mozilla/native-messaging-hosts/VIDGRAB.JSON"}, modeNativeHost},
		{"windows parent window handle", []string{`C:\x\vidgrab.json`, "yt-dl-firefox@local", "--parent-window=0x1234"}, modeNativeHost},
		{"extension id anywhere", []string{"something", "yt-dl-firefox@local"}, modeNativeHost},
		{"json elsewhere is not a launch", []string{"serve", "x.json"}, modeServe},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := classify(tc.args); got != tc.want {
				t.Fatalf("classify(%q) = %q, want %q", tc.args, got, tc.want)
			}
		})
	}
}

func TestParseServeFlags(t *testing.T) {
	opts, err := parseServeFlags([]string{"--idle-timeout", "2.5", "--port", "19000", "--data-dir", "D", "--downloads-dir", "O"}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if opts.idleTimeout != 2500*time.Millisecond || opts.port != 19000 || opts.dataDir != "D" || opts.downloadsDir != "O" {
		t.Fatalf("unexpected options %+v", opts)
	}

	data := t.TempDir()
	defaults, err := parseServeFlags([]string{"--data-dir", data}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if defaults.idleTimeout != 0 || defaults.port < 20000 || defaults.port > 32767 || defaults.downloadsDir != "" {
		t.Fatalf("unexpected defaults %+v", defaults)
	}
	// The picked port is saved, so the next start uses the same one
	again, err := parseServeFlags([]string{"--data-dir", data}, io.Discard)
	if err != nil || again.port != defaults.port {
		t.Fatalf("second start got port %d, %v; want %d", again.port, err, defaults.port)
	}

	for _, bad := range [][]string{{"--idle-timeout", "soon"}, {"extra"}, {"--nope"}} {
		if _, err := parseServeFlags(bad, io.Discard); err == nil {
			t.Fatalf("parseServeFlags(%q) succeeded", bad)
		}
	}
}

func TestConfirm(t *testing.T) {
	cases := []struct {
		name, input string
		want        answer
		asks        int
		filled      string // what was filled in after the question for the user
	}{
		{"enter is yes and shows as Y", "\r\n", answerYes, 1, "Install now? [Y/n] Y"},
		{"y", "y\r\n", answerYes, 1, ""},
		{"yes in capitals", " YES \n", answerYes, 1, ""},
		{"n", "n\r\n", answerNo, 1, ""},
		{"no", "No\n", answerNo, 1, ""},
		{"anything else asks again", "maybe\ny\n", answerYes, 2, ""},
		{"no input", "", answerNone, 1, ""},
		{"input ends after junk", "maybe", answerNone, 1, ""},
		{"last line without a newline counts", "y", answerYes, 1, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out strings.Builder
			filled := ""
			fill := func(prompt, text string) { filled += prompt + text }
			got := confirm(bufio.NewReader(strings.NewReader(tc.input)), &out, "Install now?", fill)
			if got != tc.want {
				t.Fatalf("confirm(%q) = %v, want %v", tc.input, got, tc.want)
			}
			if asks := strings.Count(out.String(), "Install now? [Y/n]"); asks != tc.asks {
				t.Fatalf("asked %d times, want %d", asks, tc.asks)
			}
			if filled != tc.filled {
				t.Fatalf("filled in %q, want %q", filled, tc.filled)
			}
		})
	}
}

func TestInstallPrompt(t *testing.T) {
	const dir = `C:\Users\me\AppData\Local\VidGrab`
	all := []system.MissingTool{{Name: "yt-dlp", MB: 18}, {Name: "ffmpeg", MB: 110}, {Name: "Deno", MB: 45}}
	cases := []struct {
		name     string
		preview  system.Preview
		want     []string
		dontWant []string
		question string
	}{
		{
			name:    "first install",
			preview: system.Preview{Dir: dir, Missing: all},
			want: []string{"Nothing has been installed yet", system.AppURL, dir, "VidGrab helper  ", "yt-dlp  ", "ffmpeg  ", "Deno  ",
				"yt-dlp, ffmpeg and Deno are downloaded from GitHub (about 170 MB)", "No admin rights", "Settings > Apps"},
			dontWant: []string{"replace", "stopped"},
			question: "Install now?",
		},
		{
			name:     "first install with every tool in place",
			preview:  system.Preview{Dir: dir},
			want:     []string{"VidGrab helper  "},
			dontWant: []string{"yt-dlp", "MB"},
			question: "Install now?",
		},
		{
			name:     "upgrade",
			preview:  system.Preview{Dir: dir, Installed: true, InstalledVersion: "2.16.0"},
			want:     []string{"replace VidGrab helper 2.16.0 in " + dir, "let any downloads finish"},
			dontWant: []string{"Nothing has been installed", "MB", "ffmpeg"},
			question: "Continue?",
		},
		{
			name:     "upgrade with one tool missing",
			preview:  system.Preview{Dir: dir, Installed: true, InstalledVersion: "2.16.0", Missing: all[2:]},
			want:     []string{"replace VidGrab helper 2.16.0", "Deno is downloaded from GitHub (about 50 MB)"},
			dontWant: []string{"ffmpeg"},
			question: "Continue?",
		},
		{
			name:     "same version",
			preview:  system.Preview{Dir: dir, Installed: true, InstalledVersion: "2.17.0"},
			want:     []string{"reinstall VidGrab helper 2.17.0"},
			dontWant: []string{"replace"},
			question: "Continue?",
		},
		{
			name:     "unknown version",
			preview:  system.Preview{Dir: dir, Installed: true},
			want:     []string{"replace the installed VidGrab helper in " + dir},
			question: "Continue?",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			text, question := installPrompt("2.17.0", tc.preview)
			for _, want := range tc.want {
				if !strings.Contains(text, want) {
					t.Errorf("missing %q in:\n%s", want, text)
				}
			}
			for _, bad := range tc.dontWant {
				if strings.Contains(text, bad) {
					t.Errorf("unexpected %q in:\n%s", bad, text)
				}
			}
			if question != tc.question {
				t.Errorf("question %q, want %q", question, tc.question)
			}
			// A fresh console window is at least 80 columns wide
			for _, line := range strings.Split(strings.ReplaceAll(text, dir, ""), "\n") {
				if len(line) > 79 {
					t.Errorf("line too long: %q", line)
				}
			}
		})
	}
}
