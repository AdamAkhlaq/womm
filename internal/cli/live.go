package cli

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	// redrawEvery is how often womm looks whether a live line says something else by now.
	redrawEvery = 250 * time.Millisecond

	// In a smaller window womm prints whole lines instead of live ones.
	fewestColumns = 30
	fewestRows    = 3

	// besideName is how many columns a live line has for the time and the space around it.
	besideName = 16
)

// screen draws a line for each command that is running below everything else that womm
// prints, and draws it again as time goes by. All that is written meanwhile, on standard
// output or standard error, has to go through above, so that nothing is torn.
//
// It changes no setting of the terminal and leaves the cursor at the start of the line
// below, so nothing has to be put right if womm ends in the middle. Nil draws nothing.
type screen struct {
	mutex sync.Mutex
	to    io.Writer
	// live is nil if there are no live lines, or none any more.
	live *Live
	// both is true if standard error goes to a terminal too.
	both bool
	// continued is what live.Continued returned.
	continued func(late bool) bool
	// looked is when womm last asked for it.
	looked time.Time

	running []liveLine
	// drawn has the lines that are there now.
	drawn []string
	// midLine is true if what was printed last did not end its line.
	midLine bool
}

// liveLine is a command that is running.
type liveLine struct {
	name string
	// began is now if it is not given.
	began time.Time
	// what is said after the time, if there is room for it.
	what string
	// line says the same where there are no live lines.
	line string
}

// newScreen draws nothing if the text is not for a terminal that can move its cursor, or if
// another job has that. The caller calls end once nothing is drawn any more.
func newScreen(process *Process, text io.Writer, script bool) (made *screen, end func()) {
	made = &screen{to: text}
	name, live := terminalName(process.Environ), process.Live

	// The text of a run for a script goes elsewhere, and size asks about standard output.
	if script || live == nil || name == "" || name == "dumb" {
		return made, func() {}
	}

	if _, _, isTerminal := live.Size(); !isTerminal || live.Behind() {
		return made, func() {}
	}

	made.live, made.both = live, live.Both
	made.continued, end = live.Continued()

	return made, end
}

// ticks returns a channel that says when to call tick, and a function that ends this. There
// is no channel if there are no live lines.
func (s *screen) ticks() (ticks <-chan time.Time, end func()) {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	if s.live == nil {
		return nil, func() {}
	}

	return s.live.Ticks(redrawEvery)
}

// terminalName returns TERM, of which the last one counts.
func terminalName(environ []string) string {
	name := ""

	for _, variable := range environ {
		if value, found := strings.CutPrefix(variable, "TERM="); found {
			name = value
		}
	}

	return name
}

// begin shows that a command is running, in the place of what was shown of it before. If
// it returns false, the caller has to print the line.
func (s *screen) begin(started liveLine) bool {
	if s == nil {
		return false
	}

	s.mutex.Lock()
	defer s.mutex.Unlock()

	if s.live == nil {
		return false
	}

	if started.began.IsZero() {
		started.began = s.live.Now()
	}

	if i := s.find(started.name); i >= 0 {
		s.running[i] = started
	} else {
		s.running = append(s.running, started)
	}

	s.redraw()

	return true
}

// finish forgets a command. Its line goes with the next one that is printed.
func (s *screen) finish(name string) {
	if s == nil {
		return
	}

	s.mutex.Lock()
	defer s.mutex.Unlock()

	if i := s.find(name); i >= 0 {
		s.running = slices.Delete(s.running, i, i+1)
	}
}

func (s *screen) find(name string) int {
	return slices.IndexFunc(s.running, func(each liveLine) bool { return each.name == name })
}

// tick draws the lines again if they say something else by now.
func (s *screen) tick() {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	s.redraw()
}

// end takes the lines away. From then on everything is printed as it is.
func (s *screen) end() {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	s.look()
	s.write(s.erase())
	s.live, s.running = nil, nil
}

// look ends the live lines, and takes nothing away, if something else may have printed
// below them: another job has the terminal, or had it while womm was stopped. It needs the
// lock, as do those below, and has to come before every erase.
func (s *screen) look() {
	if s.live == nil || s.midLine {
		return
	}

	// The first tick after a stop can come before the signal, but it comes late. Without
	// lines there was nothing to print below.
	now, there := s.live.Now(), len(s.drawn) > 0
	continued := s.continued(there && now.Sub(s.looked) > 2*redrawEvery)
	s.looked = now

	if there && continued || s.live.Behind() {
		s.drawn = nil
		s.giveUp()
	}
}

