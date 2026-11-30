package app

import (
	"errors"
	"reflect"
	"testing"

	"github.com/Niexiawei/tailcat-tool/internal/core"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

// shellConsoleOptions asks the view model for the Shell console's terminal
// options, with the terminal library stubbed out.
func shellConsoleOptions(t *testing.T, configure ...func(*ViewModel)) terminal.Options {
	t.Helper()
	var opts terminal.Options
	original := newTerminal
	newTerminal = func(o terminal.Options) (*terminal.Terminal, error) {
		// The first call is the device shell; a console that cannot start falls
		// back to the idle one, which calls again.
		if opts.Command == nil {
			opts = o
		}
		return nil, errors.New("no native library")
	}
	t.Cleanup(func() { newTerminal = original })

	vm, _ := newRunnerViewModel(t, func(core.Command) (core.Result, error) {
		return core.Result{Output: "device\n"}, nil
	})
	for _, fn := range configure {
		fn(vm)
	}
	profile := vm.Manager.Profiles()[0]
	if err := vm.Manager.Connect(t.Context(), profile.ID); err != nil {
		t.Fatalf("Connect() error: %v", err)
	}
	t.Cleanup(func() { vm.Manager.Disconnect(t.Context(), profile.ID) })
	vm.ConsoleTab = ConsoleShell
	if _, err := vm.newConsole(profile, vm.Manager.Session(profile.ID)); err == nil {
		t.Fatal("the stubbed terminal library never fails")
	}
	return opts
}

func TestShellConsoleRunsTheDeviceShellWithoutLineEditing(t *testing.T) {
	opts := shellConsoleOptions(t)

	// The shell is given a terminal (-t, twice so adb forces one) and started
	// without its line editor: mksh's editor scrolls a long line sideways and
	// marks the cut with "<" instead of wrapping it.
	want := []string{"shell", "-t", "-t", deviceShellPath, "+o", "emacs"}
	if len(opts.Command) < len(want) {
		t.Fatalf("command = %q", opts.Command)
	}
	if got := opts.Command[len(opts.Command)-len(want):]; !reflect.DeepEqual(got, want) {
		t.Fatalf("command = %q, want it to end with %q", opts.Command, want)
	}
}

func TestShellConsoleSwallowsItsLineEditorKeys(t *testing.T) {
	opts := shellConsoleOptions(t)
	if opts.OnKey == nil {
		t.Fatal("nothing swallows the keys the device's line editor would have taken")
	}
	for _, key := range []ui.Key{ui.KeyUp, ui.KeyDown, ui.KeyLeft, ui.KeyRight, ui.KeyHome, ui.KeyEnd, ui.KeyTab} {
		if !opts.OnKey(0, key) {
			t.Fatalf("key %v reaches the shell as the escape sequence it would run", key)
		}
	}
	for _, key := range []ui.Key{'a', ' ', ui.KeyEnter} {
		if opts.OnKey(0, key) {
			t.Fatalf("key %v must still reach the shell", key)
		}
	}
	// Shift+PageUp and the like stay the terminal's scrollback keys.
	if opts.OnKey(ui.Shift, ui.KeyPageUp) {
		t.Fatal("the terminal's scrollback key was swallowed")
	}
}

func TestShellConsoleKeepsLineEditingWhenAsked(t *testing.T) {
	opts := shellConsoleOptions(t, func(vm *ViewModel) {
		if err := vm.Manager.UpdateConsoleSettings(core.ConsoleSettings{KeepLineEditing: true}); err != nil {
			t.Fatalf("UpdateConsoleSettings() error: %v", err)
		}
	})

	// With the line editor kept, the shell starts as adb starts it, and nothing
	// swallows the cursor keys: history and completion are the point.
	if got := opts.Command[len(opts.Command)-1]; got != "shell" {
		t.Fatalf("command = %q, want a plain adb shell", opts.Command)
	}
	if opts.OnKey != nil {
		t.Fatal("the console swallows keys although the shell's line editor handles them")
	}
}
