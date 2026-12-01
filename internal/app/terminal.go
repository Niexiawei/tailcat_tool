package app

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/Niexiawei/tailcat-tool/internal/core"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/google/uuid"
	"github.com/oneo-me/onevra/source/components"
)

// newTerminal makes an embedded console. It is a variable so tests never load
// the native terminal library.
var newTerminal = terminal.New

// consoleTheme is the console's colors: always a dark terminal, whatever the
// window's appearance, so a device shell reads the way a terminal does.
func consoleTheme() *terminal.Theme {
	theme := terminal.DarkTheme()
	theme.Background = ui.Hex("#000000")
	theme.Foreground = ui.Hex("#f2f2f2")
	return theme
}

// IdleConsoleText is what an idle console says; tests assert it.
const IdleConsoleText = "设备未连接"

// Console modes for the 终端 tab.
const (
	// ConsoleShell is an interactive `adb shell` on the device.
	ConsoleShell = iota
	// ConsoleADB runs adb commands for the device line by line, so
	// subcommands the app has no button for stay reachable.
	ConsoleADB
)

// consoleHost is the embedded console of one device in one transport state.
type consoleHost struct {
	term *terminal.Terminal
	// lines is the line console, when the terminal talks to a lineConsole
	// instead of a real program.
	lines *lineConsole
}

// consoleKey says what the console would be attached to; a change of key means
// the old console must go.
func consoleKey(session core.Session, mode int) string {
	if session.State != core.StateOnline || session.Serial == "" {
		return "idle"
	}
	if mode == ConsoleADB {
		return "adb:" + session.Serial + ":cmd"
	}
	return "adb:" + session.Serial + ":shell"
}

// consoleID names one device's console in one mode. Both modes are kept at once,
// so switching between them keeps a half-typed line and the scrollback.
func consoleID(device uuid.UUID, session core.Session, mode int) string {
	return device.String() + "|" + consoleKey(session, mode)
}

// consoleView renders the embedded terminal of a device: an adb shell, an adb
// command console, or a console that explains why it cannot run anything.
func (vm *ViewModel) consoleView(c *ui.Context, profile core.Profile, session core.Session) {
	device := profile.ID
	// A page shows one device: another device's consoles are dropped here, so a
	// device navigated away from does not leave an adb shell behind.
	vm.keepConsolesOf(device)
	theme := c.Theme()
	ui.Column(c).Fill().Gap(6).Children(func() {
		vm.consoleHeader(c, session)
		host, err := vm.console(profile, session)
		if err != nil {
			components.Text(c, "终端不可用："+err.Error()).FontSize(11)
			return
		}
		// The console is its own black pane, so it gets a frame and rounded
		// corners instead of bleeding into the page: the 1 DIP padding keeps
		// the terminal's paint off the border.
		ui.Column(c).FillWidth().Grow(1).MinHeight(300).Padding(1).
			Radius(theme.Radius).Border(1, theme.Border).Clip().Children(func() {
			view := terminal.View(c, host.term).Fill().Radius(theme.Radius).AutoFocus()
			// Leaving the page closes its consoles, but a tab switch keeps
			// both: the other side's half-typed line must survive.
			view.OnUnmount(func() { vm.unmountedConsole(device, vm.ConsoleTab) })
		})
	})
}

// consoleHeader says what the console runs.
func (vm *ViewModel) consoleHeader(c *ui.Context, session core.Session) {
	theme := c.Theme()
	components.Text(c, vm.consoleHint(session)).FontSize(11).TextColor(theme.TextMuted)
}

// console returns the device's console for the current tab, building one when
// there is none for this transport state. It draws nothing, so a test can watch
// the lifecycle without a terminal library.
func (vm *ViewModel) console(profile core.Profile, session core.Session) (*consoleHost, error) {
	if vm.consoles == nil {
		vm.consoles = map[string]*consoleHost{}
	}
	key := consoleID(profile.ID, session, vm.ConsoleTab)
	host := vm.consoles[key]
	if host != nil && host.exited() {
		// The program ended (the device went away, or adb exited): a console
		// showing "[Process exited]" cannot take input, so start a new one.
		vm.dropConsoleKey(key)
		host = nil
	}
	if host != nil {
		return host, nil
	}
	created, err := vm.newConsole(profile, session)
	if err != nil {
		return nil, err
	}
	vm.consoles[key] = created
	return created, nil
}

