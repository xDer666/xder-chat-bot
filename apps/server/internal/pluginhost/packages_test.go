package pluginhost

import "testing"

func TestBuiltinPackageForms(t *testing.T) {
	packages := builtinPackages()
	wantNative := map[string]bool{
		"voice":             true,
		"terminal":          true,
		"proactive":         true,
		"iterative-persona": false,
		"core-chat":         false,
		"live2d":            false,
	}
	for id, native := range wantNative {
		pkg := packages[id]
		if pkg == nil {
			t.Fatalf("builtin package %q is missing", id)
		}
		if pkg.Native != native {
			t.Fatalf("%s Native = %v, want %v", id, pkg.Native, native)
		}
		if !pkg.Core || !pkg.Official {
			t.Fatalf("%s Core/Official = %v/%v, want true/true", id, pkg.Core, pkg.Official)
		}
	}
	for _, id := range []string{"core-chat", "live2d"} {
		if got := packages[id].Kind; got != "builtin" {
			t.Fatalf("%s Kind = %q, want builtin", id, got)
		}
	}
	for _, id := range []string{"voice", "terminal", "proactive"} {
		if got := packages[id].Kind; got != "native" {
			t.Fatalf("%s Kind = %q, want native", id, got)
		}
	}
	if got := packages["iterative-persona"].Kind; got != "mcp" {
		t.Fatalf("iterative-persona Kind = %q, want mcp", got)
	}
	live2d := packages["live2d"]
	if live2d.UI == nil {
		t.Fatal("live2d has no ui block")
	}
	if live2d.UI.Entry != "" {
		t.Fatalf("live2d ui.entry = %q, want empty", live2d.UI.Entry)
	}
	if len(live2d.UI.Slots) != 2 {
		t.Fatalf("live2d ui.slots = %v, want two slots", live2d.UI.Slots)
	}
}

func TestPackageUIEntrySkipsSlotOnlyPackages(t *testing.T) {
	manager := &Manager{packages: builtinPackages()}
	for _, id := range []string{"live2d", "core-chat"} {
		dir, ui, err := manager.PackageUIEntry("", id)
		if err != nil {
			t.Fatalf("PackageUIEntry(%s) error = %v", id, err)
		}
		if dir != "" || ui != nil {
			t.Fatalf("PackageUIEntry(%s) = %q/%v, want no page", id, dir, ui)
		}
	}
}
