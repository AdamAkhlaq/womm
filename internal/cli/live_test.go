package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/engine"
	"github.com/AdamAkhlaq/womm/internal/runlog"
	"github.com/AdamAkhlaq/womm/internal/terminaltest"
)

// display shows what a terminal would, for the few sequences that womm uses.
type display struct {
	t *testing.T
	// raw has every write, and lines what is to be seen, with the cursor in the last one.
	raw   []string
	lines []string
	seen  func(text string)
}

func newDisplay(t *testing.T) *display {
	t.Helper()

	return &display{t: t, lines: []string{""}, seen: func(string) {}}
}

func (d *display) Write(block []byte) (int, error) {
	text := string(block)
	d.raw = append(d.raw, text)

	if rest, found := strings.CutPrefix(text, "\r\x1b["); found {
		number, after, _ := strings.Cut(rest, "A\x1b[J")

		// Without a number it is 0, which is never right.
		up, _ := strconv.Atoi(number)
		if up < 1 || up >= len(d.lines) || d.lines[len(d.lines)-1] != "" {
			d.t.Errorf("%q cannot be right below %q", text, d.lines)

			return len(block), nil
		}

		d.lines = append(d.lines[:len(d.lines)-1-up], "")
		text = after
	}

	if strings.ContainsAny(text, "\r\x1b") {
		d.t.Errorf("%q has a sequence that this terminal does not know", text)
	}

	parts := strings.Split(text, "\n")
	d.lines[len(d.lines)-1] += parts[0]
	d.lines = append(d.lines, parts[1:]...)
	d.seen(d.String())

	return len(block), nil
}

func (d *display) String() string { return strings.Join(d.lines, "\n") }

func (d *display) assert(want string) {
	d.t.Helper()

	if d.String() != want {
		d.t.Errorf("the terminal shows %q, want %q", d.String(), want)
	}
}

// window is a terminal whose size and clock a test sets.
type window struct {
	columns, rows int
	isTerminal    bool
	time          time.Time
	behind        bool
	// continued is whether womm was stopped, and late whether that was asked for with care.
	continued, late, ended bool
	ticks                  chan time.Time
	every                  time.Duration
}

func newWindow() *window {
	return &window{columns: 80, rows: 24, isTerminal: true, time: time.Unix(100_000, 0), ticks: make(chan time.Time, 1)}
}

// live has the terminal for standard error too.
func (w *window) live() *Live {
	return &Live{
		Size:      func() (columns, rows int, isTerminal bool) { return w.columns, w.rows, w.isTerminal },
		Behind:    func() bool { return w.behind },
		Both:      true,
		Continued: func() (continued func(bool) bool, end func()) { return w.wasStopped, func() { w.ended = true } },
		Ticks: func(every time.Duration) (ticks <-chan time.Time, end func()) {
			w.every = every

			return w.ticks, func() {}
		},
		Now: func() time.Time { return w.time },
	}
}

func (w *window) screen(to *display) *screen {
	return &screen{to: to, live: w.live(), both: true, continued: w.wasStopped}
}

func (w *window) wasStopped(late bool) bool {
	was := w.continued
	w.continued, w.late = false, late

	return was
}

func (w *window) running(command runlog.Command) *engine.Result {
	return &engine.Result{Command: command, State: engine.Running, Started: w.time}
}