// exited reports whether the console's program has ended.
func (h *consoleHost) exited() bool {
	if h.term == nil {
		return true
	}
	select {
	case <-h.term.Done():
		return true
	default:
		return false
	}
}

// consoleHint says what the console is attached to.
func (vm *ViewModel) consoleHint(session core.Session) string {
	if session.State == core.StateOnline && session.Serial != "" {
		if vm.ConsoleTab == ConsoleADB {
			return "已连接 " + session.Serial + " · 输入 adb 子命令，如 pull /sdcard/a.mp4 .（不用写 adb 与 -s）· 行尾的 \\ 表示下一行接着写 · ↑/↓ 翻历史命令 · clear 清屏"
		}
		return "已连接 " + session.Serial + " · 命令直接在该设备的 shell 中执行 · 比面板宽的命令会被设备端左右滚动"
	}
	return "设备未连接 · 可在此查看提示，输入的命令不会执行"
}

// newConsole builds the console for one transport state and mode.
func (vm *ViewModel) newConsole(profile core.Profile, session core.Session) (*consoleHost, error) {
	// The demo never runs real commands, so it gets the idle console too.
	connected := consoleKey(session, vm.ConsoleTab) != "idle" && !vm.Demo
	if connected && vm.ConsoleTab == ConsoleShell {
		if adbPath := vm.Manager.Tools().FindToolPath(core.ToolADB, vm.Locate); adbPath != "" {
			// The shell runs as adb runs it, with its own line editor: the
			// history, the completion and the cursor keys are the editor's, and
			// a command wider than the pane is scrolled by it, not wrapped.
			// Faking either of those in the app was worse in practice than the
			// editor itself (docs/ui-and-console.md §5.6).
			term, err := newTerminal(terminal.Options{
				Command: []string{adbPath, "-s", session.Serial, "shell"},
				Theme:   consoleTheme(),
			})
			if err == nil {
				return &consoleHost{term: term}, nil
			}
		}
	}
	if vm.ConsoleTab == ConsoleADB {
		lines := newLineConsole("adb 命令 · 例如 shell ls /sdcard、pull /sdcard/a.mp4 . · 设备上的命令以 shell 开头", nil)
		// The command runs off the input path: a pull takes seconds, and
		// the console must keep echoing while it does.
		lines.onLine = func(line string) { go vm.runADBLine(profile, session, lines, line) }
		term, err := newTerminal(terminal.Options{Conn: lines, Theme: consoleTheme()})
		if err != nil {
			return nil, err
		}
		// The console owns the line here, so it also owns the repaint: a
		// recalled command must erase the line it replaces, whole width.
		lines.cols = func() int {
			cols, _ := term.Size()
			return cols
		}
		return &consoleHost{term: term, lines: lines}, nil
	}
	// No connection, or no adb to drive it: an idle console.
	lines := newLineConsole(IdleConsoleText, nil)
	lines.onLine = vm.idleLineHandler(lines)
	term, err := newTerminal(terminal.Options{Conn: lines, Theme: consoleTheme()})
	if err != nil {
		return nil, err
	}
	return &consoleHost{term: term, lines: lines}, nil
}

// idleLineHandler refuses every command of an unconnected device: the line is
// not sent anywhere, the console says why, and the user gets a toast.
func (vm *ViewModel) idleLineHandler(lines *lineConsole) func(string) {
	return func(string) {
		lines.push("\r\n" + IdleConsoleText + "\r\n")
		lines.prompt()
		vm.FailText(IdleConsoleText)
	}
}

