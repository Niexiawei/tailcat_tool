package app

import (
	"strings"
	"testing"

	"github.com/Niexiawei/tailcat-tool/internal/core"
)

// typed writes one key sequence, the way the terminal hands it to the console.
func typed(s *lineConsole, keys string) { s.Write([]byte(keys)) }

// drainLines takes everything the console has queued, without blocking: the
// console's Read waits for output it does not have.
func drainLines(t *testing.T, s *lineConsole) string {
	t.Helper()
	var b strings.Builder
	buf := make([]byte, 4096)
	for {
		s.mu.Lock()
		queued := len(s.queue)
		s.mu.Unlock()
		if queued == 0 {
			return b.String()
		}
		n, err := s.Read(buf)
		if err != nil {
			t.Fatalf("Read() error: %v", err)
		}
		b.Write(buf[:n])
	}
}

func TestADBConsoleRecallsHistoryWithTheArrowKeys(t *testing.T) {
	var ran []string
	console := newLineConsole("", func(line string) { ran = append(ran, line) })
	drainLines(t, console)

	typed(console, "shell ls /sdcard\r")
	typed(console, "\x1b[A")
	if got := console.Line(); got != "shell ls /sdcard" {
		t.Fatalf("the line after Up = %q, want the command that ran", got)
	}
	typed(console, "\r")
	if len(ran) != 2 || ran[1] != "shell ls /sdcard" {
		t.Fatalf("ran = %v, want the recalled command to run again", ran)
	}
}

func TestADBConsoleHistoryReturnsToTheLineBeingTyped(t *testing.T) {
	console := newLineConsole("", nil)
	drainLines(t, console)

	typed(console, "first\r")
	typed(console, "second\r")
	typed(console, "half") // typed but not entered
	typed(console, "\x1b[A")
	if got := console.Line(); got != "second" {
		t.Fatalf("Up = %q, want the previous command", got)
	}
	typed(console, "\x1b[A")
	if got := console.Line(); got != "first" {
		t.Fatalf("Up again = %q, want the one before it", got)
	}
	// Past the oldest entry nothing happens: the first command must not be
	// pushed away by holding the key.
	typed(console, "\x1b[A")
	if got := console.Line(); got != "first" {
		t.Fatalf("Up past the oldest = %q, want it kept", got)
	}
	typed(console, "\x1b[B")
	typed(console, "\x1b[B")
	if got := console.Line(); got != "half" {
		t.Fatalf("Down past the newest = %q, want the line being typed back", got)
	}
}

func TestADBConsoleRepaintsTheRecalledLine(t *testing.T) {
	console := newLineConsole("", nil)
	console.cols = func() int { return 20 }
	drainLines(t, console)
	typed(console, "pull /sdcard/DCIM/Camera/a.mp4 .\r")
	drainLines(t, console)

	typed(console, "\x1b[A")
	out := drainLines(t, console)
	// Two rows of the old line: the repaint clears both, then redraws the
	// prompt on the first, or the shorter text leaves the longer one's tail.
	if want := "\x1b[1A"; !strings.Contains(out, want) {
		t.Fatalf("out = %q, want it to move up over the wrapped line", out)
	}
	if !strings.Contains(out, "\r$ pull /sdcard/DCIM/Camera/a.mp4 .") {
		t.Fatalf("out = %q, want the prompt redrawn with the command", out)
	}
	// Nothing else was entered, so the history did not grow from the walk.
	if len(console.history) != 1 {
		t.Fatalf("history = %v, want the one command", console.history)
	}
}

func TestADBConsoleDoesNotRepeatACommandInHistory(t *testing.T) {
	console := newLineConsole("", nil)
	typed(console, "ls\r")
	typed(console, "ls\r")
	if len(console.history) != 1 {
		t.Fatalf("history = %v, want one entry for the same command twice", console.history)
	}
	typed(console, "\r") // an empty line is not history either
	if len(console.history) != 1 {
		t.Fatalf("history = %v, want an empty line ignored", console.history)
	}
}

func TestTheADBConsoleHintNamesTheHistory(t *testing.T) {
	vm := newTestViewModel(t)
	vm.ConsoleTab = ConsoleADB
	session := core.Session{State: core.StateOnline, Serial: "emulator-5554"}
	if got := vm.consoleHint(session); !strings.Contains(got, "↑/↓ 翻历史命令") {
		t.Fatalf("hint = %q, want it to say the arrow keys walk the history", got)
	}
}
