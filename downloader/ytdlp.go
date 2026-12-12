package downloader

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

var ErrYtDlpMissing = errors.New("yt-dlp not found")

const packageUrl = "https://github.com/yt-dlp/yt-dlp/releases/latest/download/"

func InstallYtDlp() (string, error) {
	assetName, err := ytdlpAssetName(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return "", err
	}

	cachePath, err := ytdlpCachePath()
	if err != nil {
		return "", err
	}

	if err := os.MkdirAll(filepath.Dir(cachePath), 0755); err != nil {
		return "", err
	}

	resp, err := http.Get(packageUrl + assetName)
	if err != nil {
		return "", err
	}

	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("downloading %s: HTTP %s", packageUrl+assetName, resp.Status)
	}

	tempPath := cachePath + ".tmp"

	filePointer, err := os.Create(tempPath)
	if err != nil {
		return "", err
	}

	defer os.Remove(tempPath)
	defer filePointer.Close()

	_, copyErr := io.Copy(filePointer, resp.Body)
	if copyErr != nil {
		return "", copyErr
	}

	if err := filePointer.Close(); err != nil {
		return "", err
	}

	if err := os.Chmod(tempPath, 0755); err != nil {
		return "", err
	}

	if err := os.Rename(tempPath, cachePath); err != nil {
		return "", err
	}

	return cachePath, nil
}

func FindYtDlp() (string, error) {
	if path, err := exec.LookPath("yt-dlp"); err == nil {
		return path, nil
	}

	cachePath, cachePathErr := ytdlpCachePath()
	if cachePathErr != nil {
		return "", fmt.Errorf("failed to find yt-dlp in cache path during check: %w", cachePathErr)
	}

	_, osStatErr := os.Stat(cachePath)
	if osStatErr != nil {
		return "", ErrYtDlpMissing
	}

	return cachePath, nil
}

func ytdlpCachePath() (string, error) {
	assetName, err := ytdlpAssetName(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return "", err
	}

	cacheDir, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}

	return filepath.Join(cacheDir, "trackorganiser", assetName), nil
}

// IsCachedYtDlp reports whether path is the copy this program downloaded into
// its cache, as opposed to one the user installed. Only ours is ever updated.
func IsCachedYtDlp(path string) bool {
	cachePath, err := ytdlpCachePath()
	if err != nil {
		return false
	}

	return filepath.Clean(path) == cachePath
}

// UpdateYtDlp runs yt-dlp's own updater, which fetches the latest release and
// verifies it before swapping itself in. updated is false when it was already
// current. Exits 0 either way, and non-zero when it couldn't update.
func UpdateYtDlp(path string) (updated bool, err error) {
	output, err := exec.Command(path, "-U").CombinedOutput()
	if err != nil {
		return false, fmt.Errorf("%w: %s", err, lastLine(output))
	}

	return strings.Contains(string(output), "Updated yt-dlp to"), nil
}

// lastLine returns the final non-empty line of command output, which is where
// yt-dlp puts its ERROR.
func lastLine(output []byte) string {
	lines := strings.Split(strings.TrimSpace(string(output)), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// YtdlpVersion returns what `yt-dlp --version` prints, such as "2026.12.06".
func YtdlpVersion(path string) (string, error) {
	output, err := exec.Command(path, "--version").Output()
	if err != nil {
		return "", fmt.Errorf("yt-dlp --version: %w", err)
	}

	return strings.TrimSpace(string(output)), nil
}

// ytdlpMaxAgeDays mirrors yt-dlp's own "older than 90 days" warning
// (_get_outdated_warning in its update.py). yt-dlp guarantees a stable release
// at least that often, and YouTube changes break older copies well within it.
const ytdlpMaxAgeDays = 90

// YtdlpTooOld reports whether version - which starts with its release date,
// "2026.12.06" or a nightly's "2026.12.06.232515" - is more than
// ytdlpMaxAgeDays before today. A version that can't be read is not too old: a
// check we can't make never blocks a run.
func YtdlpTooOld(version string, today time.Time) bool {
	version = strings.TrimSpace(version)
	if len(version) < len("2006.01.02") {
		return false
	}

	released, err := time.Parse("2006.01.02", version[:len("2006.01.02")])
	if err != nil {
		return false
	}

	year, month, day := today.UTC().Date()
	cutoff := time.Date(year, month, day, 0, 0, 0, 0, time.UTC).AddDate(0, 0, -ytdlpMaxAgeDays)

	return released.Before(cutoff)
}

func ytdlpAssetName(goos, arch string) (string, error) {
	switch goos {
	case "darwin":
		return "yt-dlp_macos", nil

	case "linux":
		switch arch {
		case "arm64":
			return "yt-dlp_linux_aarch64", nil
		case "amd64":
			return "yt-dlp_linux", nil
		}

		return "", fmt.Errorf("unsupported linux architecture %s", arch)

	case "windows":
		return "yt-dlp.exe", nil

	default:
		return "", fmt.Errorf("unsupported platform %s/%s, install yt-dlp manually: https://github.com/yt-dlp/yt-dlp#installation", goos, arch)
	}
}

// jsRuntimes are the JavaScript runtimes yt-dlp supports, in its own documented
// priority order. Only deno is enabled by default, so anything else has to be
// named explicitly with --js-runtimes.
var jsRuntimes = []string{"deno", "node", "quickjs", "bun"}

// FindJSRuntime returns the name of a JavaScript runtime yt-dlp can use, or an
// empty string if none is installed.
//
// This matters more than it sounds: yt-dlp has deprecated YouTube extraction
// without a runtime, and without one a perfectly available video reports as
// "This video is not available". Some formats are also silently skipped.
//
// Missing entirely is not an error - yt-dlp still works, just with fewer formats
// - so refusing to run would be the worse trade.
func FindJSRuntime() string {
	for _, runtime := range jsRuntimes {
		if _, err := exec.LookPath(runtime); err == nil {
			return runtime
		}
	}

	return ""
}
