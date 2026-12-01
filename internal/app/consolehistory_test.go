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

func TestADBConsoleJoinsABackslashContinuedCommand(t *testing.T) {
	var ran []string
	console := newLineConsole("", func(line string) { ran = append(ran, line) })
	drainLines(t, console)

	typed(console, `shell curl https://example.com/api \`)
	typed(console, "\r")
	if len(ran) != 0 {
		t.Fatalf("a continued line ran: %v", ran)
	}
	if out := drainLines(t, console); !strings.Contains(out, "> ") {
		t.Fatalf("out = %q, want the continuation prompt", out)
	}
	typed(console, `--header 'DNT: 1'`+"\r")
	want := `shell curl https://example.com/api --header 'DNT: 1'`
	if len(ran) != 1 || ran[0] != want {
		t.Fatalf("ran = %v, want one joined command %q", ran, want)
	}
	if len(console.history) != 1 || console.history[0] != want {
		t.Fatalf("history = %v, want one entry for the joined command", console.history)
	}
}

func TestADBConsoleTreatsCRLFAsOneEnter(t *testing.T) {
	var ran []string
	console := newLineConsole("", func(line string) { ran = append(ran, line) })
	drainLines(t, console)

	typed(console, "shell ls\r\n")
	if len(ran) != 1 || ran[0] != "shell ls" {
		t.Fatalf("ran = %v, want one command: CRLF is one Enter, not two", ran)
	}
}

func TestADBConsoleRunsAPastedMultiLineCommandOnce(t *testing.T) {
	var ran []string
	console := newLineConsole("", func(line string) { ran = append(ran, line) })
	drainLines(t, console)

	// One paste, Windows line endings, every row continued with a backslash.
	typed(console, "shell curl https://example.com \\\r\n"+
		`--header 'DNT: 1' \`+"\r\n"+
		`--data-raw '{"a":"b"}'`+"\r\n")
	want := `shell curl https://example.com --header 'DNT: 1' --data-raw '{"a":"b"}'`
	if len(ran) != 1 || ran[0] != want {
		t.Fatalf("ran = %v, want the whole paste as one command %q", ran, want)
	}
}

func TestADBConsoleStillRunsEachLineWithoutAContinuation(t *testing.T) {
	var ran []string
	console := newLineConsole("", func(line string) { ran = append(ran, line) })
	drainLines(t, console)

	typed(console, "shell ls\r\nshell pwd\r\n")
	if len(ran) != 2 || ran[0] != "shell ls" || ran[1] != "shell pwd" {
		t.Fatalf("ran = %v, want one command per line without a continuation", ran)
	}
}

func TestADBConsoleRunsALineEndingInALiteralBackslash(t *testing.T) {
	var ran []string
	console := newLineConsole("", func(line string) { ran = append(ran, line) })
	drainLines(t, console)

	// `\\` is one literal backslash: the line is complete, not continued.
	typed(console, `shell echo a\\`+"\r")
	if len(ran) != 1 || ran[0] != `shell echo a\\` {
		t.Fatalf("ran = %v, want the line run as written", ran)
	}
}

func TestADBConsoleRunsALineWithATrailingSpace(t *testing.T) {
	var ran []string
	console := newLineConsole("", func(line string) { ran = append(ran, line) })
	drainLines(t, console)

	// A space after the backslash means the backslash escapes nothing here: the
	// console must not wait for another row.
	typed(console, "shell ls \\ \r")
	if len(ran) != 1 {
		t.Fatalf("ran = %v, want the line run: only a trailing backslash continues", ran)
	}
}

func TestADBConsoleRecallsAContinuedCommandAsOneLine(t *testing.T) {
	console := newLineConsole("", nil)
	console.cols = func() int { return 80 }
	drainLines(t, console)

	typed(console, `shell curl https://example.com \`+"\r")
	typed(console, `--header 'DNT: 1'`+"\r")
	drainLines(t, console)
	typed(console, "\x1b[A")

	want := `shell curl https://example.com --header 'DNT: 1'`
	if got := console.Line(); got != want {
		t.Fatalf("Up = %q, want the joined command", got)
	}
}

func TestADBConsoleErasesTheContinuedRowsWhenRecalling(t *testing.T) {
	console := newLineConsole("", nil)
	console.cols = func() int { return 80 }
	drainLines(t, console)
	typed(console, "shell ls\r") // the history entry
	typed(console, `shell curl https://example.com \`+"\r")
	typed(console, `--header 'DNT: 1' \`+"\r")
	drainLines(t, console)

	typed(console, "\x1b[A")
	out := drainLines(t, console)
	// Two block rows plus the row the prompt sits on: all three are cleared,
	// then the entry is drawn on one.
	if got := strings.Count(out, "\x1b[K"); got != 3 {
		t.Fatalf("cleared %d rows, want 3 (two continued rows and the prompt): %q", got, out)
	}
	if !strings.Contains(out, "\r$ shell ls") {
		t.Fatalf("out = %q, want the history entry redrawn", out)
	}
	if strings.Contains(out, "$ shell curl") {
		t.Fatalf("out = %q, want the continued block gone", out)
	}
}

func TestADBConsoleKeepsTheContinuedTextAsTheDraft(t *testing.T) {
	console := newLineConsole("", nil)
	drainLines(t, console)
	typed(console, "shell ls\r")
	typed(console, `shell curl \`+"\r")
	typed(console, "half")
	drainLines(t, console)

	typed(console, "\x1b[A")
	if got := console.Line(); got != "shell ls" {
		t.Fatalf("Up = %q, want the previous command", got)
	}
	typed(console, "\x1b[B")
	if got := console.Line(); got != "shell curl half" {
		t.Fatalf("Down = %q, want the continued text back, as one line", got)
	}
}

func TestADBConsoleCancelDropsTheContinuedRows(t *testing.T) {
	var ran []string
	console := newLineConsole("", func(line string) { ran = append(ran, line) })
	drainLines(t, console)

	typed(console, `shell curl \`+"\r")
	typed(console, "\x03") // Ctrl-C
	if out := drainLines(t, console); !strings.Contains(out, "^C") {
		t.Fatalf("out = %q, want the cancel echoed", out)
	}
	typed(console, "shell ls\r")
	if len(ran) != 1 || ran[0] != "shell ls" {
		t.Fatalf("ran = %v, want the abandoned rows not joined into the next command", ran)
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
