package exec

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/jparrill/auriga-cli/internal/config"
	"github.com/jparrill/auriga-cli/internal/ui"
)

type DownloadOpts struct {
	Resume bool
}

func DownloadFile(ctx context.Context, url, dest, label string, opts DownloadOpts) error {
	if config.DryRun {
		fmt.Println(ui.MutedStyle.Render("[dry-run]"), "download", label)
		return nil
	}

	ui.Logger.Debug("download", "url", url, "dest", dest)

	var existingSize int64
	if opts.Resume {
		if info, err := os.Stat(dest); err == nil {
			existingSize = info.Size()
		}
	}

	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return fmt.Errorf("download request failed: %w", err)
	}
	if existingSize > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", existingSize))
	}

	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("download failed: %w", err)
	}
	defer resp.Body.Close()

	var totalSize int64
	switch resp.StatusCode {
	case http.StatusPartialContent:
		totalSize = existingSize + resp.ContentLength
	case http.StatusOK:
		totalSize = resp.ContentLength
		existingSize = 0
	case http.StatusRequestedRangeNotSatisfiable:
		return nil
	default:
		return fmt.Errorf("download HTTP %d for %s", resp.StatusCode, label)
	}

	flags := os.O_CREATE | os.O_WRONLY
	if existingSize > 0 {
		flags |= os.O_APPEND
	} else {
		flags |= os.O_TRUNC
	}
	f, err := os.OpenFile(dest, flags, 0644)
	if err != nil {
		return fmt.Errorf("cannot open %s: %w", dest, err)
	}
	defer f.Close()

	isTTY := isTTYOutput()
	downloaded := existingSize
	startTime := time.Now()
	lastRender := time.Time{}
	buf := make([]byte, 64*1024)

	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if _, err := f.Write(buf[:n]); err != nil {
				clearLine(isTTY)
				return fmt.Errorf("write failed: %w", err)
			}
			downloaded += int64(n)

			if isTTY && time.Since(lastRender) >= 150*time.Millisecond {
				elapsed := time.Since(startTime).Seconds()
				var speed float64
				if elapsed > 0 {
					speed = float64(downloaded-existingSize) / elapsed
				}
				renderTransferProgress("Downloading", label, downloaded, totalSize, speed)
				lastRender = time.Now()
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			clearLine(isTTY)
			return fmt.Errorf("download interrupted: %w", readErr)
		}
	}

	clearLine(isTTY)
	return nil
}

const progressBarWidth = 20

func transferProgressLine(width int, operation, label string, completed, total int64, speed float64) string {
	stats := FormatSize(completed) + "  " + FormatSpeed(speed)
	if total > 0 {
		fraction := float64(completed) / float64(total)
		stats = fmt.Sprintf("%.0f%%  %s / %s  %s", fraction*100, FormatSize(completed), FormatSize(total), FormatSpeed(speed))
		if width >= ui.VisibleWidth(stats)+progressBarWidth+2+24 {
			filled := min(int(fraction*progressBarWidth), progressBarWidth)
			bar := strings.Repeat("█", filled) + strings.Repeat("░", progressBarWidth-filled)
			stats = ui.MutedStyle.Render(bar) + "  " + stats
		}
	}
	available := width - ui.VisibleWidth(stats) - 2
	if available < ui.VisibleWidth(operation)+3 {
		return ansi.Truncate(stats, width, "…")
	}
	label = strings.Join(strings.Fields(ansi.Strip(label)), " ")
	return operation + " " + ui.ModelStyle.Render(ansi.Truncate(label, available-ui.VisibleWidth(operation)-1, "…")) + "  " + stats
}

func renderTransferProgress(operation, label string, completed, total int64, speed float64) {
	fmt.Print("\r\033[K", transferProgressLine(ui.TerminalWidth(os.Stdout)-1, operation, label, completed, total, speed))
}

func clearLine(isTTY bool) {
	if isTTY {
		fmt.Print("\r\033[K")
	}
}

func isTTYOutput() bool {
	return ui.IsTerminal(os.Stdout) && os.Getenv("TERM") != "dumb"
}

func FormatSize(bytes int64) string {
	switch {
	case bytes >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(bytes)/(1<<30))
	case bytes >= 1<<20:
		return fmt.Sprintf("%.0f MB", float64(bytes)/(1<<20))
	case bytes >= 1<<10:
		return fmt.Sprintf("%.0f KB", float64(bytes)/(1<<10))
	default:
		return fmt.Sprintf("%d B", bytes)
	}
}

func FormatSpeed(bytesPerSec float64) string {
	switch {
	case bytesPerSec >= 1<<30:
		return fmt.Sprintf("%.1f GB/s", bytesPerSec/(1<<30))
	case bytesPerSec >= 1<<20:
		return fmt.Sprintf("%.0f MB/s", bytesPerSec/(1<<20))
	case bytesPerSec >= 1<<10:
		return fmt.Sprintf("%.0f KB/s", bytesPerSec/(1<<10))
	default:
		return fmt.Sprintf("%.0f B/s", bytesPerSec)
	}
}

func HashFileSHA256(path, label string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	totalSize := info.Size()

	h := sha256.New()
	isTTY := isTTYOutput()
	hashed := int64(0)
	startTime := time.Now()
	lastRender := time.Time{}
	buf := make([]byte, 64*1024)

	for {
		n, readErr := f.Read(buf)
		if n > 0 {
			h.Write(buf[:n])
			hashed += int64(n)

			if isTTY && time.Since(lastRender) >= 150*time.Millisecond {
				elapsed := time.Since(startTime).Seconds()
				var speed float64
				if elapsed > 0 {
					speed = float64(hashed) / elapsed
				}
				renderTransferProgress("Verifying", label, hashed, totalSize, speed)
				lastRender = time.Now()
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			clearLine(isTTY)
			return "", readErr
		}
	}

	clearLine(isTTY)
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}
