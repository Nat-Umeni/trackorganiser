package downloader

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// ytdlpAssetName takes goos and arch as parameters rather than reading runtime
// directly, which is what lets every platform be asserted from one machine.
func TestYtdlpAssetName(t *testing.T) {
	tests := []struct {
		name    string
		goos    string
		arch    string
		want    string
		wantErr bool
	}{
		{name: "linux amd64", goos: "linux", arch: "amd64", want: "yt-dlp_linux"},
		{name: "linux arm64", goos: "linux", arch: "arm64", want: "yt-dlp_linux_aarch64"},

		// macOS ships a universal binary, so the arch is irrelevant there.
		{name: "darwin amd64", goos: "darwin", arch: "amd64", want: "yt-dlp_macos"},
		{name: "darwin arm64", goos: "darwin", arch: "arm64", want: "yt-dlp_macos"},

		// Windows on ARM runs the x64 exe under emulation.
		{name: "windows amd64", goos: "windows", arch: "amd64", want: "yt-dlp.exe"},
		{name: "windows arm64", goos: "windows", arch: "arm64", want: "yt-dlp.exe"},

		// Never guess an asset name - a wrong one 404s, and a 404 page written to
		// disk and chmod'd is a "binary" that fails in baffling ways later.
		{name: "unsupported linux arch", goos: "linux", arch: "riscv64", wantErr: true},
		{name: "unsupported os", goos: "freebsd", arch: "amd64", wantErr: true},
		{name: "empty platform", goos: "", arch: "", wantErr: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := ytdlpAssetName(test.goos, test.arch)

			if test.wantErr {
				if err == nil {
					t.Fatalf("ytdlpAssetName(%q, %q) = %q, want an error", test.goos, test.arch, got)
				}
				if got != "" {
					t.Errorf("ytdlpAssetName(%q, %q) returned %q alongside an error, want empty",
						test.goos, test.arch, got)
				}
				return
			}

			if err != nil {
				t.Fatalf("ytdlpAssetName(%q, %q) returned unexpected error: %v", test.goos, test.arch, err)
			}
			if got != test.want {
				t.Errorf("ytdlpAssetName(%q, %q) = %q, want %q", test.goos, test.arch, got, test.want)
			}
		})
	}
}

// fakeRuntimes creates empty executables named after JS runtimes on a PATH of
// their own, so FindJSRuntime can be tested without any of them installed.
func fakeRuntimes(t *testing.T, names ...string) {
	t.Helper()

	dir := t.TempDir()
	for _, name := range names {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0755); err != nil {
			t.Fatalf("setting up %q: %v", name, err)
		}
	}

	t.Setenv("PATH", dir)
}

func TestFindJSRuntime(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("PATH lookup expects unix executable bits")
	}

	tests := []struct {
		name      string
		installed []string
		want      string
	}{
		// yt-dlp's own documented priority is deno, node, quickjs, bun - the
		// pick should match what it would have chosen itself.
		{name: "deno wins over node", installed: []string{"deno", "node"}, want: "deno"},
		{name: "node wins over quickjs", installed: []string{"node", "quickjs"}, want: "node"},
		{name: "quickjs wins over bun", installed: []string{"quickjs", "bun"}, want: "quickjs"},
		{name: "all four installed", installed: []string{"bun", "quickjs", "node", "deno"}, want: "deno"},

		{name: "only node", installed: []string{"node"}, want: "node"},
		{name: "only bun", installed: []string{"bun"}, want: "bun"},

		// Not an error: yt-dlp still runs, just with fewer formats.
		{name: "none installed", installed: nil, want: ""},
		{name: "something unrelated", installed: []string{"python3", "curl"}, want: ""},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fakeRuntimes(t, test.installed...)

			if got := FindJSRuntime(); got != test.want {
				t.Errorf("FindJSRuntime() = %q, want %q", got, test.want)
			}
		})
	}
}

