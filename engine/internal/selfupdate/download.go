package selfupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"time"
)

// stallAfter is how long a download waits for its next byte. A connection
// that sends nothing for that long is broken off and tried again from where
// it stopped, as one that drops is.
const stallAfter = 30 * time.Second

// retryWaits are the pauses before each try after the first: a connection
// that drops part way is tried again, from where it broke off. Bounded: a
// network boundary retry is a real constraint of the download edge, never a
// silent recovery loop.
var retryWaits = []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second}

// errStalled is a try that got no byte for stallAfter.
var errStalled = errors.New("no data came for a while")

// Download fetches the release's archive to path and checks the verified
// SHA256 over the whole file, the bytes kept from the tries before included.
// A half-written file of a failed download is removed before returning.
func Download(ctx context.Context, release *Release, path string) error {
	asset := release.Asset
	if asset.SHA256 == "" {
		return errors.New("UPDATE_CHECKSUM_MISSING")
	}
	var err error
	for try := 0; try <= len(retryWaits); try++ {
		if try > 0 {
			select {
			case <-ctx.Done():
				os.Remove(path)
				return ctx.Err()
			case <-time.After(retryWaits[try-1]):
			}
		}
		if err = fetch(ctx, asset, path); err == nil || ctx.Err() != nil || !network(err) {
			break
		}
	}
	if err != nil {
		os.Remove(path)
		return err
	}
	return nil
}

// network reports whether err is a download the network broke off, which
// trying again may get through. Everything else — a refusal, a checksum
// mismatch, a disk failure — is final for this attempt.
func network(err error) bool { return errors.As(err, new(*netError)) }

type netError struct{ err error }

func (e *netError) Error() string { return fmt.Sprintf("UPDATE_DOWNLOAD_INTERRUPTED: %v", e.err) }
func (e *netError) Unwrap() error { return e.err }

// busyStatus is a reply trying again may get past: the host or its gateway
// overloaded or timed out, or asking for a pause.
func busyStatus(code int) bool {
	switch code {
	case http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusBadGateway,
		http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}

// fetch downloads asset to path, or the rest of it when path holds the start
// already (a try before broke off): what is there is asked for no more
// (Range), and a host that sends the whole file again has it written from
// the beginning. A try the network breaks off keeps what came, for the next
// one; any other failure removes it.
func fetch(ctx context.Context, asset Asset, path string) error {
	var have int64
	if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
		have = info.Size()
	}
	// The whole file came on a try before (the connection broke after its
	// last byte): the hash says whether it is the release's.
	if asset.Size > 0 && have >= asset.Size {
		if have == asset.Size && fileHash(path, asset.SHA256) {
			return nil
		}
		have = 0
	}
	// A try that hears nothing for stallAfter is broken off as the
	// network's (errStalled).
	stalling, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	idle := time.AfterFunc(stallAfter, func() { cancel(errStalled) })
	defer idle.Stop()
	fail := func(err error) error {
		if !network(err) {
			os.Remove(path)
		}
		return err
	}
	var response *http.Response
	flag := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	for restarted := false; ; restarted = true {
		req, err := http.NewRequestWithContext(stalling, http.MethodGet, asset.URL, nil)
		if err != nil {
			return err
		}
		if have > 0 {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-", have))
		}
		response, err = fileClient().Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return fail(ctx.Err())
			}
			if errors.Is(context.Cause(stalling), errStalled) {
				err = errStalled
			}
			return fail(&netError{err})
		}
		if response.StatusCode == http.StatusRequestedRangeNotSatisfiable && have > 0 && !restarted {
			// What was kept isn't the start of the file the host has: once
			// more, whole.
			response.Body.Close()
			have = 0
			continue
		}
		if response.StatusCode == http.StatusPartialContent && have > 0 && !restarted &&
			!startsAt(response.Header.Get("Content-Range"), have) {
			response.Body.Close()
			have = 0
			continue
		}
		break
	}
	defer response.Body.Close()
	switch {
	case response.StatusCode == http.StatusPartialContent && have > 0 && startsAt(response.Header.Get("Content-Range"), have):
		flag = os.O_WRONLY | os.O_APPEND
	case response.StatusCode == http.StatusOK:
		have = 0
	case busyStatus(response.StatusCode):
		return fail(&netError{fmt.Errorf("the host answered %s", response.Status)})
	default:
		return fail(fmt.Errorf("UPDATE_DOWNLOAD_REFUSED: the host answered %s", response.Status))
	}
	file, err := os.OpenFile(path, flag, 0600)
	if err != nil {
		return fail(err)
	}
	idle.Reset(stallAfter)
	_, copyErr := io.Copy(file, &readReset{reader: response.Body, idle: idle})
	closeErr := file.Close()
	if copyErr != nil {
		if ctx.Err() != nil {
			return fail(ctx.Err())
		}
		if errors.Is(context.Cause(stalling), errStalled) {
			copyErr = errStalled
		}
		var writeErr *fs.PathError
		if errors.As(copyErr, &writeErr) {
			// A write that fails (a full disk) is not the network's and is
			// not tried again.
			return fail(fmt.Errorf("UPDATE_DOWNLOAD_WRITE: %v", copyErr))
		}
		return fail(&netError{copyErr})
	}
	if closeErr != nil {
		return fail(closeErr)
	}
	if !fileHash(path, asset.SHA256) {
		return fail(errors.New("UPDATE_CHECKSUM_MISMATCH"))
	}
	return nil
}

// startsAt reports whether a Content-Range header begins where the bytes kept
// end: only then may they be appended to.
func startsAt(contentRange string, have int64) bool {
	return len(contentRange) > 0 && len(fmt.Sprintf("bytes %d-", have)) <= len(contentRange) &&
		contentRange[:len(fmt.Sprintf("bytes %d-", have))] == fmt.Sprintf("bytes %d-", have)
}

func fileHash(path, want string) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	sum := sha256.New()
	if _, err := io.Copy(sum, file); err != nil {
		return false
	}
	return hex.EncodeToString(sum.Sum(nil)) == want
}

// readReset is a response body whose every byte resets the stall timer.
type readReset struct {
	reader io.Reader
	idle   *time.Timer
}

func (r *readReset) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	if n > 0 {
		r.idle.Reset(stallAfter)
	}
	return n, err
}
