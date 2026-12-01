package app

import (
	"fmt"
	"strings"
)

// splitConsoleArgs cuts a console line into the argv adb gets. It is not a
// shell: only quotes group words, and a backslash is a character of the
// argument, so a Windows path typed into `push` survives. An unclosed quote is
// reported instead of guessed at.
func splitConsoleArgs(line string) ([]string, error) {
	var (
		args    []string
		word    strings.Builder
		started bool
		quote   rune
	)
	for _, r := range line {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
				continue
			}
			word.WriteRune(r)
		case r == '\'' || r == '"':
			quote = r
			started = true
		case r == ' ' || r == '\t':
			if started {
				args = append(args, word.String())
				word.Reset()
				started = false
			}
		default:
			word.WriteRune(r)
			started = true
		}
	}
	if quote != 0 {
		return nil, fmt.Errorf("引号没有闭合：%c", quote)
	}
	if started {
		args = append(args, word.String())
	}
	return args, nil
}

// consoleCommand is one console line as adb's argv. `shell` is the one
// subcommand the device parses a second time, so everything after it goes as a
// single argument — quotes, globs and redirections reach the device's own shell
// as written. Every other subcommand is argv to adb itself.
func consoleCommand(line string) ([]string, error) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return nil, nil
	}
	if rest, ok := cutShellPrefix(trimmed); ok {
		if rest == "" {
			return []string{"shell"}, nil
		}
		return []string{"shell", rest}, nil
	}
	return splitConsoleArgs(trimmed)
}

// cutShellPrefix returns what follows a leading `shell` word, saying whether
// there was one: `shellbox` is not `shell`.
func cutShellPrefix(line string) (string, bool) {
	rest, ok := strings.CutPrefix(line, "shell")
	if !ok {
		return "", false
	}
	if rest == "" {
		return "", true
	}
	if rest[0] != ' ' && rest[0] != '\t' {
		return "", false
	}
	return strings.TrimLeft(rest, " \t"), true
}
