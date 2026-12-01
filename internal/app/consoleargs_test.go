package app

import (
	"slices"
	"strings"
	"testing"
)

func TestSplitConsoleArgsSplitsUnquotedWords(t *testing.T) {
	got, err := splitConsoleArgs("pull /sdcard/a.mp4 .")
	if err != nil {
		t.Fatalf("splitConsoleArgs() error: %v", err)
	}
	if want := []string{"pull", "/sdcard/a.mp4", "."}; !slices.Equal(got, want) {
		t.Fatalf("args = %q, want %q", got, want)
	}
}

func TestSplitConsoleArgsKeepsSpacesInsideQuotes(t *testing.T) {
	got, err := splitConsoleArgs(`pull "/sdcard/My Files/a.mp4" .`)
	if err != nil {
		t.Fatalf("splitConsoleArgs() error: %v", err)
	}
	if want := []string{"pull", "/sdcard/My Files/a.mp4", "."}; !slices.Equal(got, want) {
		t.Fatalf("args = %q, want %q", got, want)
	}
	// Quoted text inside a word, and an empty argument.
	got, err = splitConsoleArgs(`install -r 'C:\Users\me\my app.apk' ""`)
	if err != nil {
		t.Fatalf("splitConsoleArgs() error: %v", err)
	}
	if want := []string{"install", "-r", `C:\Users\me\my app.apk`, ""}; !slices.Equal(got, want) {
		t.Fatalf("args = %q, want %q", got, want)
	}
}

func TestSplitConsoleArgsKeepsBackslashesInAPath(t *testing.T) {
	// A Windows path must survive: the console is not a shell, and a backslash
	// outside a row's end is a character.
	got, err := splitConsoleArgs(`push C:\tmp\a.apk /sdcard/`)
	if err != nil {
		t.Fatalf("splitConsoleArgs() error: %v", err)
	}
	if want := []string{"push", `C:\tmp\a.apk`, "/sdcard/"}; !slices.Equal(got, want) {
		t.Fatalf("args = %q, want %q", got, want)
	}
}

func TestSplitConsoleArgsReportsAnUnclosedQuote(t *testing.T) {
	for _, line := range []string{`pull '/sdcard/a.mp4 .`, `pull "/sdcard/a.mp4 .`} {
		if _, err := splitConsoleArgs(line); err == nil || !strings.Contains(err.Error(), "引号没有闭合") {
			t.Fatalf("splitConsoleArgs(%q) error = %v, want an unclosed-quote error", line, err)
		}
	}
}

func TestConsoleCommandSendsTheRestOfAShellLineVerbatim(t *testing.T) {
	// shell is the one subcommand the device parses again: its quotes, globs and
	// redirections must reach it as written.
	got, err := consoleCommand(`shell curl --header 'DNT: 1' https://example.com/a?b=1&c=2`)
	if err != nil {
		t.Fatalf("consoleCommand() error: %v", err)
	}
	want := []string{"shell", `curl --header 'DNT: 1' https://example.com/a?b=1&c=2`}
	if !slices.Equal(got, want) {
		t.Fatalf("args = %q, want %q", got, want)
	}
	if got, err := consoleCommand("shell"); err != nil || !slices.Equal(got, []string{"shell"}) {
		t.Fatalf("consoleCommand(shell) = %q, %v", got, err)
	}
}

func TestConsoleCommandSplitsArgsForTheOtherSubcommands(t *testing.T) {
	got, err := consoleCommand(`pull "/sdcard/My Files/a.mp4" .`)
	if err != nil {
		t.Fatalf("consoleCommand() error: %v", err)
	}
	if want := []string{"pull", "/sdcard/My Files/a.mp4", "."}; !slices.Equal(got, want) {
		t.Fatalf("args = %q, want %q", got, want)
	}
	// A word that merely starts with shell is not the subcommand.
	got, err = consoleCommand("shellbox ls")
	if err != nil {
		t.Fatalf("consoleCommand() error: %v", err)
	}
	if want := []string{"shellbox", "ls"}; !slices.Equal(got, want) {
		t.Fatalf("args = %q, want %q", got, want)
	}
}

func TestConsoleCommandIsEmptyForABlankLine(t *testing.T) {
	got, err := consoleCommand("   ")
	if err != nil || len(got) != 0 {
		t.Fatalf("consoleCommand(blank) = %q, %v", got, err)
	}
}
