package system

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf16"
)

// pickFolderScript shows the Windows folder dialog and writes "OK:<path>" or "CANCEL" to
// stdout as UTF-8. It is a constant and takes no input, so nothing a caller sends can reach
// PowerShell. The never-shown TopMost form owns the dialog so it opens above Firefox, and the
// bytes are written to the raw stream because the console's code page would mangle a path
// outside it.
const pickFolderScript = `$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Windows.Forms
[System.Windows.Forms.Application]::EnableVisualStyles()
$owner = New-Object System.Windows.Forms.Form
$owner.TopMost = $true
$owner.ShowInTaskbar = $false
$dialog = New-Object System.Windows.Forms.FolderBrowserDialog
$dialog.Description = 'Choose the folder VidGrab saves downloads to'
$dialog.ShowNewFolderButton = $true
$result = $dialog.ShowDialog($owner)
$text = 'CANCEL'
if ($result -eq [System.Windows.Forms.DialogResult]::OK) { $text = 'OK:' + $dialog.SelectedPath }
$bytes = [System.Text.Encoding]::UTF8.GetBytes($text)
$out = [Console]::OpenStandardOutput()
$out.Write($bytes, 0, $bytes.Length)
$out.Flush()
`

// pickFolderArgs is the PowerShell command line for pickFolderScript: no profile, single
// threaded apartment (which WinForms dialogs need), hidden, and the script as -EncodedCommand
// (base64 of its UTF-16LE text) so no quoting can change it. PowerShell is run from System32
// by full path, so a powershell.exe elsewhere on PATH is never picked up.
func pickFolderArgs() []string {
	exe := "powershell.exe"
	if root := os.Getenv("SystemRoot"); root != "" {
		exe = filepath.Join(root, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	}
	units := utf16.Encode([]rune(pickFolderScript))
	raw := make([]byte, 0, len(units)*2)
	for _, u := range units {
		raw = append(raw, byte(u), byte(u>>8))
	}
	return []string{exe, "-NoProfile", "-NonInteractive", "-STA", "-WindowStyle", "Hidden",
		"-ExecutionPolicy", "Bypass", "-EncodedCommand", base64.StdEncoding.EncodeToString(raw)}
}

// parsePickOutput reads what pickFolderScript printed: the chosen folder, or cancelled.
func parsePickOutput(out string) (path string, cancelled bool, err error) {
	out = strings.TrimSpace(out)
	switch {
	case out == "CANCEL":
		return "", true, nil
	case strings.HasPrefix(out, "OK:") && strings.TrimSpace(out[len("OK:"):]) != "":
		return strings.TrimSpace(out[len("OK:"):]), false, nil
	}
	return "", false, fmt.Errorf("unexpected output from the folder window: %q", out)
}

// PickFolder shows the Windows folder dialog through PowerShell and returns the chosen folder,
// or cancelled when the user closed it. Ending ctx kills PowerShell, which closes the dialog.
func PickFolder(ctx context.Context) (path string, cancelled bool, err error) {
	argv := pickFolderArgs()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	HideChild(cmd)
	cmd.WaitDelay = 2 * time.Second
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", true, ctx.Err()
		}
		if detail := strings.TrimSpace(stderr.String()); detail != "" {
			return "", false, errors.New(detail)
		}
		return "", false, err
	}
	return parsePickOutput(stdout.String())
}
