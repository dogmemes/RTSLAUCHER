package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestLauncherUpdateCheckAndSwap(t *testing.T) {
	mux := http.NewServeMux()
	var srv *httptest.Server
	mux.HandleFunc("/repos/dogmemes/RTSLauncher/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"tag_name":"v1.2.0","assets":[{"id":1,"name":"notes.txt"},{"id":2,"name":"RTS Launcher.exe","browser_download_url":"%s/dl"}]}`, srv.URL)
	})
	srv = httptest.NewServer(mux)
	defer srv.Close()
	old := ghAPI
	ghAPI = srv.URL
	defer func() { ghAPI = old }()

	cfg := defaultConfig()
	cfg.LauncherRepo = ""
	if v, a, err := checkLauncherUpdate(cfg, "1.0.0"); v != "" || a != nil || err != nil {
		t.Fatalf("sin repo no debe consultar: %v %v %v", v, a, err)
	}
	cfg.LauncherRepo = "dogmemes/RTSLauncher"
	v, a, err := checkLauncherUpdate(cfg, "1.0.0")
	if err != nil || v != "1.2.0" || a == nil || a.Name != "RTS Launcher.exe" {
		t.Fatalf("esperaba 1.2.0: %v %v %v", v, a, err)
	}
	if v, _, _ := checkLauncherUpdate(cfg, "1.2.0"); v != "" {
		t.Fatalf("misma versión no es actualización: %q", v)
	}
	if v, _, _ := checkLauncherUpdate(cfg, "v1.10.0"); v != "" {
		t.Fatalf("1.10.0 es mayor que 1.2.0: %q", v)
	}

	d := t.TempDir()
	exe, nw := filepath.Join(d, "a.exe"), filepath.Join(d, "a.exe.new")
	os.WriteFile(exe, []byte("viejo"), 0o644)
	os.WriteFile(nw, []byte("nuevo"), 0o644)
	if err := swapExe(exe, nw); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(exe); string(b) != "nuevo" {
		t.Fatal("no se reemplazó")
	}
	if b, _ := os.ReadFile(exe + ".old"); string(b) != "viejo" {
		t.Fatal("no quedó el .old")
	}
}

func TestInstallSelf(t *testing.T) {
	d := t.TempDir()
	t.Setenv("LOCALAPPDATA", d)
	t.Setenv("RTS_TESTINSTALL", "1")
	t.Setenv("RTS_NOWINDOW", "1")
	a := newApp(t.TempDir())
	if err := a.installSelf(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(installDir(), installName)); err != nil {
		t.Fatal(err)
	}
}