func TestLiveLines(t *testing.T) {
	t.Parallel()

	window, shown := newWindow(), newDisplay(t)
	screen := window.screen(shown)
	summary := &summary{out: &output{to: screen.above(shown)}, screen: screen, now: window.time}
	stderr := screen.above(shown)

	summary.print("womm\n\n")
	summary.progress(window.running(runlog.Check("unit")))
	shown.assert("womm\n\n  unit   0s\n")

	window.time = window.time.Add(62 * time.Second)

	summary.progress(window.running(runlog.Check("integration")))
	shown.assert("womm\n\n  unit          1m 2s\n  integration   0s\n")

	// Nothing is written while the lines stay the same.
	writes := len(shown.raw)
	window.time = window.time.Add(time.Second / 2)

	screen.tick()

	if len(shown.raw) != writes {
		t.Errorf("a tick wrote %q", shown.raw[writes:])
	}

	// The last column stays free, so that no terminal wraps the line.
	window.columns, window.time = 30, window.time.Add(time.Second/2)

	screen.tick()
	shown.assert("womm\n\n  unit          1m 3s\n  integration   1s\n")

	report(stderr, "careful\n")
	shown.assert("womm\n\nwomm: careful\n  unit          1m 3s\n  integration   1s\n")

	// Not in the middle of a line that something else has begun.
	_, _ = stderr.Write([]byte("half"))

	screen.tick()
	shown.assert("womm\n\nwomm: careful\nhalf")

	_, _ = stderr.Write([]byte(" and half\n"))
	shown.assert("womm\n\nwomm: careful\nhalf and half\n  unit          1m 3s\n  integration   1s\n")

	passed := ended(runlog.Check("unit"), engine.Passed)
	summary.progress(&passed)
	shown.assert("womm\n\nwomm: careful\nhalf and half\n  unit ended: 0s\n  integration   1s\n")

	screen.end()
	shown.assert("womm\n\nwomm: careful\nhalf and half\n  unit ended: 0s\n")

	writes = len(shown.raw)

	screen.tick()
	summary.progress(window.running(runlog.Check("late")))

	if after := shown.raw[writes:]; !slices.Equal(after, []string{"  late started\n"}) {
		t.Errorf("after the end came %q", after)
	}
}

func TestLiveSetup(t *testing.T) {
	t.Parallel()

	window, shown := newWindow(), newDisplay(t)
	screen := window.screen(shown)
	summary := &summary{out: &output{to: screen.above(shown)}, screen: screen, now: window.time}

	// One line for setup, whatever it is doing, which counts from when it began to do that.
	for _, step := range []struct {
		state engine.State
		want  string
	}{
		{engine.Restoring, "  setup   0s, being restored from an earlier run\n"},
		{engine.Running, "  setup   2s\n"},
		{engine.Saving, "  setup   0s, being saved for later runs\n"},
	} {
		// The engine says when the command began, which is a little earlier than now. For what
		// is no command womm goes by its own clock.
		began := window.time.Add(time.Minute)
		window.time = began.Add(2 * time.Second)

		summary.progress(&engine.Result{Command: runlog.Setup(), State: step.state, Started: began})
		shown.assert(step.want)
	}
}

func TestLiveLinesEnd(t *testing.T) {
	t.Parallel()

	const whole = "  unit started\n  lint started\n"

	for name, test := range map[string]struct {
		change func(*window)
		want   string
	}{
		// What was drawn stays where nothing can be taken away.
		"no terminal any more": {func(w *window) { w.isTerminal = false }, "  unit   0s\n  lint   0s\n" + whole},
		"too narrow":           {func(w *window) { w.columns = 29 }, whole},
		"too low":              {func(w *window) { w.rows = 2 }, whole},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			window, shown := newWindow(), newDisplay(t)
			screen := window.screen(shown)
			summary := &summary{out: &output{to: screen.above(shown)}, screen: screen, now: window.time}

			summary.progress(window.running(runlog.Check("unit")))
			summary.progress(window.running(runlog.Check("lint")))
			shown.assert("  unit   0s\n  lint   0s\n")

			test.change(window)
			screen.tick()
			shown.assert(test.want)

			// For good, also if the window is large again.
			window.columns, window.rows, window.isTerminal = 80, 24, true
			window.time = window.time.Add(time.Minute)

			screen.tick()
			summary.progress(window.running(runlog.Check("next")))
			shown.assert(test.want + "  next started\n")
		})
	}
}

func TestLinesFitTheWindow(t *testing.T) {
	t.Parallel()

	window := newWindow()
	screen := window.screen(newDisplay(t))

	long := strings.Repeat("x", 64)
	for _, name := range []string{long, "b", "c", "d"} {
		screen.running = append(screen.running, liveLine{name: name, began: window.time.Add(-(10*time.Hour + 10*time.Minute + 10*time.Second)), what: ", more than fits"})
	}

	// One row is left for the cursor.
	for rows, want := range map[int]int{3: 2, 4: 3, 5: 4, 6: 4} {
		lines := screen.lines(80, rows)
		if len(lines) != want {
			t.Errorf("%d lines in %d rows, want %d: %q", len(lines), rows, want, lines)
		}

		if last := lines[len(lines)-1]; rows < 5 && last != "  and "+strconv.Itoa(6-rows)+" more\n" {
			t.Errorf("in %d rows the last line is %q", rows, last)
		}
	}

	for _, columns := range []int{30, 40, 80, 200} {
		line := screen.lines(columns, 24)[0]
		if len(line) > columns || !strings.Contains(line, "   10h 10m 10s") || strings.Contains(line, "fits") != (columns == 200) {
			t.Errorf("in %d columns the line is %q", columns, line)
		}
	}

	// The smallest window, in which there is still one.
	window.columns, window.rows = 30, 3
	screen.tick()

	if screen.live == nil || len(screen.drawn) != 2 {
		t.Errorf("in the smallest window there are the lines %q", screen.drawn)
	}

	if got := cut("é\x1b\t世ab", 80); got != "????ab" {
		t.Errorf("cut gives %q", got)
	}
}

