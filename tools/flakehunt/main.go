// Command flakehunt runs the tests over and over under load, to make a
// flaky test fail where it can be seen, and names every failure: the
// test, how often it failed, its output and the command that replays
// it. A flaky test is a defect to find and fix, never to retry away.
//
//	go run ./tools/flakehunt [flags] [packages]   # default ./...
//
// It shuffles the test order (-shuffle=on), runs each package at
// several GOMAXPROCS (-cpu), and loads the machine while it runs:
// -load CPU spinners, each pinned to an OS thread, and -io writers that
// fsync a scratch file in a loop. -race adds the race detector (slower:
// lower -count, or name packages). The raw `go test -json` stream is
// kept (-json) for a closer look.
//
// It exits 1 when anything failed. A package that times out without a
// failing test is reported too, with the tests it was running: under
// heavy load that can be plain slowness, so raise -timeout to tell the
// two apart.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	defaultCount   = 10
	maxOutputLines = 40
	ioChunk        = 64 << 10 // bytes per fsync'd write
	ioFileMax      = 64 << 20 // a writer's scratch file wraps at this size
)

type options struct {
	count    int
	race     bool
	cpu      string
	load, io int
	timeout  time.Duration
	run      string
	jsonPath string
	pkgs     []string
}

func main() {
	var o options
	flag.IntVar(&o.count, "count", defaultCount, "runs of each test, per -cpu value")
	flag.BoolVar(&o.race, "race", false, "build with the race detector")
	flag.StringVar(&o.cpu, "cpu", "1,4", "GOMAXPROCS values to run each package at")
	flag.IntVar(&o.load, "load", runtime.NumCPU(), "CPU spinners while the tests run (0: none)")
	flag.IntVar(&o.io, "io", 0, "fsync writers while the tests run (0: none)")
	flag.DurationVar(&o.timeout, "timeout", time.Hour, "go test's per-package timeout")
	flag.StringVar(&o.run, "run", "", "only tests matching this (go test -run)")
	flag.StringVar(&o.jsonPath, "json", "", "keep the raw go test -json stream here (default: a temp file)")
	flag.Parse()
	o.pkgs = flag.Args()
	if len(o.pkgs) == 0 {
		o.pkgs = []string{"./..."}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code, err := hunt(ctx, o)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "flakehunt:", err)
		os.Exit(2) //nolint:mnd // 2: the hunt itself failed, as opposed to a test
	}
	os.Exit(code)
}

func hunt(ctx context.Context, o options) (int, error) {
	raw, err := openRaw(o.jsonPath)
	if err != nil {
		return 0, err
	}
	defer func() { _ = raw.Close() }()

	loadCtx, stopLoad := context.WithCancel(ctx)
	var wg sync.WaitGroup
	startLoad(loadCtx, &wg, o.load, o.io)
	defer func() { stopLoad(); wg.Wait() }()

	args := goTestArgs(o)
	fmt.Fprintf(os.Stderr, "flakehunt: go %s\n  load: %d CPU spinners, %d fsync writers; raw stream: %s\n",
		strings.Join(args, " "), o.load, o.io, raw.Name())
	cmd := exec.CommandContext(ctx, "go", args...) //nolint:gosec // G204: go test, with the operator's own flags
	cmd.Stderr = os.Stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return 0, err
	}
	start := time.Now()
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	rep := summarise(io.TeeReader(out, io.MultiWriter(raw, &progress{start: start})))
	werr := cmd.Wait()
	var exit *exec.ExitError
	if werr != nil && !errors.As(werr, &exit) {
		return 0, werr
	}
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	if err := printReport(os.Stdout, rep, o, raw.Name(), time.Since(start)); err != nil {
		return 0, err
	}
	if len(rep.failures) > 0 || werr != nil {
		return 1, nil
	}
	return 0, nil
}

func openRaw(path string) (*os.File, error) {
	if path == "" {
		return os.CreateTemp("", "flakehunt-*.json")
	}
	return os.Create(path) //nolint:gosec // G304: the operator names the output file
}

func goTestArgs(o options) []string {
	args := []string{
		"test", "-json", "-shuffle=on",
		"-count", strconv.Itoa(o.count), "-cpu", o.cpu, "-timeout", o.timeout.String(),
	}
	if o.race {
		args = append(args, "-race")
	}
	if o.run != "" {
		args = append(args, "-run", o.run)
	}
	return append(args, o.pkgs...)
}

