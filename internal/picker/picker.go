// Package picker asks the user to choose from a short list in the terminal.
package picker

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"
)

// ErrCancelled is returned when the user leaves the picker without choosing.
var ErrCancelled = errors.New("cancelled")

// Interactive reports whether the CLI can ask: stdin and stdout are both terminals, so a
// piped command (hatchbox info | jq) never stops to ask.
func Interactive() bool {
	return term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd()))
}

// Pick shows options on the terminal and returns the index chosen with the arrow keys and
// Enter. Nothing is selected at first, so Enter alone does nothing. It draws on the
// controlling terminal, not stdout.
func Pick(title string, options []string) (int, error) {
	in, out, err := openTTY()
	if err != nil {
		return 0, err
	}
	defer in.Close()
	if out != in {
		defer out.Close()
	}

	state, err := term.MakeRaw(int(in.Fd()))
	if err != nil {
		return 0, err
	}
	defer term.Restore(int(in.Fd()), state)

	m := model{options: options, cursor: -1}
	fmt.Fprintf(out, "%s\r\n", title)
	m.render(out, false)
	buf := make([]byte, 8)
	for {
		n, err := in.Read(buf)
		if err != nil {
			return 0, err
		}
		done, err := m.key(buf[:n])
		if err != nil {
			m.clear(out)
			return 0, err
		}
		if done {
			m.clear(out)
			fmt.Fprintf(out, "→ %s\r\n", options[m.cursor])
			return m.cursor, nil
		}
		m.render(out, true)
	}
}

type model struct {
	options []string
	cursor  int // -1 until the user moves
}

// key applies one keypress and reports whether a choice was made.
func (m *model) key(b []byte) (bool, error) {
	switch string(b) {
	// The first arrow press, either way, lands on the first option, never the last
	// (production, when the list is apps)
	case "\x1b[A", "\x1bOA", "k":
		if m.cursor > 0 {
			m.cursor--
		} else {
			m.cursor = 0
		}
	case "\x1b[B", "\x1bOB", "j":
		if m.cursor < len(m.options)-1 {
			m.cursor++
		}
	case "\r", "\n":
		return m.cursor >= 0, nil
	case "\x03", "\x1b", "q":
		return false, ErrCancelled
	}
	return false, nil
}

func (m *model) render(out io.Writer, redraw bool) {
	if redraw {
		fmt.Fprintf(out, "\x1b[%dA", len(m.options)+1)
	}
	for i, option := range m.options {
		marker := "  "
		if i == m.cursor {
			marker = "> "
		}
		fmt.Fprintf(out, "\r\x1b[K%s%s\r\n", marker, option)
	}
	hint := "↑/↓ to move, Enter to choose, Esc to cancel"
	fmt.Fprintf(out, "\r\x1b[K%s\r\n", hint)
}

// clear removes the options and hint, leaving the title.
func (m *model) clear(out io.Writer) {
	lines := len(m.options) + 1
	fmt.Fprintf(out, "\x1b[%dA", lines)
	fmt.Fprint(out, strings.Repeat("\r\x1b[K\x1b[1B", lines))
	fmt.Fprintf(out, "\x1b[%dA", lines)
}