// assertLive checks whether there are live lines, and that the streams and the signals of the
// process are left alone without them.
func assertLive(t *testing.T, name string, process *Process, script, want bool) {
	t.Helper()

	var stdout, stderr strings.Builder

	screen, end := newScreen(process, &stdout, script)
	ticks, endTicks := screen.ticks()

	if got := []bool{screen.live != nil, screen.continued != nil, ticks != nil, screen.above(&stdout) != io.Writer(&stdout), screen.aboveToo(&stderr) != io.Writer(&stderr)}; slices.Contains(got, !want) {
		t.Errorf("%s: live lines, signals, ticks and the two writers are %t, want all %t", name, got, want)
	}

	endTicks()
	end()
}

func TestWhereLiveLinesAre(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		environ []string
		script  bool
		want    bool
	}{
		"a terminal":                     {[]string{"TERM=xterm-256color"}, false, true},
		"for a script":                   {[]string{"TERM=xterm-256color"}, true, false},
		"dumb":                           {[]string{"TERM=dumb"}, false, false},
		"no name":                        {[]string{"TERMS=xterm"}, false, false},
		"an empty name":                  {[]string{"TERM="}, false, false},
		"the last counts":                {[]string{"TERM=xterm", "TERM=dumb"}, false, false},
		"the last counts, which is good": {[]string{"TERM=dumb", "TERM=xterm"}, false, true},
	} {
		window := newWindow()
		assertLive(t, name, &Process{Environ: test.environ, Live: window.live()}, test.script, test.want)

		if window.ended != test.want {
			t.Errorf("%s: womm stopped waiting for signals: %t, want %t", name, window.ended, test.want)
		}
	}

	xterm := []string{"TERM=xterm"}
	assertLive(t, "nothing to ask", &Process{Environ: xterm}, false, false)

	window := newWindow()
	window.behind = true
	assertLive(t, "in the background", &Process{Environ: xterm, Live: window.live()}, false, false)

	window = newWindow()
	window.isTerminal = false
	assertLive(t, "no terminal", &Process{Environ: xterm, Live: window.live()}, false, false)
}

func TestFollow(t *testing.T) {
	t.Parallel()

	window, shown := newWindow(), newDisplay(t)
	screen := window.screen(shown)
	summary := &summary{out: &output{to: screen.above(shown)}, screen: screen, now: window.time}
	progress, ticks := make(chan engine.Result), make(chan time.Time)

	var following sync.WaitGroup

	following.Go(func() { summary.follow(progress, ticks) })

	progress <- *window.running(runlog.Check("unit"))

	// The first tick is taken once the result is dealt with. The clock is read under the
	// lock of the screen.
	ticks <- time.Time{}

	screen.mutex.Lock()
	window.time = window.time.Add(time.Second)
	screen.mutex.Unlock()

	ticks <- time.Time{}

	close(progress)
	following.Wait()
	shown.assert("")

	if !strings.Contains(strings.Join(shown.raw, ""), "\r\x1b[1A\x1b[J  unit   1s\n") {
		t.Errorf("the second tick drew nothing: %q", shown.raw)
	}
}

// liveProcess has both streams on one terminal.
func (p *project) liveProcess(shown *display) *Process {
	process := p.process(p.repo.Dir())
	process.Environ = append(process.Environ, "TERM=xterm")
	process.Live = newWindow().live()
	process.Stdout, process.Stderr = shown, shown
	process.Stops = stops(false, false, false)

	return process
}