// runADBLine runs one adb command for the console and prints its output.
func (vm *ViewModel) runADBLine(profile core.Profile, session core.Session, lines *lineConsole, line string) {
	// clear is a shell command, and this console has no shell: the user means
	// "wipe the screen", which is the one thing it cannot ask adb for.
	if cmd := strings.TrimSpace(line); cmd == "clear" || cmd == "cls" {
		lines.clearScreen()
		return
	}
	args, err := consoleCommand(line)
	if err != nil {
		lines.push("\r\n" + err.Error() + "\r\n")
		lines.prompt()
		return
	}
	if len(args) == 0 {
		lines.prompt()
		return
	}
	if session.State != core.StateOnline || session.Serial == "" {
		lines.push("\r\n" + IdleConsoleText + "\r\n")
		vm.FailText(IdleConsoleText)
		return
	}
	output, err := vm.Manager.RunADB(context.Background(), profile.ID, args, 2*time.Minute)
	if err != nil {
		lines.push("\r\n" + err.Error() + "\r\n")
		if !core.IsADBSubcommand(args[0]) {
			lines.push(shellHint + "\r\n")
		}
		lines.prompt()
		vm.Fail(err)
		return
	}
	if output != "" {
		lines.push("\r\n" + strings.ReplaceAll(strings.TrimRight(output, "\n"), "\n", "\r\n") + "\r\n")
	}
	lines.prompt()
}

// closeConsole stops a console's program. It is a variable so a test can watch
// that it does not run in the frame that leaves the tab.
var closeConsole = func(host *consoleHost) {
	if host.term != nil {
		_ = host.term.Close()
	}
	if host.lines != nil {
		_ = host.lines.Close()
	}
}

// unmountedConsole closes a device's consoles when the view that drew them is
// gone, but not when the user only switched the console tab: that unmounts a view
// too, and both sides are meant to keep what was typed in them.
func (vm *ViewModel) unmountedConsole(device uuid.UUID, mode int) {
	if vm.ConsoleTab != mode {
		return
	}
	vm.dropConsoles(device)
}

// dropConsoleKey closes and forgets one console, off the render thread: closing
// a terminal stops the adb shell behind it, and on Windows that is a `taskkill`
// that took the better part of a second in the frame that left the page.
func (vm *ViewModel) dropConsoleKey(key string) {
	host, ok := vm.consoles[key]
	if !ok {
		return
	}
	delete(vm.consoles, key)
	go closeConsole(host)
}

// dropConsoles closes and forgets every console of a device: both modes of it.
func (vm *ViewModel) dropConsoles(device uuid.UUID) {
	for key := range vm.consoles {
		if consoleKeyOf(key) == device {
			vm.dropConsoleKey(key)
		}
	}
}

// keepConsolesOf drops every console another device owns: the page shows one
// device, and only its consoles are ones a user can come back to.
func (vm *ViewModel) keepConsolesOf(device uuid.UUID) {
	for key := range vm.consoles {
		if consoleKeyOf(key) != device {
			vm.dropConsoleKey(key)
		}
	}
}

// consoleKeyOf reads the device out of a consoleID. The two are written together
// in consoleID, so this pairs with it.
func consoleKeyOf(key string) uuid.UUID {
	id, _, _ := strings.Cut(key, "|")
	device, err := uuid.Parse(id)
	if err != nil {
		return uuid.Nil
	}
	return device
}

// CloseConsoles stops every embedded console and waits for it. The app calls it
// on the way out: exiting first would leave the adb shells behind.
func (vm *ViewModel) CloseConsoles() {
	for id := range vm.consoles {
		host := vm.consoles[id]
		delete(vm.consoles, id)
		if host != nil {
			closeConsole(host)
		}
	}
}

