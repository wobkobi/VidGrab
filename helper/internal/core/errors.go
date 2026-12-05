// Plain error messages: raw setup and yt-dlp failures mapped to short text that says what to
// do. Callers keep the raw text in the detail field, so nothing is lost for a bug report.

package core

import (
	"regexp"
	"strings"
)

// SetupFailed is the setup message for a failure no pattern recognises.
const SetupFailed = "Setting up yt-dlp and ffmpeg failed"

// plainError pairs a pattern over raw error text with the message shown instead.
type plainError struct {
	re      *regexp.Regexp
	message string
}

// setupErrors are checked in order against a tool setup failure. Rate limiting comes before
// the network check, since GitHub's 403 answer arrives over a working connection.
var setupErrors = []plainError{
	{regexp.MustCompile(`(?i)HTTP (403|429)\b|rate[- ]limit`), "GitHub is rate-limiting downloads; try again in an hour"},
	{regexp.MustCompile(`(?i)checksum mismatch`), "The download was corrupted; try again"},
	{
		regexp.MustCompile(`(?i)no such host|could not reach GitHub|dial tcp|connectex|network is unreachable|` +
			`connection refused|connection reset|i/o timeout|TLS handshake timeout|download stalled`),
		"No internet connection, or GitHub can't be reached",
	},
}

// jobErrors are checked in order against the error line of a failed yt-dlp download. The age
// check comes before the sign-in one, since YouTube words both as "Sign in to confirm...".
var jobErrors = []plainError{
	{
		regexp.MustCompile(`(?i)confirm your age|inappropriate for some users|age[- ]restricted`),
		"Age-restricted: turn on Use Firefox cookies in the add-on's settings",
	},
	{
		regexp.MustCompile(`(?i)not a bot|sign in to confirm`),
		"YouTube wants a sign-in: turn on Use Firefox cookies in the add-on's settings",
	},
	{regexp.MustCompile(`(?i)private video`), "Private video: turn on Use Firefox cookies if your account has access"},
	{
		regexp.MustCompile(`(?i)members[- ]only|join this channel`),
		"Members-only: turn on Use Firefox cookies if your account is a member",
	},
	// yt-dlp copies Firefox's cookies.sqlite before reading it; another running profile can
	// hold it locked
	{
		regexp.MustCompile(`(?i)could not copy .*cookie|cookie.*(is )?locked|database is locked`),
		"Close Firefox's other profiles or restart Firefox, then retry (couldn't read Firefox cookies)",
	},
	{regexp.MustCompile(`(?i)premieres? in|live event will begin|will begin in`), "Not out yet: an upcoming premiere or stream"},
	{regexp.MustCompile(`(?i)video unavailable|no longer available|has been removed`), "Video unavailable"},
	{regexp.MustCompile(`^yt-dlp exited with code (-?\d+)$`), "Download failed (yt-dlp exited with code $1)"},
}

// SetupErrorMessage maps a tool setup failure to a short message saying what went wrong:
// no connection, GitHub rate limiting, a corrupted download, or SetupFailed for anything else.
func SetupErrorMessage(raw string) string {
	if message, ok := match(setupErrors, raw); ok {
		return message
	}
	return SetupFailed
}

// JobErrorMessage maps a failed download's yt-dlp error to a short message saying what to do
// about it, or returns raw unchanged when no pattern knows it.
func JobErrorMessage(raw string) string {
	if message, ok := match(jobErrors, raw); ok {
		return message
	}
	return raw
}

// FolderErrorMessage is the job error when the download folder (or its intermediates folder)
// cannot be created.
func FolderErrorMessage(dir string) string {
	return "Can't write to " + dir
}

// match returns the message of the first entry whose pattern matches raw, with "$1" style
// references filled from the match.
func match(list []plainError, raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	for _, entry := range list {
		if found := entry.re.FindStringSubmatchIndex(raw); found != nil {
			return string(entry.re.ExpandString(nil, entry.message, raw, found)), true
		}
	}
	return "", false
}
