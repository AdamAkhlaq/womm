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
	// size asks the terminal. It is nil if there are no live lines, or none any more.
	size func() (columns, rows int, isTerminal bool)
	now  func() time.Time

	running []live
	// drawn has the lines that are there now.
	drawn []string
	// midLine is true if what was printed last did not end its line.
	midLine bool
}

// live is a command that is running.
type live struct {
	name string
	// began is now if it is not given.
	began time.Time
	// what is said after the time, if there is room for it.
	what string
	// line says the same where there are no live lines.
	line string
}

// newScreen draws nothing if the text is not for a terminal that can move its cursor.
func newScreen(process *Process, text io.Writer, script bool) *screen {
	made := &screen{to: text, now: time.Now}

	// The text of a run for a script goes elsewhere, and size asks about standard output.
	if name := terminalName(process.Environ); !script && name != "" && name != "dumb" {
		made.size = process.TerminalSize
	}

	return made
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
func (s *screen) begin(command live) bool {
	if s == nil {
		return false
	}

	s.mutex.Lock()
	defer s.mutex.Unlock()

	if s.size == nil {
		return false
	}

	if command.began.IsZero() {
		command.began = s.now()
	}

	if i := s.find(command.name); i >= 0 {
		s.running[i] = command
	} else {
		s.running = append(s.running, command)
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
	return slices.IndexFunc(s.running, func(each live) bool { return each.name == name })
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

	s.write(s.erase())
	s.size, s.running = nil, nil
}

// redraw needs the lock, as do those below.
func (s *screen) redraw() {
	if s.size == nil || s.midLine {
		return
	}

	// The window can change at any time, and even go away.
	columns, rows, isTerminal := s.size()
	if !isTerminal || columns < fewestColumns || rows < fewestRows {
		s.giveUp(isTerminal)

		return
	}

	lines := s.lines(columns, rows)
	if !slices.Equal(lines, s.drawn) {
		s.write(s.erase() + strings.Join(lines, ""))
		s.drawn = lines
	}
}

// giveUp ends the live lines for good, and says in whole ones what is running.
func (s *screen) giveUp(isTerminal bool) {
	text := s.erase()
	if !isTerminal {
		text = ""
	}

	for i := range s.running {
		text += s.running[i].line
	}

	s.size, s.running = nil, nil
	s.write(text)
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

	width, now := 0, s.now()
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

// above returns a writer for one of the streams that a user can see on the same terminal.
func (s *screen) above(to io.Writer) io.Writer { return &aboveLines{screen: s, to: to} }

type aboveLines struct {
	screen *screen
	to     io.Writer
}

// Write takes the live lines away, and draws them again once a whole line is there.
func (w *aboveLines) Write(block []byte) (int, error) {
	w.screen.mutex.Lock()
	defer w.screen.mutex.Unlock()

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
