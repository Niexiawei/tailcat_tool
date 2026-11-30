package app

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/Niexiawei/tailcat-tool/internal/core"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/transfer"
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

// The device shell runs without its line editor. mksh's editor scrolls a line
// wider than the screen sideways and marks the cut with "<" instead of wrapping
// it (measured with a pseudo-terminal at 133 columns, with the default prompt and
// with a simple one), and it garbles a command written over several lines. With
// the editor off the tty echoes the line, so it wraps; the price is history,
// completion and the cursor keys, which Options.OnKey swallows. adb needs -t,
// twice so that it forces a remote terminal: without it the shell it is given
// runs non-interactively and the console stays blank.
const (
	deviceShellPath  = "/system/bin/sh"
	deviceShellFlags = "+o emacs"
)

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
	// screen is the device shell's terminal, which answers what is on the
	// input line. It is an interface so a test can give it text.
	screen consoleScreen
	// history is what the device shell was told, shared across consoles of the
	// device, and prompt is what the shell printed in front of the line being
	// typed. The shell runs without a line editor, so the console is the history
	// and the arrows must not reach it as escape sequences.
	history *shellHistory
	prompt  string
	// lineStart says the grid's last line is still the bare prompt, printed
	// after the last command: that is when the prompt can be captured.
	lineStart bool
}

// shellHistoryFor returns the history of a device's shell, making it on first
// use. It lives as long as the view model, not as long as a console.
func (vm *ViewModel) shellHistoryFor(device uuid.UUID) *shellHistory {
	if vm.shellHistories == nil {
		vm.shellHistories = map[uuid.UUID]*shellHistory{}
	}
	history := vm.shellHistories[device]
	if history == nil {
		history = &shellHistory{}
		vm.shellHistories[device] = history
	}
	return history
}

// consoleScreen is what the device shell's history reads and writes.
type consoleScreen interface {
	Text() string
	Send(data []byte)
}

// shellHistory is what a console was told, oldest first, and where ↑/↓ stand:
// cursor is the entry the line shows, and len(entries) is the line being typed,
// kept in draft while the arrows walk away from it.
type shellHistory struct {
	entries []string
	cursor  int
	draft   string
}

// consoleHistoryLimit is how many commands a console remembers.
const consoleHistoryLimit = 500

// remember takes the line that was just entered.
func (h *shellHistory) remember(line string) {
	h.cursor, h.draft = len(h.entries), ""
	if strings.TrimSpace(line) == "" || strings.HasSuffix(line, "\\") {
		// An empty line is not history, and a continuation is not a command:
		// its next line arrives with the shell's own secondary prompt.
		return
	}
	if len(h.entries) > 0 && h.entries[len(h.entries)-1] == line {
		return
	}
	h.entries = append(h.entries, line)
	if len(h.entries) > consoleHistoryLimit {
		h.entries = h.entries[len(h.entries)-consoleHistoryLimit:]
	}
	h.cursor = len(h.entries)
}

// step returns the line delta steps away in the history, and whether there is
// one: past either end the line stays, so holding the key cannot run off it.
func (h *shellHistory) step(delta int, onScreen string) (string, bool) {
	if len(h.entries) == 0 {
		return "", false
	}
	if h.cursor == len(h.entries) {
		h.draft = onScreen
	}
	next := h.cursor + delta
	if next < 0 || next > len(h.entries) {
		return "", false
	}
	h.cursor = next
	if next == len(h.entries) {
		return h.draft, true
	}
	return h.entries[next], true
}

// capturePrompt records what the shell printed before the line, taken from the
// grid before the first key of that line is echoed onto it.
func (h *consoleHost) capturePrompt() {
	if !h.lineStart || h.screen == nil {
		return
	}
	h.prompt = lastGridLine(h.screen.Text())
	h.lineStart = false
}

// typed reports what is on the input line, without the prompt, and whether the
// grid shows that line at all: a full-screen program owns the screen instead.
func (h *consoleHost) typed() (string, bool) {
	if h.screen == nil {
		return "", false
	}
	line := lastGridLine(h.screen.Text())
	if h.prompt != "" {
		if rest, ok := strings.CutPrefix(line, h.prompt); ok {
			return rest, true
		}
	}
	// No prompt was captured for this line: its first key came before the shell
	// printed one, as a paste after Enter does. The shell's own prompt markers
	// still say where the line starts.
	return promptTail(line)
}

// promptTail cuts a line after the last prompt marker of the shell: mksh's "$ ",
// or "# " of a root shell.
func promptTail(line string) (string, bool) {
	at := -1
	for _, marker := range [...]string{"$ ", "# "} {
		if i := strings.LastIndex(line, marker); i > at {
			at = i
		}
	}
	if at < 0 {
		return "", false
	}
	return line[at+2:], true
}

// keys runs the keys the missing line editor would have handled. Up and Down
// walk the history; the others would reach the shell as "^[[A" and run as a
// command, so they do nothing. Enter goes on to the shell, once it is recorded.
func (h *consoleHost) keys(mods ui.Modifiers, key ui.Key) bool {
	// Any key starts the line, a capital letter included: this is the moment
	// the grid still shows the prompt alone.
	h.capturePrompt()
	if mods != 0 {
		// Shift+PageUp and the like are the terminal's own scrollback keys.
		return false
	}
	switch key {
	case ui.KeyUp:
		h.walk(-1)
		return true
	case ui.KeyDown:
		h.walk(1)
		return true
	case ui.KeyEnter:
		h.enter()
		return false
	case ui.KeyLeft, ui.KeyRight, ui.KeyHome, ui.KeyEnd,
		ui.KeyPageUp, ui.KeyPageDown, ui.KeyDelete, ui.KeyTab:
		return true
	}
	return false
}

