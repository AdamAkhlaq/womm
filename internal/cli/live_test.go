package cli

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/engine"
	"github.com/AdamAkhlaq/womm/internal/runlog"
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
}

func newWindow() *window {
	return &window{columns: 80, rows: 24, isTerminal: true, time: time.Unix(100_000, 0)}
}

func (w *window) size() (columns, rows int, isTerminal bool) { return w.columns, w.rows, w.isTerminal }

func (w *window) screen(to *display) *screen {
	return &screen{to: to, size: w.size, now: func() time.Time { return w.time }}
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
		{engine.Running, "  setup   0s\n"},
		{engine.Saving, "  setup   0s, being saved for later runs\n"},
	} {
		window.time = window.time.Add(time.Minute)

		summary.progress(&engine.Result{Command: runlog.Setup(), State: step.state, Started: window.time})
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
		"too narrow":           {func(w *window) { w.columns = fewestColumns - 1 }, whole},
		"too low":              {func(w *window) { w.rows = fewestRows - 1 }, whole},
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
			*window = *newWindow()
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
		screen.running = append(screen.running, live{name: name, began: window.time.Add(-(10*time.Hour + 10*time.Minute + 10*time.Second)), what: ", more than fits"})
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

	for _, columns := range []int{fewestColumns, 40, 80, 200} {
		line := screen.lines(columns, 24)[0]
		if len(line) > columns || !strings.Contains(line, "   10h 10m 10s") || strings.Contains(line, "fits") != (columns == 200) {
			t.Errorf("in %d columns the line is %q", columns, line)
		}
	}

	if got := cut("é\x1b\t世ab", 80); got != "????ab" {
		t.Errorf("cut gives %q", got)
	}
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
		process := &Process{Environ: test.environ, TerminalSize: newWindow().size}
		if screen := newScreen(process, newDisplay(t), test.script); (screen.size != nil) != test.want {
			t.Errorf("%s: live lines %t, want %t", name, !test.want, test.want)
		}
	}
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
	process.TerminalSize = newWindow().size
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

	text := durations.ReplaceAllString(shown.String(), "0s")
	if strings.Contains(text, "\n  unit   0s\n") || !strings.Contains(text, "\n\nwomm: stopping: waiting") || !strings.HasSuffix(text, "Not marked: --no-mark was given\n") {
		t.Errorf("the terminal shows %q", text)
	}
}