// fakeCacheHome points os.UserCacheDir at a temp directory. XDG_CACHE_HOME is
// checked before $HOME/.cache on Linux, so setting HOME alone is not enough.
func fakeCacheHome(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", dir) // linux
	t.Setenv("HOME", dir)           // macos reaches it through HOME
	t.Setenv("LocalAppData", dir)   // windows
	t.Setenv("USERPROFILE", dir)    // windows fallback

	return dir
}

func TestYtdlpCachePath(t *testing.T) {
	base := fakeCacheHome(t)

	path, err := ytdlpCachePath()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !filepath.IsAbs(path) {
		t.Errorf("ytdlpCachePath() = %q, want an absolute path", path)
	}
	if !strings.HasPrefix(path, base) {
		t.Errorf("ytdlpCachePath() = %q, want it under %q", path, base)
	}
	if filepath.Base(filepath.Dir(path)) != "trackorganiser" {
		t.Errorf("ytdlpCachePath() = %q, want it in a trackorganiser directory", path)
	}

	// The filename is the platform asset name, so the downloaded binary is
	// recognisable and a different platform's copy cannot be mistaken for it.
	wantName, err := ytdlpAssetName(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		t.Fatalf("resolving the asset name: %v", err)
	}
	if filepath.Base(path) != wantName {
		t.Errorf("filename = %q, want %q", filepath.Base(path), wantName)
	}
}

func TestFindYtDlpPrefersPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("relies on a shell script standing in for yt-dlp")
	}

	// A real install always wins over the cached copy. The project downloads
	// into the cache deliberately rather than onto PATH, so that a proper
	// install later is never shadowed by ours.
	binDir := t.TempDir()
	onPath := filepath.Join(binDir, "yt-dlp")
	if err := os.WriteFile(onPath, []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
		t.Fatalf("setting up: %v", err)
	}
	t.Setenv("PATH", binDir)

	fakeCacheHome(t)

	// Put something in the cache too, so "prefers PATH" is actually being
	// tested rather than "only PATH exists".
	cachePath, err := ytdlpCachePath()
	if err != nil {
		t.Fatalf("resolving the cache path: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(cachePath), 0755); err != nil {
		t.Fatalf("setting up: %v", err)
	}
	if err := os.WriteFile(cachePath, []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
		t.Fatalf("setting up: %v", err)
	}

	found, err := FindYtDlp()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if found != onPath {
		t.Errorf("FindYtDlp() = %q, want the copy on PATH at %q", found, onPath)
	}
}

func TestFindYtDlpFallsBackToTheCache(t *testing.T) {
	t.Setenv("PATH", t.TempDir()) // nothing installed
	fakeCacheHome(t)

	cachePath, err := ytdlpCachePath()
	if err != nil {
		t.Fatalf("resolving the cache path: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(cachePath), 0755); err != nil {
		t.Fatalf("setting up: %v", err)
	}
	if err := os.WriteFile(cachePath, []byte("not really yt-dlp"), 0755); err != nil {
		t.Fatalf("setting up: %v", err)
	}

	found, err := FindYtDlp()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if found != cachePath {
		t.Errorf("FindYtDlp() = %q, want the cached copy at %q", found, cachePath)
	}
}

func TestFindYtDlpReportsMissing(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	fakeCacheHome(t)

	_, err := FindYtDlp()

	// A specific sentinel, not any error: main matches on it with errors.Is to
	// decide whether to offer the download, and a generic failure must not
	// trigger that offer.
	if !errors.Is(err, ErrYtDlpMissing) {
		t.Errorf("FindYtDlp() error = %v, want ErrYtDlpMissing", err)
	}
}

// TestYtdlpTooOld pins the same rule yt-dlp uses for its own "older than 90
// days" warning: the release date in the version, against today.
func TestYtdlpTooOld(t *testing.T) {
	today := time.Date(2026, 12, 12, 17, 0, 0, 0, time.UTC)

	tests := []struct {
		name    string
		version string
		want    bool
	}{
		{name: "a week old", version: "2026.12.06", want: false},
		{name: "the one that broke", version: "2026.08.19", want: true},

		// yt-dlp warns when the release is *more* than 90 days back.
		{name: "exactly 90 days", version: "2026.09.13", want: false},
		{name: "91 days", version: "2026.09.12", want: true},

		{name: "old nightly", version: "2026.08.19.232515", want: true},
		{name: "new nightly", version: "2026.12.06.232515", want: false},
		{name: "trailing newline", version: "2026.08.19\n", want: true},

		// A version we can't read never blocks a run.
		{name: "empty", version: "", want: false},
		{name: "not a version", version: "abc", want: false},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := YtdlpTooOld(test.version, today); got != test.want {
				t.Errorf("YtdlpTooOld(%q) = %v, want %v", test.version, got, test.want)
			}
		})
	}
}