func TestRunOnATerminal(t *testing.T) {
	t.Parallel()

	p := newProject(t)
	p.repo.Write("womm.yml", "version: 1\nbase: main\nchecks: [{name: unit, run: 'true'}, {name: lint, run: 'true'}]\n")
	p.repo.Commit("checks")

	shown := newDisplay(t)
	if code := Main(t.Context(), []string{"--no-mark"}, p.liveProcess(shown)); code != exitOK {
		t.Errorf("exit code %d", code)
	}

	raw, text := strings.Join(shown.raw, ""), shown.String()
	if !strings.Contains(raw, "\x1b[J") || strings.Contains(text, "started") || strings.Count(text, " ended: ") != 2 || !strings.HasSuffix(text, "Not marked: --no-mark was given\n") {
		t.Errorf("the terminal shows %q after %q", text, raw)
	}

	stdout, stderr := newDisplay(t), newDisplay(t)
	process := p.liveProcess(stdout)
	process.Stderr = stderr

	if code := Main(t.Context(), []string{"--no-mark", "--json"}, process); code != exitOK {
		t.Errorf("exit code %d with --json", code)
	}

	raw = strings.Join(append(stdout.raw, stderr.raw...), "")
	if strings.Contains(raw, "\x1b") || strings.Count(stderr.String(), " started\n") != 2 {
		t.Errorf("--json printed %q", raw)
	}
}

func TestStoppedOnATerminal(t *testing.T) {
	t.Parallel()

	p := newProject(t)
	p.repo.Write("womm.yml", "version: 1\nbase: main\nchecks: [{name: unit, run: exec sleep 60}]\n")
	p.repo.Commit("checks")

	shown := newDisplay(t)
	process := p.liveProcess(shown)
	process.Stops = func(ctx context.Context) (context.Context, <-chan struct{}, func()) {
		ctx, cancel := context.WithCancelCause(ctx)
		shown.seen = func(text string) {
			if strings.HasSuffix(durations.ReplaceAllString(text, "0s"), "\n  unit   0s\n") {
				cancel(errors.New("test signal"))
			}
		}

		return ctx, nil, func() { cancel(nil) }
	}

	if code := Main(t.Context(), []string{"--no-mark"}, process); code != exitInterrupted {
		t.Errorf("exit code %d", code)
	}

	// The message can come after the line for the end of the check.
	text := durations.ReplaceAllString(shown.String(), "0s")
	if strings.Contains(text, "\n  unit   0s\n") || !strings.Contains(text, "\nwomm: stopping: waiting") || !strings.HasSuffix(text, "Not marked: --no-mark was given\n") {
		t.Errorf("the terminal shows %q", text)
	}
}

// What a shell or another program printed meanwhile is below the live lines, so nothing may
// be taken away any more.
func TestLiveLinesOfAnotherJob(t *testing.T) {
	t.Parallel()

	events := map[string]func(*window){
		"another job in front": func(w *window) { w.behind = true },
		"stopped and going on": func(w *window) { w.continued = true },
	}
	actions := map[string]func(*summary, io.Writer){
		"a tick":    func(s *summary, _ io.Writer) { s.screen.tick() },
		"a warning": func(_ *summary, stderr io.Writer) { report(stderr, "careful\n") },
		"a result":  func(s *summary, _ io.Writer) { s.print("  done\n") },
		"a start":   func(s *summary, _ io.Writer) { s.screen.begin(liveLine{name: "lint", line: "  lint started\n"}) },
		"the end":   func(s *summary, _ io.Writer) { s.screen.end() },
	}

	for event, happens := range events {
		for action, do := range actions {
			window, shown := newWindow(), newDisplay(t)
			screen := window.screen(shown)
			summary := &summary{out: &output{to: screen.above(shown)}, screen: screen, now: window.time}
			stderr := screen.aboveToo(shown)

			summary.progress(window.running(runlog.Check("unit")))

			writes := len(shown.raw)

			happens(window)
			do(summary, stderr)

			// For good, also when womm is in front again.
			window.behind, window.time = false, window.time.Add(time.Minute)

			screen.tick()
			report(stderr, "late\n")
			screen.end()

			after := strings.Join(shown.raw[writes:], "")
			if strings.Contains(after, "\x1b") || !strings.HasPrefix(after, "  unit started\n") || strings.Count(after, " started\n") > 2 || !strings.HasSuffix(after, "womm: late\n") {
				t.Errorf("%s, then %s: womm wrote %q", event, action, after)
			}
		}
	}

	// Nothing is lost if nothing was there.
	window, shown := newWindow(), newDisplay(t)
	screen := window.screen(shown)
	window.continued = true

	(&summary{screen: screen}).progress(window.running(runlog.Check("unit")))
	shown.assert("  unit   0s\n")
}

