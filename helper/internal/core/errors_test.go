package core

import "testing"

func TestSetupErrorMessage(t *testing.T) {
	cases := []struct{ raw, want string }{
		{`could not reach GitHub: Get "https://api.github.com/repos/yt-dlp/yt-dlp/releases/latest": dial tcp: lookup api.github.com: no such host`,
			"No internet connection, or GitHub can't be reached"},
		{"ffmpeg download failed: download stalled or was cancelled", "No internet connection, or GitHub can't be reached"},
		{"GitHub refused the request for yt-dlp/yt-dlp (HTTP 403, rate limit?)", "GitHub is rate-limiting downloads; try again in an hour"},
		{"yt-dlp download failed: HTTP 429", "GitHub is rate-limiting downloads; try again in an hour"},
		{"ffmpeg download failed: checksum mismatch (expected aa, got bb)", "The download was corrupted; try again"},
		{"the archive has no ffprobe.exe", SetupFailed},
		{"", SetupFailed},
	}
	for _, c := range cases {
		if got := SetupErrorMessage(c.raw); got != c.want {
			t.Errorf("SetupErrorMessage(%q) = %q, want %q", c.raw, got, c.want)
		}
	}
}

func TestJobErrorMessage(t *testing.T) {
	cases := []struct{ raw, want string }{
		{"Sign in to confirm you're not a bot. Use --cookies-from-browser or --cookies for the authentication.",
			"YouTube wants a sign-in: turn on Use Firefox cookies in the add-on's settings"},
		{"Sign in to confirm your age. This video may be inappropriate for some users.",
			"Age-restricted: turn on Use Firefox cookies in the add-on's settings"},
		{"Private video. Sign in if you've been granted access to this video",
			"Private video: turn on Use Firefox cookies if your account has access"},
		{"Join this channel to get access to members-only content like this video",
			"Members-only: turn on Use Firefox cookies if your account is a member"},
		{"Could not copy Firefox cookie database. See https://github.com/yt-dlp/yt-dlp/issues/7271",
			"Close Firefox's other profiles or restart Firefox, then retry (couldn't read Firefox cookies)"},
		{"sqlite3.OperationalError: database is locked",
			"Close Firefox's other profiles or restart Firefox, then retry (couldn't read Firefox cookies)"},
		{"Premieres in 3 hours", "Not out yet: an upcoming premiere or stream"},
		{"Video unavailable. This video has been removed by the uploader", "Video unavailable"},
		{"yt-dlp exited with code 2", "Download failed (yt-dlp exited with code 2)"},
		{"Requested format is not available", "Requested format is not available"},
	}
	for _, c := range cases {
		if got := JobErrorMessage(c.raw); got != c.want {
			t.Errorf("JobErrorMessage(%q) = %q, want %q", c.raw, got, c.want)
		}
	}
}