func (s *screen) redraw() {
	s.look()

	if s.live == nil || s.midLine {
		return
	}

	// The window can change at any time, and even go away.
	columns, rows, isTerminal := s.live.Size()
	if !isTerminal {
		s.drawn = nil
	}

	if !isTerminal || columns < fewestColumns || rows < fewestRows {
		s.giveUp()

		return
	}

	lines := s.lines(columns, rows)
	if !slices.Equal(lines, s.drawn) {
		s.write(s.erase() + strings.Join(lines, ""))
		s.drawn = lines
	}
}

// giveUp ends the live lines for good, and says in whole ones what is running.
func (s *screen) giveUp() {
	lines := []string{s.erase()}
	for i := range s.running {
		lines = append(lines, s.running[i].line)
	}

	s.live, s.running = nil, nil
	s.write(strings.Join(lines, ""))
}

// erase returns what takes the lines away, and leaves alone whatever is above them.
func (s *screen) erase() string {
	if len(s.drawn) == 0 {
		return ""
	}

	up := len(s.drawn)
	s.drawn = nil

	return fmt.Sprintf("\r\x1b[%dA\x1b[J", up)
}

// write leaves an error to whatever is printed next, which meets the same one.
func (s *screen) write(text string) {
	if text != "" {
		_, _ = io.WriteString(s.to, text)
	}
}

// lines returns what to draw, with a line break after each. No line reaches the last
// column, where a terminal could begin another line by itself, and there is always room
// for the cursor below them.
func (s *screen) lines(columns, rows int) []string {
	shown := s.running
	if len(shown) > rows-1 {
		shown = shown[:rows-2]
	}

	width, now := 0, s.live.Now()
	names := make([]string, len(shown))

	for i := range shown {
		names[i] = cut(shown[i].name, columns-1-besideName)
		width = max(width, len(names[i]))
	}

	lines := make([]string, 0, len(shown)+1)

	for i := range shown {
		line := fmt.Sprintf("  %-*s   %s", width, names[i], duration(max(0, now.Sub(shown[i].began))))
		if len(line)+len(shown[i].what) < columns {
			line += shown[i].what
		}

		lines = append(lines, cut(line, columns-1)+"\n")
	}

	// There are at least two, because a single one would have had this row.
	if more := len(s.running) - len(shown); more > 0 {
		lines = append(lines, cut(fmt.Sprintf("  and %d more", more), columns-1)+"\n")
	}

	return lines
}

// cut shortens a text to a number of columns. Each byte takes one, because womm.yml allows
// only small letters, digits and dashes in a name. Anything else becomes a question mark.
func cut(text string, columns int) string {
	const dots = "..."

	text = strings.Map(func(char rune) rune {
		if char < ' ' || char > '~' {
			return '?'
		}

		return char
	}, text)

	if len(text) <= columns {
		return text
	}

	return text[:columns-len(dots)] + dots
}

// above returns a writer for the text of the run. Without live lines it is the stream itself.
// Ask for it before anything is written.
func (s *screen) above(to io.Writer) io.Writer {
	if s.live == nil {
		return to
	}

	return &aboveLines{screen: s, to: to}
}

// aboveToo is above for standard error. If that is no terminal, it needs no care, and waits
// for nothing that the terminal does not take.
func (s *screen) aboveToo(to io.Writer) io.Writer {
	if !s.both {
		return to
	}

	return s.above(to)
}

type aboveLines struct {
	screen *screen
	to     io.Writer
}

// Write takes the live lines away, and draws them again once a whole line is there.
func (w *aboveLines) Write(block []byte) (int, error) {
	w.screen.mutex.Lock()
	defer w.screen.mutex.Unlock()

	w.screen.look()
	w.screen.write(w.screen.erase())

	written, err := w.to.Write(block)
	if len(block) > 0 {
		w.screen.midLine = block[len(block)-1] != '\n'
	}

	if err == nil {
		w.screen.redraw()
	}

	return written, err
}
