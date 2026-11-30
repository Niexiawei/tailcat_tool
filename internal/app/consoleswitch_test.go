package app

import (
	"errors"
	"testing"

	"github.com/Niexiawei/tailcat-tool/internal/core"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/google/uuid"
)

// stubTerminalLib makes the terminal library unavailable, so a test never loads
// it, and returns what newTerminal was replaced with.
func stubTerminalLib(t *testing.T) {
	t.Helper()
	original := newTerminal
	newTerminal = func(terminal.Options) (*terminal.Terminal, error) {
		return nil, errors.New("no native library")
	}
	t.Cleanup(func() { newTerminal = original })
}

func TestSwitchingConsoleTabsKeepsEachSide(t *testing.T) {
	stubTerminalLib(t)
	vm := newTestViewModel(t)
	profile := vm.Manager.Profiles()[0]
	session := core.Session{State: core.StateOnline, Serial: "127.0.0.1:5555"}
	shell := &consoleHost{}
	vm.consoles = map[string]*consoleHost{consoleID(profile.ID, session, ConsoleShell): shell}

	// The ADB console cannot start here, but asking for it must not take the
	// shell console with it: switching tabs is how a user compares the two.
	vm.ConsoleTab = ConsoleADB
	if host, err := vm.console(profile, session); err == nil || host != nil {
		t.Fatalf("console() = %v, %v, want the stubbed library's failure", host, err)
	}
	if got, ok := vm.consoles[consoleID(profile.ID, session, ConsoleShell)]; !ok || got != shell {
		t.Fatal("the shell console was dropped by a tab switch: the typed line and the scrollback are gone")
	}
}

func TestLeavingTheTerminalTabDropsEveryConsoleOfTheDevice(t *testing.T) {
	stopped := make(chan struct{}, 4)
	original := closeConsole
	closeConsole = func(*consoleHost) { stopped <- struct{}{} }
	t.Cleanup(func() { closeConsole = original })

	vm := newTestViewModel(t)
	device, other := uuid.New(), uuid.New()
	session := core.Session{State: core.StateOnline, Serial: "127.0.0.1:5555"}
	vm.consoles = map[string]*consoleHost{
		consoleID(device, session, ConsoleShell): {},
		consoleID(device, session, ConsoleADB):   {},
		consoleID(other, session, ConsoleShell):  {},
	}
	vm.dropConsoles(device)

	for _, mode := range []int{ConsoleShell, ConsoleADB} {
		if _, ok := vm.consoles[consoleID(device, session, mode)]; ok {
			t.Fatalf("mode %d survived leaving the terminal tab", mode)
		}
	}
	if _, ok := vm.consoles[consoleID(other, session, ConsoleShell)]; !ok {
		t.Fatal("another device's console was dropped")
	}
}

func TestLeavingTheTerminalTabClosesBothConsoles(t *testing.T) {
	stubTerminalLib(t)
	original := closeConsole
	closeConsole = func(*consoleHost) {}
	t.Cleanup(func() { closeConsole = original })

	vm := newTestViewModel(t)
	profile := vm.Manager.Profiles()[0]
	session := core.Session{State: core.StateOnline, Serial: "127.0.0.1:5555"}
	vm.consoles = map[string]*consoleHost{
		consoleID(profile.ID, session, ConsoleShell): {},
		consoleID(profile.ID, session, ConsoleADB):   {},
	}
	vm.OpenDevice(profile.ID)
	vm.DetailTab = detailOverview
	_ = ui.NewTester(vm.ContentView, 900, 700)

	if len(vm.consoles) != 0 {
		t.Fatalf("consoles = %v, want both closed when the terminal tab is left", vm.consoles)
	}
}

func TestSwitchingConsoleTabsDropsNothingOnUnmount(t *testing.T) {
	stubTerminalLib(t)
	original := closeConsole
	closeConsole = func(*consoleHost) {}
	t.Cleanup(func() { closeConsole = original })

	vm := newTestViewModel(t)
	device := uuid.New()
	session := core.Session{State: core.StateOnline, Serial: "127.0.0.1:5555"}
	vm.consoles = map[string]*consoleHost{
		consoleID(device, session, ConsoleShell): {},
		consoleID(device, session, ConsoleADB):   {},
	}

	// The shell view unmounts as the user switches to the ADB console.
	vm.ConsoleTab = ConsoleADB
	vm.unmountedConsole(device, ConsoleShell)
	if len(vm.consoles) != 2 {
		t.Fatalf("consoles = %d, want both kept across a tab switch", len(vm.consoles))
	}

	// Leaving the page keeps the tab where it is, and closes them.
	vm.unmountedConsole(device, ConsoleADB)
	if len(vm.consoles) != 0 {
		t.Fatalf("consoles = %d, want both closed when the page is left", len(vm.consoles))
	}
}
