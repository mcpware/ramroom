package runner

import (
	"io"
	"os"
	"sync"
	"time"

	"github.com/mcpware/ramroom/internal/progress"
	"github.com/mcpware/ramroom/internal/queue"
)

// tee passes a job's output through unchanged and reads its progress on the
// way (spec-ramd-go §12.5). Only the last line is kept, in memory; nothing is
// written to disk. It is used only when the output does not go to a terminal
// (an AI's tool, a log file): a program writing to a pipe instead of a
// terminal may change how it prints, and a person at a terminal sees the
// progress anyway.
type tee struct {
	wOut, wErr *os.File // the job writes here
	rOut, rErr *os.File
	tr         progress.Tracker
	wg         sync.WaitGroup
	lastSent   time.Time
	sentFrac   float64
	sending    sync.Mutex
}

// isTerminal: a real terminal or console (not just any character device:
// /dev/null is one too, and is what a job gets when nobody reads its output).
func isTerminal(f *os.File) bool {
	return f != nil && isTTY(f.Fd())
}

func newTee(detached bool) *tee {
	if !detached && (isTerminal(os.Stdout) || isTerminal(os.Stderr)) {
		return nil
	}
	t := &tee{}
	var err error
	if t.rOut, t.wOut, err = os.Pipe(); err != nil {
		return nil
	}
	if t.rErr, t.wErr, err = os.Pipe(); err != nil {
		t.rOut.Close()
		t.wOut.Close()
		return nil
	}
	return t
}

// passOn copies to dst and the tracker; a failing dst does not stop the copy,
// or the job would block on a full pipe.
type passOn struct {
	dst io.Writer
	tr  *progress.Tracker
}

func (p passOn) Write(b []byte) (int, error) {
	p.dst.Write(b)
	p.tr.Write(b)
	return len(b), nil
}

// started: after Start the job holds its own copies of the write ends.
func (t *tee) started(ok bool) {
	t.wOut.Close()
	t.wErr.Close()
	if !ok {
		t.rOut.Close()
		t.rErr.Close()
		return
	}
	for _, x := range []struct {
		r   *os.File
		dst io.Writer
	}{{t.rOut, os.Stdout}, {t.rErr, os.Stderr}} {
		t.wg.Add(1)
		go func(r *os.File, dst io.Writer) {
			defer t.wg.Done()
			io.Copy(passOn{dst, &t.tr}, r)
		}(x.r, x.dst)
	}
}

// finish waits for the output to drain. A program the job left running in
// the background may keep the pipe open forever; after 2 s we stop reading.
func (t *tee) finish() {
	done := make(chan struct{})
	go func() { t.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
	}
	t.rOut.Close()
	t.rErr.Close()
}

// reportEvery: progress goes to the daemon at most this often, only when it
// changed (judgment: fine enough for a person watching, a few bytes a job).
const reportEvery = 5 * time.Second

func (t *tee) report(sock, id string) {
	r, at, ok := t.tr.Last()
	if !ok || r.Fraction == t.sentFrac || time.Since(t.lastSent) < reportEvery {
		return
	}
	t.lastSent, t.sentFrac = time.Now(), r.Fraction
	go func() {
		if !t.sending.TryLock() { // never queue up behind a slow daemon
			return
		}
		defer t.sending.Unlock()
		queue.Ask(sock, queue.Msg{Op: "progress", ID: id, Data: queue.Progress{Fraction: r.Fraction, ETA: r.ETA,
			Source: r.Source, SeenAt: float64(at.UnixNano()) / 1e9}})
	}()
}