// The rest of Live is tried by the tests of the real program.
func TestRealLive(t *testing.T) {
	t.Parallel()

	live := System().Live

	continued, end := live.Continued()
	if continued(false) {
		t.Error("womm was stopped before there was a signal")
	}

	// It is never faster than that, however busy the machine is.
	if started := time.Now(); continued(true) || time.Since(started) < 200*time.Millisecond {
		t.Errorf("womm waited only %s for a signal", time.Since(started))
	}

	if err := syscall.Kill(os.Getpid(), syscall.SIGCONT); err != nil {
		t.Fatal(err)
	}

	// However long the signal takes.
	for !continued(true) {
		t.Log("the signal is late")
	}

	end()

	ticks, end := live.Ticks(time.Millisecond)
	<-ticks
	end()
}

// The lines of a real run move with the ticks and the clock.
func TestRunMovesItsLines(t *testing.T) {
	t.Parallel()

	release := filepath.Join(t.TempDir(), "release")
	if err := syscall.Mkfifo(release, 0o600); err != nil {
		t.Fatal(err)
	}

	gate, err := os.OpenFile(release, os.O_RDWR, 0) //nolint:gosec // The path is in the test's own folder.
	if err != nil {
		t.Fatal(err)
	}
	defer gate.Close() //nolint:errcheck // Everything has gone through it.

	p := newProject(t)
	p.repo.Write("womm.yml", "version: 1\nbase: main\nchecks: [{name: unit, run: read -r line < '"+release+"', timeout: 1m}]\n")
	p.repo.Commit("checks")

	window, shown := newWindow(), newDisplay(t)
	window.time = time.Now()
	process := p.liveProcess(shown)
	process.Live = window.live()

	first := regexp.MustCompile(`\n {2}unit {3}0s\n$`)
	// The check began a moment after the clock of the test was set.
	later := regexp.MustCompile(`\n {2}unit {3}(59m \d+s|1h 0m 0s)\n$`)
	moved := false

	// All of this is under the lock of the screen, as whatever reads the clock.
	shown.seen = func(text string) {
		switch {
		case first.MatchString(text):
			window.time = window.time.Add(time.Hour)
			window.ticks <- time.Time{}
		case later.MatchString(text) && !moved:
			moved = true

			if _, err := gate.WriteString("go on\n"); err != nil {
				t.Error(err)
			}
		}
	}

	if code := Main(t.Context(), []string{"--no-mark"}, process); code != exitOK || !moved || !window.ended || window.every != 250*time.Millisecond {
		t.Errorf("exit code %d, the line moved: %t, womm stopped waiting for signals: %t, it looks every %s, in %q", code, moved, window.ended, window.every, shown.raw)
	}
}

// callingWriter calls a function for each write.
type callingWriter func(text string)

func (w callingWriter) Write(block []byte) (int, error) {
	w(string(block))

	return len(block), nil
}

// Whoever reads standard error learns that womm is stopping, also while nobody takes what
// it writes on standard output.
func TestStoppingIsSaidWhileNobodyReads(t *testing.T) {
	t.Parallel()

	p := newProject(t)
	p.repo.Write("womm.yml", "version: 1\nbase: main\nchecks: [{name: unit, run: exec sleep 60}]\n")
	p.repo.Commit("checks")

	// One after the other, because they share a working folder.
	for name, isTerminal := range map[string]bool{"a pipe": false, "a terminal after Ctrl-S": true} {
		window := newWindow()
		window.isTerminal = isTerminal

		ctx, stop := context.WithCancelCause(t.Context())
		said, saying := context.WithCancel(t.Context())

		// So that the test ends if the message waits for standard output.
		giveUp := time.AfterFunc(time.Minute, func() {
			t.Errorf("%s: womm does not say that it is stopping", name)
			saying()
		})

		process := p.liveProcess(newDisplay(t))
		process.Live = window.live()
		process.Live.Both = false
		process.Stdout = callingWriter(func(string) {
			stop(errors.New("test signal"))
			<-said.Done()
		})
		process.Stderr = callingWriter(func(text string) {
			if strings.HasPrefix(text, "womm: stopping: ") {
				saying()
			}
		})
		process.Stops = func(context.Context) (context.Context, <-chan struct{}, func()) { return ctx, nil, func() {} }

		if code := Main(t.Context(), []string{"--no-mark"}, process); code != exitInterrupted {
			t.Errorf("%s: exit code %d", name, code)
		}

		giveUp.Stop()
		saying()
	}
}