// lineConsole is an in-memory console: it prints a banner, echoes what is
// typed, and hands each entered line to onLine.
type lineConsole struct {
	mu     sync.Mutex
	cond   *sync.Cond
	queue  []byte
	line   []byte
	banner string
	onLine func(string)
	closed bool
	// esc and csi track a key's escape sequence so it is not echoed as text;
	// intro is the byte that opened it ('[' or 'O') and seq its parameters,
	// which together tell the arrows apart.
	esc, csi bool
	intro    byte
	seq      []byte
	// history is what was entered, oldest first, and cursor is the entry the
	// line shows: len(history) is the line being typed, kept in draft while the
	// arrows walk away from it.
	history []string
	cursor  int
	draft   string
	// pending holds the rows already entered that continue on the next one: each
	// still ends in the backslash that continued it, so a repaint draws them as
	// they were typed. The line being typed follows them.
	pending []string
	// lastCR remembers a carriage return so the line feed after it is the same
	// Enter: a pasted Windows line ending must not run an empty command.
	lastCR bool
	// cols reports the terminal's width, so a recalled line of two rows is
	// erased whole. Nil means the 80 columns a terminal starts at.
	cols func() int
}

// linePrompt is what the console prints before the line, in one place so a
// repaint reproduces it.
const linePrompt = "$ "

// shellHint follows a command adb did not recognise: the user almost always
// meant to run it on the device.
const shellHint = "提示：设备上的命令要写在 shell 后面，例如 shell curl https://example.com"

// continuationPrompt stands in for linePrompt while a command continues on the
// next row: the user ended the row with a backslash.
const continuationPrompt = "> "

// continuesLine reports whether a row continues on the next one, and returns it
// without the backslash that says so. Only an odd run of trailing backslashes
// continues: `\\` is one literal backslash, as in a shell.
func continuesLine(row string) (string, bool) {
	n := 0
	for i := len(row) - 1; i >= 0 && row[i] == '\\'; i-- {
		n++
	}
	if n%2 == 0 {
		return row, false
	}
	return row[:len(row)-1], true
}

// newLineConsole starts a console with its banner and prompt on screen.
func newLineConsole(banner string, onLine func(string)) *lineConsole {
	s := &lineConsole{banner: banner, onLine: onLine}
	s.cond = sync.NewCond(&s.mu)
	if banner != "" {
		s.push(banner + "\r\n")
	}
	s.prompt()
	return s
}

func (s *lineConsole) push(text string) {
	s.mu.Lock()
	s.queue = append(s.queue, text...)
	s.cond.Signal()
	s.mu.Unlock()
}

// prompt prints the input prompt: `> ` while a command continues on the next
// row, `$ ` otherwise.
func (s *lineConsole) prompt() {
	s.mu.Lock()
	p := linePrompt
	if len(s.pending) > 0 {
		p = continuationPrompt
	}
	s.mu.Unlock()
	s.push("\r\n" + p)
}

// composedLocked is the command the console holds: the finished rows with the
// backslash that continued each removed, then the row being typed. That is
// what a shell makes of `\` + a newline, and what the history keeps.
func (s *lineConsole) composedLocked() string {
	var b strings.Builder
	for _, row := range s.pending {
		trimmed, _ := continuesLine(row)
		b.WriteString(trimmed)
	}
	b.WriteString(string(s.line))
	return b.String()
}

// clearScreen wipes the screen and its scrollback, and puts the prompt back at
// the top.
func (s *lineConsole) clearScreen() { s.push("\x1b[3J\x1b[2J\x1b[H" + linePrompt) }

// Read hands the queued output to the terminal.
func (s *lineConsole) Read(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for len(s.queue) == 0 && !s.closed {
		s.cond.Wait()
	}
	if len(s.queue) == 0 {
		return 0, io.EOF
	}
	n := copy(p, s.queue)
	s.queue = s.queue[n:]
	return n, nil
}

