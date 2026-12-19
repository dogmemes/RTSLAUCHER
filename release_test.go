package main

import (
	"archive/zip"
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func makeZip(files map[string]string) []byte {
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for n, c := range files {
		f, _ := w.Create(n)
		f.Write([]byte(c))
	}
	w.Close()
	return buf.Bytes()
}

func TestMapEntry(t *testing.T) {
	cases := map[string]string{
		"mods/a.jar":            "mods/a.jar",
		"RTS/mods/sub/b.jar":    "mods/sub/b.jar",
		"RTS/Shaderpacks/S.zip": "shaderpacks/S.zip",
		"resourcepacks/T.zip":   "resourcepacks/T.zip",
		"readme.txt":            "",
		"../mods/evil.jar":      "",
		"mods/../../evil.jar":   "",
		"mods/":                 "",
		"a/b/mods/deep.jar":     "",
		"RTS\\mods\\win.jar":    "mods/win.jar",
	}
	for in, want := range cases {
		got, ok := mapEntry(in, true)
		if (want == "") == ok || got != want {
			t.Errorf("mapEntry(%q)=%q,%v quiero %q", in, got, ok, want)
		}
	}
}

func TestWrapperAllowed(t *testing.T) {
	if wrapperAllowed([]string{"mods/a.jar", "config/mods/x.toml"}) {
		t.Error("con mods/ en la raíz no hay envoltorio")
	}
	if !wrapperAllowed([]string{"RTS/mods/a.jar", "RTS/LEEME.txt", "suelto.txt"}) {
		t.Error("RTS/ es un envoltorio válido")
	}
	if wrapperAllowed([]string{"A/mods/a.jar", "B/mods/b.jar"}) {
		t.Error("dos carpetas no es envoltorio")
	}
	if _, ok := mapEntry("config/mods/x.toml", false); ok {
		t.Error("config/mods no debe mapearse")
	}
}

func TestSyncRelease(t *testing.T) {
	zipV1 := makeZip(map[string]string{"RTS-pack/mods/a.jar": "A1", "RTS-pack/mods/old.jar": "O", "RTS-pack/shaderpacks/Sh.zip": "S", "RTS-pack/resourcepacks/Tx.zip": "T", "RTS-pack/LEEME.txt": "x", "../evil.jar": "bad"})
	zipV2 := makeZip(map[string]string{"mods/a.jar": "A2", "shaderpacks/Sh.zip": "S"})
	tag, zip := "v1", zipV1
	var srv *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/me/r/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"tag_name":"%s","assets":[{"id":%d,"name":"pack.zip","updated_at":"t-%s","browser_download_url":"%s/dl/pack.zip"},{"id":9,"name":"notas.txt","browser_download_url":"%s/dl/n"}]}`, tag, len(tag), tag, srv.URL, srv.URL)
	})
	downloads := 0
	mux.HandleFunc("/dl/pack.zip", func(w http.ResponseWriter, r *http.Request) { downloads++; w.Write(zip) })
	srv = httptest.NewServer(mux)
	defer srv.Close()
	ghAPI = srv.URL

	a := newApp(t.TempDir())
	cfg := Config{Repo: "me/r", Source: "auto", ModsPath: "mods"}
	os.WriteFile(filepath.Join(a.extraDir, "mine.jar"), []byte("M"), 0o644)
	if err := a.syncMods(cfg, func(float64) {}); err != nil {
		t.Fatal(err)
	}
	read := func(p string) string { b, _ := os.ReadFile(filepath.Join(a.gameDir, p)); return string(b) }
	if read("mods/a.jar") != "A1" || read("shaderpacks/Sh.zip") != "S" || read("resourcepacks/Tx.zip") != "T" || read("mods/mine.jar") != "M" {
		t.Fatal("instalación inicial mal")
	}
	if _, err := os.Stat(filepath.Join(a.gameDir, "LEEME.txt")); err == nil {
		t.Fatal("no debería extraer archivos fuera de las carpetas")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(a.gameDir), "evil.jar")); err == nil {
		t.Fatal("zip-slip!")
	}
	man := a.loadManifest()
	if man.Release == nil || man.Release.Counts != [3]int{2, 1, 1} {
		t.Fatalf("counts: %+v", man.Release)
	}
	// sin cambios: no vuelve a descargar
	a.syncMods(cfg, func(float64) {})
	if downloads != 1 {
		t.Fatalf("descargó de nuevo: %d", downloads)
	}
	a.cfg = cfg
	a.refreshInfo()
	if a.info.Source != "release" || a.info.ReleaseTag != "v1" || a.info.ModsStatus != "ok" || a.info.RemoteCount != 2 {
		t.Fatalf("info: %+v", a.info)
	}
	// nueva release: actualiza y quita lo que ya no está
	tag, zip = "v2", zipV2
	a.refreshInfo()
	if a.info.ModsStatus != "update" {
		t.Fatalf("debería avisar actualización: %+v", a.info)
	}
	if err := a.syncMods(cfg, func(float64) {}); err != nil {
		t.Fatal(err)
	}
	if read("mods/a.jar") != "A2" || read("mods/mine.jar") != "M" {
		t.Fatal("update mal")
	}
	for _, gone := range []string{"mods/old.jar", "resourcepacks/Tx.zip"} {
		if _, err := os.Stat(filepath.Join(a.gameDir, gone)); err == nil {
			t.Errorf("%s debería haberse quitado", gone)
		}
	}
}

func TestNoReleaseFallsBackToFolders(t *testing.T) {
	mux := http.NewServeMux()
	var srv *httptest.Server
	mux.HandleFunc("/repos/me/r/releases/latest", func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	mux.HandleFunc("/repos/me/r/contents/mods", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `[{"name":"a.jar","type":"file","sha":"s","download_url":"%s/raw"}]`, srv.URL)
	})
	mux.HandleFunc("/raw", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("jar")) })
	srv = httptest.NewServer(mux)
	defer srv.Close()
	ghAPI = srv.URL
	a := newApp(t.TempDir())
	cfg := Config{Repo: "me/r", Source: "auto", ModsPath: "mods"}
	if err := a.syncMods(cfg, func(float64) {}); err != nil {
		t.Fatal(err)
	}
	if !fileOK(filepath.Join(a.modsDir, "a.jar"), 3) {
		t.Fatal("no cayó a carpetas")
	}
	cfg.Source = "release"
	if err := a.syncMods(cfg, func(float64) {}); err == nil {
		t.Fatal("en modo release debería fallar sin release")
	}
}