// asksBoth makes this program print whether womm takes standard error for a terminal.
const asksBoth = "asks Both"

func TestMain(m *testing.M) {
	terminaltest.Lead()

	if err := leadNowhere(); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)

		os.Exit(1)
	}

	if len(os.Args) == 2 && os.Args[1] == asksBoth {
		_, _ = fmt.Println("both:", System().Live.Both)

		os.Exit(0)
	}

	os.Exit(m.Run())
}

// leadNowhere keeps a test that hands on its own environment, or one that it made up, from
// starting gh and from reaching GitHub. Nobody listens at the address.
func leadNowhere() error {
	const nowhere = "http://127.0.0.1:1"

	return errors.Join(
		os.Setenv("WOMM_GITHUB_TOKEN", "made-up-token"), os.Setenv("WOMM_TEST_API_URL", nowhere),
		// Go takes the proxy from here, whatever environment womm is given.
		os.Setenv("HTTPS_PROXY", nowhere), os.Unsetenv("https_proxy"), os.Unsetenv("NO_PROXY"), os.Unsetenv("no_proxy"),
	)
}

func TestTheEnvironmentLeadsNowhere(t *testing.T) {
	t.Parallel()

	// The value itself could be a real token.
	if os.Getenv("WOMM_GITHUB_TOKEN") != "made-up-token" {
		t.Error("womm would ask gh for a token")
	}

	request := &http.Request{URL: &url.URL{Scheme: "https", Host: "api.github.com"}}
	if proxy, err := http.ProxyFromEnvironment(request); err != nil || proxy == nil || proxy.String() != os.Getenv("WOMM_TEST_API_URL") || proxy.Port() != "1" {
		t.Errorf("a request to GitHub would not end at a proxy that is not there (%v)", err)
	}
}

func TestBothIsAboutStandardError(t *testing.T) {
	t.Parallel()

	for command, want := range map[string]string{
		`"$0" "$1"`:             "both: true\r\n",
		`"$0" "$1" 2>/dev/null`: "both: false\r\n",
		`"$0" "$1" | cat`:       "both: true\r\n",
	} {
		asks := exec.CommandContext(t.Context(), "sh", "-c", command, os.Args[0], asksBoth) //nolint:gosec // This is the program of the test itself.
		if got := terminaltest.Run(t, asks, terminaltest.Front); got != want {
			t.Errorf("%s printed %q, want %q", command, got, want)
		}
	}
}

func TestArrives(t *testing.T) {
	t.Parallel()

	signals := make(chan os.Signal, 1)
	if arrives(signals, false, time.Hour) || arrives(signals, true, 0) {
		t.Error("a signal arrived that nobody sent")
	}

	signals <- syscall.SIGCONT

	if !arrives(signals, false, 0) {
		t.Error("womm did not see a signal that was there")
	}

	// One that comes while womm waits for it.
	go func() { signals <- syscall.SIGCONT }()

	if !arrives(signals, true, time.Minute) {
		t.Error("womm did not wait for a signal")
	}
}

// womm waits for the signal only if a tick is late, since it may have been stopped then.
func TestLateTick(t *testing.T) {
	t.Parallel()

	window, shown := newWindow(), newDisplay(t)
	screen := window.screen(shown)

	(&summary{screen: screen}).progress(window.running(runlog.Check("unit")))

	if window.late {
		t.Error("womm waited for a signal before it had drawn anything")
	}

	for _, step := range []struct {
		after time.Duration
		late  bool
	}{{250 * time.Millisecond, false}, {500 * time.Millisecond, false}, {501 * time.Millisecond, true}, {0, false}} {
		window.time = window.time.Add(step.after)
		screen.tick()

		if window.late != step.late {
			t.Errorf("after %s womm waited: %t, want %t", step.after, window.late, step.late)
		}
	}
}
