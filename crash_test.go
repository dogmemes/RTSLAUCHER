package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCrashSuspects(t *testing.T) {
	a := newApp(t.TempDir())
	os.MkdirAll(a.modsDir, 0o755)
	os.WriteFile(filepath.Join(a.modsDir, "supermartijn642corelib-1.1.18-forge-mc1.20.1.jar"), []byte("x"), 0o644)
	os.MkdirAll(filepath.Join(a.gameDir, "logs"), 0o755)
	log := filepath.Join(a.gameDir, "logs", "g.log")
	os.WriteFile(log, []byte(`Caused by: org.spongepowered.asm.mixin.injection.throwables.InjectionError: Critical injection failure: Callback method postRegisterEvents in supermartijn642corelib.mixins.json:GameDataMixin failed injection check
	at TRANSFORMER/create@6.0.6/foo.Bar(Bar.java:1)
`), 0o644)
	h := a.diagnoseCrash(log)
	if a.crash == nil || len(a.crash.Suspects) == 0 || a.crash.Suspects[0].ID != "supermartijn642corelib" || a.crash.Suspects[0].File == "" {
		t.Fatalf("suspects: %+v hint=%q", a.crash, h)
	}
}
