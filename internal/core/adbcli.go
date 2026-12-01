package core

// adbSubcommands are the adb subcommands this app knows by name. Anything else
// is still run — the ADB console prints a hint when it fails, instead of
// guessing — but the table keeps a typo from being read as a command for the
// device.
var adbSubcommands = map[string]struct{}{
	"attach":           {},
	"backup":           {},
	"bugreport":        {},
	"connect":          {},
	"devices":          {},
	"disconnect":       {},
	"disable-verity":   {},
	"emu":              {},
	"enable-verity":    {},
	"exec-out":         {},
	"features":         {},
	"forward":          {},
	"get-devpath":      {},
	"get-serialno":     {},
	"get-state":        {},
	"help":             {},
	"host-features":    {},
	"install":          {},
	"install-multiple": {},
	"jdwp":             {},
	"keygen":           {},
	"kill-server":      {},
	"list":             {},
	"logcat":           {},
	"mdns":             {},
	"pair":             {},
	"pull":             {},
	"push":             {},
	"reconnect":        {},
	"reboot":           {},
	"remount":          {},
	"restore":          {},
	"reverse":          {},
	"root":             {},
	"sideload":         {},
	"shell":            {},
	"start-server":     {},
	"sync":             {},
	"tcpip":            {},
	"track-jdwp":       {},
	"uninstall":        {},
	"unroot":           {},
	"usb":              {},
	"version":          {},
	"wait-for-device":  {},
}

// IsADBSubcommand reports whether word is an adb subcommand.
func IsADBSubcommand(word string) bool {
	_, ok := adbSubcommands[word]
	return ok
}
