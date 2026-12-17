package tunnel

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/platform/private"
)

const (
	// LogFile is cloudflared's output in a session directory, redacted and
	// bounded by LogBound.
	LogFile = "cloudflared.log"
	// MetricsFile names the address of cloudflared's metrics server.
	MetricsFile = "metrics.json"
	// LogBound is how many bytes of cloudflared's output LogFile keeps. A
	// session logs a few lines for each connection event, so a run's phase
	// stays far below it; a log that outgrows it ends with a marker.
	LogBound = 1 << 20
	// MetricsBound is how many bytes of the metrics scrape ScrapeMetrics keeps.
	MetricsBound = 256 << 10
)

const truncatedMark = "[the log passed its bound; later lines are not kept]\n"

type tunnelMetrics struct {
	ID      string `json:"id"`
	Address string `json:"address"`
}

var (
	// metricsLine is the line cloudflared prints when its metrics server
	// listens, which names the port --metrics 127.0.0.1:0 chose.
	metricsLine = regexp.MustCompile(`metrics server on (127\.0\.0\.1:[0-9]{1,5})/metrics`)
	// secretValue matches a credential-named field and its value. cloudflared
	// logs no credential of the empty config infraweave-lab gives it; the match
	// keeps one it may someday log out of the evidence.
	secretValue = regexp.MustCompile(`(?i)((?:token|secret|authorization|credential|password|api[_-]?key)[\w-]*["']?\s*[=:]\s*["']?)[^\s"',]+`)
)

func redactLine(line string) string { return secretValue.ReplaceAllString(line, "${1}[redacted]") }

// logSession opens the session's log and returns the function that keeps one
// of cloudflared's lines in it and publishes the metrics address when a line
// names it. It never repeats a line in an error.
func logSession(directory, identity string) (func(string), func(), error) {
	f, err := os.OpenFile(filepath.Join(directory, LogFile), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // the session's own file
	if err != nil {
		return nil, nil, ErrTunnel
	}
	// The mode alone does not make the log its owner's on Windows.
	if err := private.Restrict(f.Name()); err != nil {
		_ = f.Close()
		return nil, nil, ErrTunnel
	}
	var kept int
	published := false
	keep := func(line string) {
		if match := metricsLine.FindStringSubmatch(line); len(match) == 2 && !published {
			published = true
			// A metrics address that cannot be recorded leaves the log without
			// its scrape; the log alone still serves.
			_ = writePrivateJSON(filepath.Join(directory, MetricsFile), tunnelMetrics{ID: identity, Address: match[1]})
		}
		switch {
		case kept > LogBound:
		case kept+len(line)+1 > LogBound:
			kept = LogBound + 1
			_, _ = io.WriteString(f, truncatedMark)
		default:
			text := redactLine(line) + "\n"
			kept += len(line) + 1
			_, _ = io.WriteString(f, text)
		}
	}
	return keep, func() { _ = f.Close() }, nil
}

// ReadLog returns the log of the session in directory as it stands now.
func ReadLog(directory string) (string, error) {
	path := filepath.Join(directory, LogFile)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", fmt.Errorf("%w: no cloudflared log", ErrTunnel)
	}
	f, err := os.Open(path) //nolint:gosec // the session's own file
	if err != nil {
		return "", fmt.Errorf("%w: cloudflared's log is unreadable", ErrTunnel)
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, LogBound+int64(len(truncatedMark))))
	if err != nil {
		return "", fmt.Errorf("%w: cloudflared's log is unreadable", ErrTunnel)
	}
	return string(raw), nil
}

// ScrapeMetrics reads the cloudflared series of the running session's metrics
// server in directory: the requests it proxied and failed and its connections
// to the edge. A session that has ended, or whose child never named its
// metrics address, has none to scrape.
func ScrapeMetrics(ctx context.Context, directory string) (string, error) {
	var metrics tunnelMetrics
	if err := readPrivateJSON(filepath.Join(directory, MetricsFile), &metrics); err != nil {
		return "", fmt.Errorf("%w: no metrics address recorded", ErrTunnel)
	}
	host, port, err := net.SplitHostPort(metrics.Address)
	if err != nil || host != "127.0.0.1" || port == "" {
		return "", fmt.Errorf("%w: the metrics address is not loopback", ErrTunnel)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+metrics.Address+"/metrics", nil)
	if err != nil {
		return "", fmt.Errorf("%w: build the metrics request", ErrTunnel)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("%w: the metrics server did not answer", ErrTunnel)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%w: the metrics server answered %d", ErrTunnel, resp.StatusCode)
	}
	var out strings.Builder
	scanner := bufio.NewScanner(io.LimitReader(resp.Body, 8<<20))
	scanner.Buffer(make([]byte, 4096), 1<<20)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.Contains(line, "cloudflared_") && out.Len()+len(line)+1 <= MetricsBound {
			out.WriteString(line + "\n")
		}
	}
	return out.String(), nil
}
