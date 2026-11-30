package app

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/google/uuid"
)

// fakeScreen stands in for the device shell's terminal: its grid, and what the
// console sends to the shell.
type fakeScreen struct {
	text string
	sent []string
}

func (f *fakeScreen) Text() string  { return f.text }
func (f *fakeScreen) Send(b []byte) { f.sent = append(f.sent, string(b)) }
func (f *fakeScreen) last() string {
	if len(f.sent) == 0 {
		return ""
	}
	return f.sent[len(f.sent)-1]
}

// newShellHost builds a device shell console on the fake screen, as a new one
// starts: at a prompt with an empty history.
func newShellHost(screen *fakeScreen) *consoleHost {
	return &consoleHost{screen: screen, history: &shellHistory{}, lineStart: true}
}

// typePrompt types the first key of a line and lets the shell echo the line: the
// console captures the prompt at the key, before the echo lands on the grid.
func typePrompt(screen *fakeScreen, host *consoleHost, prompt, line string) {
	host.keys(0, 'x')
	screen.text = prompt + line
}

func TestTheShellConsoleRemembersTheLineItRuns(t *testing.T) {
	screen := &fakeScreen{text: "device:/ $ "}
	host := newShellHost(screen)

	typePrompt(screen, host, "device:/ $ ", "ls -l /sdcard")
	// Enter goes on to the shell, so the line runs: the console only records it.
	if host.keys(0, ui.KeyEnter) {
		t.Fatal("Enter was swallowed: the command would never run")
	}
	if got := host.history.entries; len(got) != 1 || got[0] != "ls -l /sdcard" {
		t.Fatalf("history = %q, want the line that was run", got)
	}
}

func TestTheShellConsoleWalksTheHistoryInsteadOfTheEditor(t *testing.T) {
	screen := &fakeScreen{text: "device:/ $ "}
	host := newShellHost(screen)

	typePrompt(screen, host, "device:/ $ ", "echo one")
	host.keys(0, ui.KeyEnter)

	// The next prompt, with half a line typed on it.
	typePrompt(screen, host, "device:/ $ ", "half")
	if !host.keys(0, ui.KeyUp) {
		t.Fatal("Up was left to the shell, which has no line editor to take it")
	}
	// The console kills the line the tty holds (\x15) and types the entry, so
	// the shell ends up with it ready to be edited and entered.
	if want := "\x15echo one"; screen.last() != want {
		t.Fatalf("sent %q, want %q", screen.last(), want)
	}
	// The half-typed line is kept as the walk's last entry, as a shell does.
	screen.text = "device:/ $ echo one" // the console typed it
	host.keys(0, ui.KeyDown)
	if want := "half"; screen.last() != want {
		t.Fatalf("sent %q, want %q", screen.last(), want)
	}
}

func TestTheShellConsoleHistoryStopsAtBothEnds(t *testing.T) {
	screen := &fakeScreen{text: "device:/ $ "}
	host := newShellHost(screen)

	typePrompt(screen, host, "device:/ $ ", "only")
	host.keys(0, ui.KeyEnter)

	typePrompt(screen, host, "device:/ $ ", "draft")
	host.keys(0, ui.KeyUp) // to "only"
	sent := len(screen.sent)
	host.keys(0, ui.KeyUp) // past the oldest: nothing sent
	if len(screen.sent) != sent {
		t.Fatalf("Up past the oldest sent %q", screen.last())
	}
	host.keys(0, ui.KeyDown) // back to the draft
	if want := "\x15draft"; screen.last() != want {
		t.Fatalf("sent %q, want %q", screen.last(), want)
	}
	sent = len(screen.sent)
	host.keys(0, ui.KeyDown) // past the newest: nothing sent
	if len(screen.sent) != sent {
		t.Fatalf("Down past the newest sent %q", screen.last())
	}
}

// A program that owns the screen has no prompt of the shell's, and typing into
// it must not be recorded as a command.
func TestTheShellConsoleKeepsOutOfAFullScreenProgram(t *testing.T) {
	screen := &fakeScreen{text: "device:/ $ "}
	host := newShellHost(screen)
	typePrompt(screen, host, "device:/ $ ", "vi /sdcard/a.txt")
	host.keys(0, ui.KeyEnter)

	// vi draws its own screen: the last line is not the prompt.
	host.lineStart = false
	screen.text = "-- INSERT --\n~\n~\n"
	if host.keys(0, ui.KeyUp) == false {
		t.Fatal("Up reached vi as an escape sequence")
	}
	if len(screen.sent) != 0 {
		t.Fatalf("the console typed into vi: %q", screen.sent)
	}
	screen.text = "-- INSERT --\n~\n~\ni-am-typing"
	host.keys(0, ui.KeyEnter)
	if len(host.history.entries) != 1 {
		t.Fatalf("history = %q, want only the command", host.history.entries)
	}
}

// A continuation is not a command of its own: its next line comes with the
// shell's secondary prompt, which is not the one captured.
func TestTheShellConsoleSkipsContinuationLines(t *testing.T) {
	screen := &fakeScreen{text: "device:/ $ "}
	host := newShellHost(screen)

	typePrompt(screen, host, "device:/ $ ", `echo a \`)
	host.keys(0, ui.KeyEnter)
	// The shell prints "> " and the user finishes the command there.
	host.keys(0, 'x')
	screen.text = `> b`
	host.keys(0, ui.KeyEnter)

	if len(host.history.entries) != 0 {
		t.Fatalf("history = %q, want neither half of a continuation", host.history.entries)
	}
}

func TestTheShellConsoleRepeatsNoCommand(t *testing.T) {
	screen := &fakeScreen{text: "device:/ $ "}
	host := newShellHost(screen)
	for range 2 {
		typePrompt(screen, host, "device:/ $ ", "ls")
		host.keys(0, ui.KeyEnter)
		screen.text = "device:/ $ "
	}
	typePrompt(screen, host, "device:/ $ ", "  ")
	host.keys(0, ui.KeyEnter)
	if len(host.history.entries) != 1 {
		t.Fatalf("history = %q, want one entry for the same command and none for a blank line", host.history.entries)
	}
}

func TestLastGridLineJoinsTheRowsALongLineWrappedOver(t *testing.T) {
	// The terminal joins a soft wrap, so a command two rows long is one line,
	// and the empty rows a prompt left below are not the line.
	cases := []struct{ text, want string }{
		{"a\r\nb", "b"},
		{"a\n\n", "a"},
		// The terminal joins a soft wrap itself, so a command two rows long has
		// no newline in it here; this one is what a program printed after it.
		{"device:/ $ ls -l\nline 2", "line 2"},
		{"", ""},
		{"\n\n", ""},
	}
	for _, tc := range cases {
		if got := lastGridLine(tc.text); got != tc.want {
			t.Fatalf("lastGridLine(%q) = %q, want %q", tc.text, got, tc.want)
		}
	}
}

// The console is dropped when the user leaves the terminal tab, so the history
// cannot live on it: coming back must still find the commands.
func TestTheShellHistoryOutlivesTheConsole(t *testing.T) {
	vm := newTestViewModel(t)
	profile := vm.Manager.Profiles()[0]

	first := vm.shellHistoryFor(profile.ID)
	first.remember("adb shell ls")
	second := vm.shellHistoryFor(profile.ID)
	if len(second.entries) != 1 || second.entries[0] != "adb shell ls" {
		t.Fatalf("history = %q, want the command to survive the console", second.entries)
	}
	if other := vm.shellHistoryFor(uuid.New()); len(other.entries) != 0 {
		t.Fatalf("another device shares the history: %q", other.entries)
	}
}