// Write echoes the keystrokes and hands a completed line to onLine.
func (s *lineConsole) Write(p []byte) (int, error) {
	for _, b := range p {
		// Escape sequences (arrows, function keys) are not text.
		if s.csi {
			if b >= 0x40 && b <= 0x7e {
				s.csi = false
				// Up and Down are the history, as they are in a shell: this
				// console runs one adb command per line, so nothing else could
				// give them back.
				switch string([]byte{s.intro}) + string(s.seq) + string(b) {
				case "[A", "OA":
					s.recall(-1)
				case "[B", "OB":
					s.recall(1)
				}
				s.seq = s.seq[:0]
			} else if b >= 0x20 {
				s.seq = append(s.seq, b)
			}
			continue
		}
		if s.esc {
			s.esc = false
			if b == '[' || b == 'O' {
				s.csi, s.intro = true, b
				s.seq = s.seq[:0]
			}
			continue
		}
		switch {
		case b == 0x1b:
			s.esc = true
		case b == '\r' || b == '\n':
			s.mu.Lock()
			if b == '\n' && s.lastCR { // a CRLF is one Enter
				s.lastCR = false
				s.mu.Unlock()
				continue
			}
			s.lastCR = b == '\r'
			row := string(s.line)
			if _, cont := continuesLine(row); cont {
				// The row goes on: nothing runs yet, and the history waits for the
				// whole command.
				s.line = nil
				s.pending = append(s.pending, row)
				s.mu.Unlock()
				s.prompt()
				continue
			}
			line := s.composedLocked()
			s.line = nil
			s.pending = nil
			s.rememberLocked(line)
			s.mu.Unlock()
			s.push("\r\n")
			if s.onLine != nil {
				s.onLine(line)
			}
		case b == 0x7f || b == 0x08:
			s.lastCR = false
			if s.backspace() {
				s.push("\b \b")
			}
		case b == 0x03:
			s.mu.Lock()
			s.lastCR = false
			s.line = nil
			s.pending = nil
			s.mu.Unlock()
			s.push("^C")
			s.prompt()
		case b >= 0x20:
			s.mu.Lock()
			s.lastCR = false
			s.line = append(s.line, b)
			s.mu.Unlock()
			s.push(string(b))
		}
	}
	return len(p), nil
}

// rememberLocked adds an entered line to the history: a repeat is not a new
// entry, as in a shell.
func (s *lineConsole) rememberLocked(line string) {
	if line != "" && (len(s.history) == 0 || s.history[len(s.history)-1] != line) {
		s.history = append(s.history, line)
		if len(s.history) > 200 {
			s.history = s.history[len(s.history)-200:]
		}
	}
	s.cursor = len(s.history)
	s.draft = ""
}

// recall walks the history by delta and repaints the line. Nothing happens past
// either end, which keeps the oldest command from being pushed off.
func (s *lineConsole) recall(delta int) {
	s.mu.Lock()
	next := s.cursor + delta
	if next < 0 || next > len(s.history) {
		s.mu.Unlock()
		return
	}
	if s.cursor == len(s.history) {
		// Walking away from the line being typed keeps the whole command, the
		// finished rows included, so coming back puts all of it on one row.
		s.draft = s.composedLocked()
	}
	s.cursor = next
	block := append([]string(nil), s.pending...)
	from := string(s.line)
	s.pending = nil
	if next == len(s.history) {
		s.line = []byte(s.draft)
	} else {
		s.line = []byte(s.history[next])
	}
	text := string(s.line)
	s.mu.Unlock()
	s.repaint(block, from, text)
}

