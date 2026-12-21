package main

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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

func TestServerSeedAndRepoFileUpdate(t *testing.T) {
	a := newApp(t.TempDir())
	b, err := os.ReadFile(filepath.Join(a.gameDir, "servers.dat"))
	if err != nil || !bytes.Contains(b, []byte("51.81.150.35:25612")) || !bytes.Contains(b, []byte("RTS")) {
		t.Fatalf("servers.dat: %v %q", err, b)
	}
	if !a.getConfig().ServerSeeded {
		t.Fatal("debió marcar ServerSeeded")
	}
	// no pisa una lista existente
	os.WriteFile(filepath.Join(a.gameDir, "servers.dat"), []byte("mia"), 0o644)
	c := a.getConfig()
	c.ServerSeeded = false
	a.setConfig(c)
	a.seedServer()
	if b, _ := os.ReadFile(filepath.Join(a.gameDir, "servers.dat")); string(b) != "mia" {
		t.Fatal("pisó la lista del jugador")
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/repos/dogmemes/RTSLAUCHER/releases/latest", func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	mux.HandleFunc("/repos/dogmemes/RTSLAUCHER/contents/latest/version.txt", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "1.3.0\n") })
	srv := httptest.NewServer(mux)
	defer srv.Close()
	old := ghAPI
	ghAPI = srv.URL
	defer func() { ghAPI = old }()
	cfg := defaultConfig()
	v, as, err := checkLauncherUpdate(cfg, "1.0.1")
	if err != nil || v != "1.3.0" || as == nil || !strings.Contains(as.URL, "/contents/latest/RTS%20Launcher.exe") {
		t.Fatalf("%v %v %v", v, as, err)
	}
	if v, _, _ := checkLauncherUpdate(cfg, "1.3.0"); v != "" {
		t.Fatal("misma versión")
	}
}

func TestAutoUpdateStartsOnce(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/dogmemes/RTSLAUCHER/releases/latest", func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	mux.HandleFunc("/repos/dogmemes/RTSLAUCHER/contents/latest/version.txt", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "9.0.0") })
	mux.HandleFunc("/repos/dogmemes/RTSLAUCHER/contents/latest/RTS%20Launcher.exe", func(w http.ResponseWriter, r *http.Request) { http.Error(w, "x", 500) })
	srv := httptest.NewServer(mux)
	defer srv.Close()
	old := ghAPI
	ghAPI = srv.URL
	defer func() { ghAPI = old }()
	t.Setenv("RTS_NOWINDOW", "1")
	a := newApp(t.TempDir())
	a.refreshInfo()
	time.Sleep(300 * time.Millisecond)
	a.mu.Lock()
	tried := a.selfTried
	a.mu.Unlock()
	if tried != "9.0.0" {
		t.Fatalf("debió intentar actualizar solo: %q", tried)
	}
	c := a.getConfig()
	c.AutoUpdate = false
	a.setConfig(c)
	a.mu.Lock()
	a.selfTried, a.phase = "", "idle"
	a.mu.Unlock()
	a.refreshInfo()
	a.mu.Lock()
	tried = a.selfTried
	a.mu.Unlock()
	if tried != "" {
		t.Fatal("con autoUpdate apagado no debe actualizar")
	}
}
