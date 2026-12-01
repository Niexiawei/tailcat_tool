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

func TestLineRowsCountsCellsNotCharacters(t *testing.T) {
	cases := []struct {
		name  string
		text  string
		width int
		want  int
	}{
		// "$ " is two cells; a Chinese path is two cells a character.
		{"chinese fills the pane", "中文中文中文中文中文", 20, 2},
		{"chinese overflows", "中文中文中文中文中文中", 20, 2},
		{"chinese in three rows", "中文中文中文中文中文中文中文中文中文中文中", 20, 3},
		{"ascii", strings.Repeat("a", 38), 20, 2},
		// A combining accent is part of the character before it, one cell.
		{"combining mark", "e\u0301e\u0301", 20, 1},
		{"exactly one row", strings.Repeat("a", 18), 20, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := lineRows(tc.text, tc.width); got != tc.want {
				t.Fatalf("lineRows(%q, %d) = %d, want %d", tc.text, tc.width, got, tc.want)
			}
		})
	}
	for _, r := range "中文、。라😀Ａ" {
		if got := displayCells(string(r)); got != 2 {
			t.Fatalf("displayCells(%q) = %d, want 2", r, got)
		}
	}
	if got := displayCells("abc-./ \u0301"); got != 7 {
		t.Fatalf("displayCells of ASCII with a combining mark = %d, want 7", got)
	}
}

func TestADBConsoleRepaintsAWrappedContinuedRow(t *testing.T) {
	console := newLineConsole("", nil)
	console.cols = func() int { return 20 }
	drainLines(t, console)
	typed(console, "shell ls\r") // the history entry

	// A continued row that wrapped takes several rows of the screen. Recalling
	// over it must clear all of them, exactly as a wrapped command does.
	row := `shell cat /sdcard/DCIM/Camera/a-very-long-file-name-that-wraps.txt \`
	rows := lineRows(row, 20)
	if rows < 3 {
		t.Fatalf("the row takes %d rows, too few to wrap", rows)
	}
	typed(console, row+"\r")
	drainLines(t, console)

	typed(console, "\x1b[A")
	out := drainLines(t, console)
	if got := strings.Count(out, "\x1b[K"); got != rows+1 {
		t.Fatalf("cleared %d rows, want %d (the wrapped row and its prompt): %q", got, rows+1, out)
	}
}

// The bug the Chinese names caused: recalling over a command that wrapped
// because of them left its rows behind.
func TestADBConsoleRepaintsAWrappedChineseLine(t *testing.T) {
	console := newLineConsole("", nil)
	console.cols = func() int { return 20 }
	drainLines(t, console)

	long := "shell cat /sdcard/下载/图片/二零二五年十一月三十日截图.png"
	typed(console, long+"\r")
	typed(console, "shell ls\r")
	drainLines(t, console)
	typed(console, "\x1b[A")
	typed(console, "\x1b[A")
	drainLines(t, console)
	typed(console, "\x1b[B")
	out := drainLines(t, console)

	rows := lineRows(long, 20)
	if rows < 3 {
		t.Fatalf("the test command takes %d rows, too few to wrap", rows)
	}
	if got := strings.Count(out, "\x1b[K"); got != rows {
		t.Fatalf("cleared %d rows, want %d: %q", got, rows, out)
	}
}
