package github

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/mergepace/mergepace/internal/integration"
)

// A job's log (#6640): a builder started to fix failing CI can only push,
// so it can't read the logs itself; Mergepace reads the end of each failing
// job's log once and hands it over (internal/web/start_logs.go).
const (
	// JobLogEndBytes is how much of a log's end JobLogEnd reads.
	JobLogEndBytes = 64 << 10
	// jobLogMaxBody is the most of a log read when its store answers with
	// the whole log rather than its end; a longer one isn't used, since
	// what was read is its start, not its end.
	jobLogMaxBody = 4 << 20
	// jobLogTimeout bounds one read from the log's store.
	jobLogTimeout = 20 * time.Second
)

// jobLogStore reads a log from where GitHub keeps it: an address GitHub's
// answer redirects to, signed for that one read, on a host the server's
// operator didn't configure. So it goes through the integrations base's
// client for public addresses (no private address, no redirect, no proxy
// the address could pick), with no GitHub token. Tests swap it.
var jobLogStore = &integration.Client{
	Name:    "github",
	Title:   "GitHub's log storage",
	Timeout: jobLogTimeout,
	MaxBody: jobLogMaxBody,
	Log:     quietLog,
}

// ErrNoJobLog is a job with no log to read: not a GitHub Actions job, its
// log expired, Mergepace may not read logs, or the log was too long to read
// its end.
var ErrNoJobLog = errors.New("github: the job has no log Mergepace can read")

// JobLogTail is the last n lines of failing job jobID's log in owner/name
// (JobLogEnd), up to its last error line ("##[error]", where the failed
// step ended: the clean-up steps after it are left out), with each line's
// time and terminal colour codes taken off. The lines are CI output:
// outside text, secrets not yet hidden.
func (c *Client) JobLogTail(ctx context.Context, owner, name string, jobID int64, n int) ([]string, error) {
	end, err := c.JobLogEnd(ctx, owner, name, jobID)
	if err != nil {
		return nil, err
	}
	return logTail(end, n), nil
}

// logLineTime is the time GitHub puts at the start of each log line.
var logLineTime = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?Z ?`)

// terminalCodes are terminal colour and cursor codes in a log line.
var terminalCodes = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)

// logTail is the last n lines of end: see JobLogTail.
func logTail(end []byte, n int) []string {
	lines := strings.Split(strings.TrimRight(string(end), "\r\n"), "\n")
	if len(lines) == 1 && lines[0] == "" {
		return nil
	}
	last := -1
	for i, l := range lines {
		l = terminalCodes.ReplaceAllString(logLineTime.ReplaceAllString(strings.TrimRight(l, "\r"), ""), "")
		lines[i] = l
		if strings.Contains(l, "##[error]") {
			last = i
		}
	}
	if last >= 0 {
		lines = lines[:last+1]
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}

// JobLogEnd reads the end of job jobID's log in owner/name (a GitHub
// Actions job; its ID is its check run's): about the last JobLogEndBytes,
// starting at a whole line. GitHub answers with a redirect to where the
// log is kept, which is read without GitHub's token; the call to GitHub
// counts as one read. The log is CI output: outside text.
func (c *Client) JobLogEnd(ctx context.Context, owner, name string, jobID int64) ([]byte, error) {
	if !ValidRepo(owner, name) || jobID <= 0 {
		return nil, ErrNoJobLog
	}
	path := fmt.Sprintf("%s/actions/jobs/%d/logs", repoPath(owner, name), jobID)
	if err := c.before(ctx, path); err != nil {
		return nil, err
	}
	req, err := c.newRequest(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	release, err := c.acquire(ctx, path)
	if err != nil {
		return nil, err
	}
	resp, err := c.roundTrip(ctx, c.infoFor(path), req)
	release()
	if err != nil {
		var re *redirectError
		if errors.As(err, &re) && re.location != "" {
			return readLogEnd(ctx, re.location)
		}
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		err := c.failed(ctx, path, path, resp)
		// Not an Actions job, its log expired, or no access to logs (a
		// rate limit is the limit's error, not one of these): nothing to
		// read later either.
		var ge *Error
		if errors.As(err, &ge) && (ge.Status == http.StatusNotFound || ge.Status == http.StatusGone || ge.Status == http.StatusForbidden) {
			return nil, ErrNoJobLog
		}
		return nil, err
	}
	c.after(ctx, path, resp, nil)
	// Answered with the log itself (a GitHub server that keeps logs on
	// its own host): its whole body was read.
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(resp.Body); err != nil {
		return nil, err
	}
	return logEnd(buf.Bytes(), 0), nil
}

// readLogEnd reads the end of the log at loc: its length first (a read of
// its first byte), then its last JobLogEndBytes. A store that answers a
// range with the whole log gives it whole, used only when it was read
// whole.
func readLogEnd(ctx context.Context, loc string) ([]byte, error) {
	first, err := jobLogStore.Do(ctx, integration.Request{URL: loc, Header: http.Header{"Range": {"bytes=0-0"}}})
	if err != nil {
		return nil, err
	}
	switch first.Status {
	case http.StatusOK:
		if len(first.Body) >= jobLogMaxBody {
			return nil, ErrNoJobLog
		}
		return logEnd(first.Body, 0), nil
	case http.StatusRequestedRangeNotSatisfiable:
		return nil, nil // an empty log
	case http.StatusPartialContent:
	default:
		return nil, ErrNoJobLog
	}
	size, ok := rangeTotal(first.Header.Get("Content-Range"))
	if !ok {
		return nil, ErrNoJobLog
	}
	from := max(size-JobLogEndBytes, 0)
	end, err := jobLogStore.Do(ctx, integration.Request{URL: loc, Header: http.Header{"Range": {fmt.Sprintf("bytes=%d-", from)}}})
	if err != nil {
		return nil, err
	}
	if end.Status != http.StatusPartialContent && end.Status != http.StatusOK {
		return nil, ErrNoJobLog
	}
	if end.Status == http.StatusOK {
		from = 0
		if len(end.Body) >= jobLogMaxBody {
			return nil, ErrNoJobLog
		}
	}
	return logEnd(end.Body, from), nil
}

// rangeTotal is the whole length a Content-Range header names
// ("bytes 0-0/12345").
func rangeTotal(h string) (int64, bool) {
	_, total, ok := strings.Cut(h, "/")
	if !ok {
		return 0, false
	}
	n, err := strconv.ParseInt(strings.TrimSpace(total), 10, 64)
	return n, err == nil && n >= 0
}

// logEnd is the last JobLogEndBytes of body, a log read from byte from
// on, starting at a whole line: a part line at its start is dropped.
func logEnd(body []byte, from int64) []byte {
	if len(body) > JobLogEndBytes {
		body, from = body[len(body)-JobLogEndBytes:], 1
	}
	if from > 0 {
		if i := bytes.IndexByte(body, '\n'); i >= 0 {
			body = body[i+1:]
		} else {
			body = nil
		}
	}
	return body
}