// paste is the first input of a line too, and the grid still shows the prompt.
func (h *consoleHost) paste(transfer.Data) bool {
	h.capturePrompt()
	return false
}

// enter records the line the shell is about to run.
func (h *consoleHost) enter() {
	line, ok := h.typed()
	if ok {
		h.history.remember(line)
	}
	h.lineStart = true
	h.prompt = ""
}

// walk replaces the input line with the history entry delta steps away. The
// shell has no line editor to do it, so the console kills the line (, which
// the tty handles) and types the entry, leaving it to be edited and entered.
func (h *consoleHost) walk(delta int) {
	onScreen, ok := h.typed()
	if !ok {
		return
	}
	line, ok := h.history.step(delta, onScreen)
	if !ok {
		return
	}
	h.screen.Send([]byte("\x15" + line))
}

// lastGridLine returns the lowest line of the grid's text that holds anything,
// the prompt and the line being typed: the terminal joins the rows a long line
// wrapped over, so this is the whole line even when it took two rows.
func lastGridLine(text string) string {
	for i := len(text); i > 0; {
		start := strings.LastIndexByte(text[:i-1], '\n') + 1
		line := text[start:i]
		if strings.TrimSpace(line) != "" {
			return line
		}
		i = start - 1
		if i < 0 {
			break
		}
	}
	return ""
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
			return "已连接 " + session.Serial + " · 输入 adb 子命令，如 pull /sdcard/a.mp4 .（不用写 adb 与 -s）· ↑/↓ 翻历史命令"
		}
		return "已连接 " + session.Serial + " · 命令直接在该设备的 shell 中执行 · 长命令按窗口宽度换行 · ↑/↓ 翻历史命令"
	}
	return "设备未连接 · 可在此查看提示，输入的命令不会执行"
}

// newConsole builds the console for one transport state and mode.
func (vm *ViewModel) newConsole(profile core.Profile, session core.Session) (*consoleHost, error) {
	// The demo never runs real commands, so it gets the idle console too.
	connected := consoleKey(session, vm.ConsoleTab) != "idle" && !vm.Demo
	if connected && vm.ConsoleTab == ConsoleShell {
		if adbPath := vm.Manager.Tools().FindToolPath(core.ToolADB, vm.Locate); adbPath != "" {
			// The shell runs without its line editor: mksh's scrolls a line
			// wider than the pane sideways and marks the cut with "<", while the
			// tty echoes it and wraps. adb needs -t, twice so it forces a remote
			// terminal, or that shell runs non-interactively. The history the
			// editor took with it comes from the console itself.
			host := &consoleHost{history: vm.shellHistoryFor(profile.ID)}
			term, err := newTerminal(terminal.Options{
				Command: []string{adbPath, "-s", session.Serial, "shell", "-t", "-t", deviceShellPath, "+o", "emacs"},
				Theme:   consoleTheme(),
				OnKey:   host.keys,
				OnPaste: host.paste,
			})
			if err == nil {
				host.term = term
				host.screen = term
				return host, nil
			}
		}
	}
	if vm.ConsoleTab == ConsoleADB {
		lines := newLineConsole("adb 命令 · 例如 shell ls /sdcard、pull /sdcard/a.mp4 .", nil)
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
	args := strings.Fields(line)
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

// dropEveryConsole closes every console, off the render thread: a setting that
// changes how a console starts closes them, so the next visit takes the new one.
func (vm *ViewModel) dropEveryConsole() {
	for key := range vm.consoles {
		vm.dropConsoleKey(key)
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
	// cols reports the terminal's width, so a recalled line of two rows is
	// erased whole. Nil means the 80 columns a terminal starts at.
	cols func() int
}

// linePrompt is what the console prints before the line, in one place so a
// repaint reproduces it.
const linePrompt = "$ "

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

// prompt prints the input prompt.
func (s *lineConsole) prompt() { s.push("\r\n" + linePrompt) }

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
			line := string(s.line)
			s.line = nil
			s.rememberLocked(line)
			s.mu.Unlock()
			s.push("\r\n")
			if s.onLine != nil {
				s.onLine(line)
			}
		case b == 0x7f || b == 0x08:
			if s.backspace() {
				s.push("\b \b")
			}
		case b == 0x03:
			s.mu.Lock()
			s.line = nil
			s.mu.Unlock()
			s.push("^C")
			s.prompt()
		case b >= 0x20:
			s.mu.Lock()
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
		s.draft = string(s.line)
	}
	s.cursor = next
	if next == len(s.history) {
		s.line = []byte(s.draft)
	} else {
		s.line = []byte(s.history[next])
	}
	text := string(s.line)
	s.mu.Unlock()
	s.repaint(text)
}

// repaint replaces the prompt line with the text, erasing every row it covers:
// the console owns this line, so a recalled command must not leave the tail of
// the one it replaced behind.
func (s *lineConsole) repaint(text string) {
	width := 80
	if s.cols != nil {
		if cols := s.cols(); cols > 1 {
			width = cols
		}
	}
	rows := (len(linePrompt) + len(text) + width - 1) / width
	var b strings.Builder
	b.WriteString("\r")
	if rows > 1 {
		fmt.Fprintf(&b, "\x1b[%dA", rows-1)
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
	b.WriteString("\r" + linePrompt + text)
	s.push(b.String())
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
