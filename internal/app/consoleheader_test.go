package app

import (
	"errors"
	"testing"

	"github.com/Niexiawei/tailcat-tool/internal/core"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

// errNoTerminalLibrary stands in for a build without the native terminal.
var errNoTerminalLibrary = errors.New("no native library")

// The device shell's arrow keys are the one setting a user cannot find by
// guessing where it lives: the switch sits in the terminal page too, next to the
// console whose history it decides.
func TestTheTerminalPageOffersTheHistorySwitch(t *testing.T) {
	original := newTerminal
	newTerminal = func(terminal.Options) (*terminal.Terminal, error) {
		return nil, errNoTerminalLibrary
	}
	t.Cleanup(func() { newTerminal = original })

	vm, _ := newRunnerViewModel(t, func(core.Command) (core.Result, error) {
		return core.Result{Output: "device\n"}, nil
	})
	profile := vm.Manager.Profiles()[0]
	if err := vm.Manager.Connect(t.Context(), profile.ID); err != nil {
		t.Fatalf("Connect() error: %v", err)
	}
	t.Cleanup(func() { vm.Manager.Disconnect(t.Context(), profile.ID) })
	vm.OpenDevice(profile.ID)
	vm.DetailTab = detailTerminal
	vm.ConsoleTab = ConsoleShell

	tt := ui.NewTester(vm.ContentView, 900, 700)
	if !tt.HasText("↑/↓ 历史") {
		t.Fatalf("the terminal page has no switch for the history; texts = %v", tt.Texts())
	}
	if vm.Manager.ConsoleSettings().KeepLineEditing {
		t.Fatal("the default keeps the line editor, so long commands scroll")
	}
	if err := tt.Click("↑/↓ 历史"); err != nil {
		t.Fatalf("Click() error: %v", err)
	}
	tt.Frame()
	if !vm.Manager.ConsoleSettings().KeepLineEditing {
		t.Fatal("flipping the switch next to the console did not save it")
	}
	if len(vm.consoles) != 0 {
		t.Fatalf("consoles = %d, want them restarted so the new setting applies", len(vm.consoles))
	}
	// The flip says so: a silent switch next to a console that looks the same is
	// what was reported as "still does nothing".
	if !tt.HasText("已打开设备端的行编辑") {
		t.Fatalf("no toast after the flip; texts = %v", tt.Texts())
	}
}

// The adb console has no shell behind it, so the switch would be a lie there.
func TestTheADBConsoleHasNoHistorySwitch(t *testing.T) {
	original := newTerminal
	newTerminal = func(terminal.Options) (*terminal.Terminal, error) {
		return nil, errNoTerminalLibrary
	}
	t.Cleanup(func() { newTerminal = original })

	vm, _ := newRunnerViewModel(t, func(core.Command) (core.Result, error) {
		return core.Result{Output: "device\n"}, nil
	})
	profile := vm.Manager.Profiles()[0]
	if err := vm.Manager.Connect(t.Context(), profile.ID); err != nil {
		t.Fatalf("Connect() error: %v", err)
	}
	t.Cleanup(func() { vm.Manager.Disconnect(t.Context(), profile.ID) })
	vm.OpenDevice(profile.ID)
	vm.DetailTab = detailTerminal
	vm.ConsoleTab = ConsoleADB

	tt := ui.NewTester(vm.ContentView, 900, 700)
	if tt.HasText("↑/↓ 历史") {
		t.Fatalf("the adb console shows the shell's switch; texts = %v", tt.Texts())
	}
}

// The settings page and the terminal page carry the same switch, so neither may
// show a draft of it.
func TestTheHistorySwitchShowsWhatIsSaved(t *testing.T) {
	vm := newTestViewModel(t)
	if err := vm.Manager.UpdateConsoleSettings(core.ConsoleSettings{KeepLineEditing: true}); err != nil {
		t.Fatalf("UpdateConsoleSettings() error: %v", err)
	}
	vm.OpenTools()
	tt := ui.NewTester(vm.ContentView, 900, 700)
	tt.Frame()
	// Clicking the switch twice must land on the saved value both times: a page
	// that remembered its own draft would flip to false here.
	if err := tt.Click("保留设备端的行编辑"); err != nil {
		t.Fatalf("Click() error: %v", err)
	}
	tt.Frame()
	if vm.Manager.ConsoleSettings().KeepLineEditing {
		t.Fatal("the switch showed a stale value: the saved setting said on")
	}
	if err := tt.Click("保留设备端的行编辑"); err != nil {
		t.Fatalf("Click() error: %v", err)
	}
	tt.Frame()
	if !vm.Manager.ConsoleSettings().KeepLineEditing {
		t.Fatal("the second flip did not save")
	}
}