// startLoad starts the CPU spinners and fsync writers; they stop with ctx.
func startLoad(ctx context.Context, wg *sync.WaitGroup, spinners, writers int) {
	for range spinners {
		wg.Go(func() {
			runtime.LockOSThread() // one busy OS thread each, competing with the tests
			for n := 0; ; n++ {
				if n%1_000_000 == 0 && ctx.Err() != nil {
					return
				}
			}
		})
	}
	for range writers {
		wg.Go(func() { fsyncLoop(ctx) })
	}
	if spinners > 0 {
		// the spinners need their own Ps, beside the one reading the stream
		runtime.GOMAXPROCS(max(runtime.GOMAXPROCS(0), spinners+1))
	}
}

func fsyncLoop(ctx context.Context) {
	f, err := os.CreateTemp("", "flakehunt-io-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, "flakehunt: io load:", err)
		return
	}
	defer func() { _ = f.Close(); _ = os.Remove(f.Name()) }()
	buf := make([]byte, ioChunk)
	var off int64
	for ctx.Err() == nil {
		if _, err := f.WriteAt(buf, off); err != nil {
			return
		}
		_ = f.Sync()
		off = (off + ioChunk) % ioFileMax
	}
}

// progress prints a line as each package finishes.
type progress struct {
	start time.Time
	buf   []byte
}

func (p *progress) Write(b []byte) (int, error) {
	p.buf = append(p.buf, b...)
	for {
		i := strings.IndexByte(string(p.buf), '\n')
		if i < 0 {
			return len(b), nil
		}
		line := p.buf[:i]
		p.buf = p.buf[i+1:]
		rep := summariseLine(line)
		if rep != "" {
			fmt.Fprintf(os.Stderr, "%7s %s\n", time.Since(p.start).Round(time.Second), rep)
		}
	}
}

func printReport(w io.Writer, rep report, o options, rawPath string, took time.Duration) error {
	var b strings.Builder
	if len(rep.failures) == 0 {
		fmt.Fprintf(&b, "\nflakehunt: no failures (%s, -count %d -cpu %s%s)\n", took.Round(time.Second), o.count, o.cpu, raceFlag(o))
	} else {
		fmt.Fprintf(&b, "\nflakehunt: %d failing (%s; raw stream %s)\n", len(rep.failures), took.Round(time.Second), rawPath)
	}
	for _, f := range rep.failures {
		if f.test == "" {
			fmt.Fprintf(&b, "\nFAIL %s (the package, no failing test: a timeout, panic or build error)\n", f.pkg)
		} else {
			fmt.Fprintf(&b, "\nFAIL %s %s: %d of %d runs\n", f.pkg, f.test, f.fails, f.runs)
		}
		fmt.Fprintf(&b, "  replay: %s\n", replay(f, o))
		for _, l := range excerpt(f, maxOutputLines) {
			fmt.Fprintf(&b, "  | %s\n", l)
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func raceFlag(o options) string {
	if o.race {
		return " -race"
	}
	return ""
}

// replay is the go test command that reruns a failure in the same order.
func replay(f failure, o options) string {
	var b strings.Builder
	b.WriteString("go test")
	b.WriteString(raceFlag(o))
	if f.test != "" {
		parts := strings.Split(f.test, "/")
		for i, p := range parts {
			parts[i] = "^" + p + "$"
		}
		fmt.Fprintf(&b, " -run '%s'", strings.Join(parts, "/"))
	}
	if f.seed != "" {
		b.WriteString(" -shuffle " + f.seed)
	}
	fmt.Fprintf(&b, " -count %d -cpu %s %s", o.count, o.cpu, f.pkg)
	return b.String()
}

// excerpt is up to n non-empty lines of a failure's output: a test's
// last lines (its verdict), or a package's from the first panic on
// (a timeout lists the running tests right after it).
func excerpt(f failure, n int) []string {
	var lines []string
	for l := range strings.SplitSeq(f.output, "\n") {
		if strings.TrimSpace(l) != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) <= n {
		return lines
	}
	if f.test == "" {
		for i, l := range lines {
			if strings.HasPrefix(l, "panic:") {
				lines = lines[i:]
				break
			}
		}
		if len(lines) > n {
			lines = append(lines[:n:n], fmt.Sprintf("… %d more lines", len(lines)-n))
		}
		return lines
	}
	return append([]string{fmt.Sprintf("… %d lines before", len(lines)-n)}, lines[len(lines)-n:]...)
}
