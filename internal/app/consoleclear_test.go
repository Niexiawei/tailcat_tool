package app

import (
	"fmt"
	"strings"
	"testing"
)

// A command that wrapped takes several rows. Recalling a short one over it must
// erase all of them: replacing only the row the old line ended on left the
// rest of it on screen.
func TestADBConsoleRepaintsTheWholeWrappedLine(t *testing.T) {
	console := newLineConsole("", nil)
	console.cols = func() int { return 20 }
	drainLines(t, console)

	long := "shell cat /sdcard/DCIM/Camera/a-very-long-file-name-that-wraps.txt"
	typed(console, long+"\r")
	typed(console, "shell ls\r")
	drainLines(t, console)

	// Up to the short command, up to the long one that wraps, and back down: the
	// repaint of the last step clears every row the long one took.
	typed(console, "\x1b[A")
	typed(console, "\x1b[A")
	drainLines(t, console)
	typed(console, "\x1b[B")
	out := drainLines(t, console)

	rows := (len(linePrompt) + len(long) + 20 - 1) / 20
	if rows < 3 {
		t.Fatalf("the test command takes %d rows, too few to wrap", rows)
	}
	if got := strings.Count(out, "\x1b[K"); got != rows {
		t.Fatalf("cleared %d rows, want %d: %q", got, rows, out)
	}
	if !strings.Contains(out, fmt.Sprintf("\x1b[%dA", rows-1)) {
		t.Fatalf("no move up over the %d rows of the wrapped line: %q", rows, out)
	}
	// The short entry is drawn again from the first of those rows.
	if !strings.Contains(out, "\r$ shell ls") {
		t.Fatalf("out = %q, want the short command redrawn", out)
	}
}

func TestADBConsoleClearsItsScreen(t *testing.T) {
	vm := newTestViewModel(t)
	profile := vm.Manager.Profiles()[0]
	console := newLineConsole("", nil)
	drainLines(t, console)

	// clear is a shell command, and this console has no shell, so it wipes the
	// screen itself instead of asking adb for a program the device may not have.
	vm.runADBLine(profile, vm.Manager.Session(profile.ID), console, "clear")
	out := drainLines(t, console)
	if !strings.Contains(out, "\x1b[2J") || !strings.Contains(out, "\x1b[H") {
		t.Fatalf("out = %q, want the screen wiped and the cursor homed", out)
	}
	if !strings.Contains(out, linePrompt) {
		t.Fatalf("out = %q, want the prompt back", out)
	}

	// An adb subcommand that happens to be called clear is still adb's.
	vm.runADBLine(profile, vm.Manager.Session(profile.ID), console, "shell clear")
	if got := drainLines(t, console); !strings.Contains(got, IdleConsoleText) {
		t.Fatalf("out = %q, want the adb command to run", got)
	}
}
