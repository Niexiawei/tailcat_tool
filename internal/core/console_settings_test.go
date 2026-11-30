package core

import "testing"

func TestConsoleSettingsSurviveAReload(t *testing.T) {
	dir := t.TempDir()
	store := NewConfigStore(dir)
	f := newManagerFixture(t, func(mo *ManagerOptions) { mo.Config = store })

	if f.m.ConsoleSettings().KeepLineEditing {
		t.Fatal("a fresh install keeps the device's line editor")
	}
	if err := f.m.UpdateConsoleSettings(ConsoleSettings{KeepLineEditing: true}); err != nil {
		t.Fatalf("UpdateConsoleSettings() error: %v", err)
	}
	loaded, err := store.Load()
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}
	if !loaded.Console.KeepLineEditing {
		t.Fatalf("console settings were not saved: %+v", loaded.Console)
	}
}

func TestUpdateConsoleSettingsRollsBackOnAFailedSave(t *testing.T) {
	f := newManagerFixture(t, func(mo *ManagerOptions) { mo.Config = failingConfigStore(t) })
	if err := f.m.UpdateConsoleSettings(ConsoleSettings{KeepLineEditing: true}); err == nil {
		t.Fatal("a failed save reported success")
	}
	if f.m.ConsoleSettings().KeepLineEditing {
		t.Fatal("the saved value was replaced although the save failed")
	}
}