// scriptYtdlp writes a shell script standing in for yt-dlp at path.
func scriptYtdlp(t *testing.T, path, body string) {
	t.Helper()

	if runtime.GOOS == "windows" {
		t.Skip("relies on a shell script standing in for yt-dlp")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatalf("setting up: %v", err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0755); err != nil {
		t.Fatalf("setting up: %v", err)
	}
}

func TestYtdlpVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "yt-dlp")
	scriptYtdlp(t, path, "echo 2026.12.06\n")

	got, err := YtdlpVersion(path)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "2026.12.06" {
		t.Errorf("YtdlpVersion() = %q, want %q", got, "2026.12.06")
	}
}

func TestYtdlpVersionFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "yt-dlp")
	scriptYtdlp(t, path, "exit 1\n")

	if got, err := YtdlpVersion(path); err == nil {
		t.Errorf("YtdlpVersion() = %q, want an error", got)
	}
}

func TestIsCachedYtDlp(t *testing.T) {
	fakeCacheHome(t)

	cachePath, err := ytdlpCachePath()
	if err != nil {
		t.Fatalf("resolving the cache path: %v", err)
	}

	if !IsCachedYtDlp(cachePath) {
		t.Errorf("IsCachedYtDlp(%q) = false, want true for our cached copy", cachePath)
	}

	onPath := filepath.Join(t.TempDir(), "yt-dlp")
	if IsCachedYtDlp(onPath) {
		t.Errorf("IsCachedYtDlp(%q) = true, want false for an install on PATH", onPath)
	}
}

func TestUpdateYtDlp(t *testing.T) {
	tests := []struct {
		name        string
		output      string
		exit        int
		wantUpdated bool
		wantErr     string
	}{
		{
			name:        "updated",
			output:      "Current version: stable@2026.08.19 from yt-dlp/yt-dlp\nUpdated yt-dlp to stable@2026.12.06 from yt-dlp/yt-dlp",
			wantUpdated: true,
		},
		{
			name:   "already current",
			output: "Latest version: stable@2026.12.06 from yt-dlp/yt-dlp\nyt-dlp is up to date (stable@2026.12.06 from yt-dlp/yt-dlp)",
		},
		{
			name:    "failed",
			output:  "ERROR: Unable to obtain version info (<urlopen error [Errno -3] Temporary failure in name resolution>)",
			exit:    1,
			wantErr: "Unable to obtain version info",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "yt-dlp")
			calls := filepath.Join(dir, "calls")
			scriptYtdlp(t, path, fmt.Sprintf("echo \"$@\" >> %q\nprintf '%%s\\n' %q\nexit %d\n",
				calls, test.output, test.exit))

			updated, err := UpdateYtDlp(path)

			if test.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantErr) {
					t.Errorf("UpdateYtDlp() error = %v, want one containing %q", err, test.wantErr)
				}
			} else if err != nil {
				t.Errorf("UpdateYtDlp() unexpected error: %v", err)
			}

			if updated != test.wantUpdated {
				t.Errorf("UpdateYtDlp() updated = %v, want %v", updated, test.wantUpdated)
			}

			recorded, err := os.ReadFile(calls)
			if err != nil {
				t.Fatalf("yt-dlp was never called: %v", err)
			}
			if got := strings.TrimSpace(string(recorded)); got != "-U" {
				t.Errorf("yt-dlp called with %q, want -U", got)
			}
		})
	}
}