// repaint replaces whatever the console draws for a command — the finished rows
// of a continued command plus the row being typed — with one row holding text.
// The console owns those rows, so recalling over a command that wrapped, or over
// one that continued onto several rows, must erase every one of them. What is
// drawn afterwards is always a single row: a history entry is one command.
func (s *lineConsole) repaint(block []string, fromText, text string) {
	width := 80
	if s.cols != nil {
		if cols := s.cols(); cols > 1 {
			width = cols
		}
	}
	// Rows the old state took: each finished row of a continued command, then the
	// row being typed under the last of its prompts.
	lastPrompt, above := linePrompt, 0
	for i, row := range block {
		above += lineRowsWith(promptAt(i), row, width)
		lastPrompt = continuationPrompt
	}
	last := lineRowsWith(lastPrompt, fromText, width)
	rows := max(above+last, lineRowsWith(linePrompt, text, width))
	var b strings.Builder
	b.WriteString("\r")
	if last > 1 {
		fmt.Fprintf(&b, "\x1b[%dA", last-1)
	}
	if above > 0 {
		fmt.Fprintf(&b, "\x1b[%dA", above)
	}
	for i := range rows {
		b.WriteString("\x1b[K")
		if i < rows-1 {
			b.WriteString("\r\n")
		}
	}
	if rows > 1 {
		fmt.Fprintf(&b, "\r\x1b[%dA", rows-1)
	}
	b.WriteString("\r")
	b.WriteString(linePrompt + text)
	s.push(b.String())
}

// lineRows is how many rows of a pane width columns wide the prompt and text
// take. Cells, not characters: a path of Chinese names takes two columns a
// character, and counting it as one left a row of the old command behind.
func lineRows(text string, width int) int {
	return lineRowsWith(linePrompt, text, width)
}

// lineRowsWith is lineRows for any prompt: a continued row starts with `> `
// instead of `$ `.
func lineRowsWith(prompt, text string, width int) int {
	return (displayCells(prompt) + displayCells(text) + width - 1) / width
}

// promptAt is the prompt before row i of a continued command: the first row
// starts it, the ones after continue it.
func promptAt(i int) string {
	if i == 0 {
		return linePrompt
	}
	return continuationPrompt
}

// displayCells is how many columns text takes in a grid of one cell a column:
// two for a wide character, none for a combining mark, one for anything else.
// It is an estimate of what the terminal drew, near enough to erase a line.
func displayCells(text string) int {
	cells := 0
	for _, r := range text {
		switch {
		case r == 0, unicode.Is(unicode.Mn, r), unicode.Is(unicode.Me, r), unicode.Is(unicode.Cf, r):
			// A combining mark or a format character takes no column of its own.
		case isWide(r):
			cells += 2
		default:
			cells++
		}
	}
	return cells
}

// isWide reports whether r takes two columns: the East Asian Wide and Fullwidth
// ranges, which hold the CJK ideographs, kana and hangul of a file name, the
// fullwidth forms, and the emoji a terminal draws wide.
func isWide(r rune) bool {
	switch {
	case r >= 0x1100 && r <= 0x115F, // Hangul Jamo
		r >= 0x2E80 && r <= 0x303E, // CJK radicals and symbols
		r >= 0x3041 && r <= 0x33FF, // kana, CJK compatibility
		r >= 0x3400 && r <= 0x4DBF, // CJK Extension A
		r >= 0x4E00 && r <= 0x9FFF, // CJK Unified Ideographs
		r >= 0xA000 && r <= 0xA4CF, // Yi
		r >= 0xAC00 && r <= 0xD7A3, // Hangul syllables
		r >= 0xF900 && r <= 0xFAFF, // CJK compatibility ideographs
		r >= 0xFE30 && r <= 0xFE6F, // CJK compatibility forms
		r >= 0xFF00 && r <= 0xFF60, // fullwidth forms
		r >= 0xFFE0 && r <= 0xFFE6,
		r >= 0x1F300 && r <= 0x1F64F, // emoji
		r >= 0x1F900 && r <= 0x1F9FF,
		r >= 0x20000 && r <= 0x3FFFD: // CJK Extensions B and beyond
		return true
	}
	return false
}

// backspace drops the last byte, reporting whether anything was removed.
func (s *lineConsole) backspace() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.line) == 0 {
		return false
	}
	s.line = s.line[:len(s.line)-1]
	return true
}

// Close ends the console.
func (s *lineConsole) Close() error {
	s.mu.Lock()
	s.closed = true
	s.queue = nil
	s.cond.Broadcast()
	s.mu.Unlock()
	return nil
}

// Line is what the user typed so far, without the trailing Enter.
func (s *lineConsole) Line() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return string(s.line)
}
