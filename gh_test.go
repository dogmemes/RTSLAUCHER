package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestSyncFromFakeGitHub(t *testing.T) {
	var srv *httptest.Server
	ver := 1
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/me/mods-repo/contents/mods", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("ref") != "dev" {
			t.Errorf("falta ref: %s", r.URL.RawQuery)
		}
		fmt.Fprintf(w, `[{"name":"a.jar","type":"file","sha":"s1","download_url":"%s/raw/a.jar"},
{"name":"b.jar","type":"file","sha":"b%d","download_url":"%s/raw/b.jar"},
{"name":"README.md","type":"file","sha":"x","download_url":"%s/raw/r"},
{"name":"sub","type":"dir","sha":"y","download_url":null}]`, srv.URL, ver, srv.URL, srv.URL)
	})
	mux.HandleFunc("/repos/me/mods-repo/contents/shaderpacks", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `[{"name":"Complementary.zip","type":"file","sha":"z1","download_url":"%s/raw/Complementary.zip"},{"name":"nota.txt","type":"file","sha":"n","download_url":"%s/raw/n"}]`, srv.URL, srv.URL)
	})
	mux.HandleFunc("/repos/me/mods-repo/contents/resourcepacks", func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	mux.HandleFunc("/raw/", func(w http.ResponseWriter, r *http.Request) { fmt.Fprintf(w, "data-%s-%d", r.URL.Path, ver) })
	srv = httptest.NewServer(mux)
	defer srv.Close()
	ghAPI = srv.URL
	a := newApp(t.TempDir())
	cfg := Config{Repo: "me/mods-repo", Branch: "dev", ModsPath: "mods", ShadersPath: "shaderpacks", ResPath: "resourcepacks"}
	if err := a.syncMods(cfg, func(float64) {}); err != nil {
		t.Fatal(err)
	}
	if !fileOK(filepath.Join(a.modsDir, "a.jar"), 0) || !fileOK(filepath.Join(a.modsDir, "b.jar"), 0) || fileOK(filepath.Join(a.modsDir, "README.md"), 0) {
		t.Fatal("descarga inicial mal")
	}
	if !fileOK(filepath.Join(a.gameDir, "shaderpacks", "Complementary.zip"), 0) || fileOK(filepath.Join(a.gameDir, "shaderpacks", "nota.txt"), 0) {
		t.Fatal("shaders mal")
	}
	// el repo cambia b.jar: debe re-descargarse
	ver = 2
	a.syncMods(cfg, func(float64) {})
	b, _ := readFile(filepath.Join(a.modsDir, "b.jar"))
	if b != "data-/raw/b.jar-2" {
		t.Fatalf("b.jar no se actualizó: %q", b)
	}
	// refreshInfo debe decir 'update' o 'ok'
	a.cfg = cfg
	a.refreshInfo()
	if a.info.ModsStatus != "ok" || a.info.RemoteCount != 2 || a.info.RemoteShaders != 1 {
		t.Fatalf("info: %+v", a.info)
	}
}

func readFile(p string) (string, error) {
	b, err := osReadFile(p)
	return string(b), err
}

var osReadFile = func(p string) ([]byte, error) { return os.ReadFile(p) }
