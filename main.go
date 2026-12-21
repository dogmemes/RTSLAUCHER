package main

import (
	"embed"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

//go:embed ui/index.html
var uiFS embed.FS

func dataRoot() string {
	if runtime.GOOS == "windows" {
		if ad := os.Getenv("APPDATA"); ad != "" {
			return filepath.Join(ad, "RTSLauncher")
		}
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".rtslauncher")
}

func main() {
	root := dataRoot()
	os.MkdirAll(root, 0o755)
	if p := os.Getenv("RTS_ROOT"); p != "" { // para pruebas
		root = p
		os.MkdirAll(root, 0o755)
	}
	cleanupOld()
	app := newApp(root)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		os.WriteFile(filepath.Join(root, "launcher-error.txt"), []byte(err.Error()), 0o644)
		os.Exit(1)
	}
	addr := ln.Addr().String()

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		b, _ := uiFS.ReadFile("ui/index.html")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(b)
	})
	mux.HandleFunc("/api/state", func(w http.ResponseWriter, r *http.Request) {
		app.touch()
		app.mu.Lock()
		st := map[string]any{
			"phase": app.phase, "progress": app.progress, "indeterminate": app.indeterminate,
			"message": app.message, "logs": app.logs, "info": app.info, "config": app.cfg,
			"gameDir": app.gameDir, "mc": mcVersion, "crash": app.crash,
			"account": map[string]any{"name": app.account.Name, "signedIn": app.account.Refresh != ""}, "auth": app.auth,
		}
		b, _ := json.Marshal(st)
		app.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.Write(b)
	})
	mux.HandleFunc("/api/config", func(w http.ResponseWriter, r *http.Request) {
		var c Config
		if err := json.NewDecoder(r.Body).Decode(&c); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		if err := app.setConfig(c); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		go app.refreshInfo()
		w.Write([]byte("ok"))
	})
	mux.HandleFunc("/api/play", func(w http.ResponseWriter, r *http.Request) {
		if err := app.startPlay(); err != nil {
			http.Error(w, err.Error(), 409)
			return
		}
		w.Write([]byte("ok"))
	})
	mux.HandleFunc("/api/update", func(w http.ResponseWriter, r *http.Request) {
		if err := app.startUpdate(); err != nil {
			http.Error(w, err.Error(), 409)
			return
		}
		w.Write([]byte("ok"))
	})
	mux.HandleFunc("/api/mods", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(app.listContent())
	})
	mux.HandleFunc("/api/ms/login", func(w http.ResponseWriter, r *http.Request) {
		if err := app.startMSLogin(); err != nil {
			http.Error(w, err.Error(), 409)
			return
		}
		w.Write([]byte("ok"))
	})
	mux.HandleFunc("/api/ms/cancel", func(w http.ResponseWriter, r *http.Request) {
		app.cancelMSLogin()
		w.Write([]byte("ok"))
	})
	mux.HandleFunc("/api/ms/logout", func(w http.ResponseWriter, r *http.Request) {
		app.logoutMS()
		w.Write([]byte("ok"))
	})
	mux.HandleFunc("/api/selfupdate", func(w http.ResponseWriter, r *http.Request) {
		if err := app.startSelfUpdate(); err != nil {
			http.Error(w, err.Error(), 409)
			return
		}
		w.Write([]byte("ok"))
	})
	mux.HandleFunc("/api/install", func(w http.ResponseWriter, r *http.Request) {
		if err := app.installSelf(); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		w.Write([]byte("ok"))
	})
	mux.HandleFunc("/api/recheck", func(w http.ResponseWriter, r *http.Request) {
		go app.refreshInfo()
		w.Write([]byte("ok"))
	})
	mux.HandleFunc("/api/open", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("what") {
		case "extra":
			openFolder(app.extraDir)
		case "mods":
			openFolder(app.modsDir)
		default:
			openFolder(app.gameDir)
		}
		w.Write([]byte("ok"))
	})

	go http.Serve(ln, guard(addr, mux))
	go app.refreshInfo()
	go func() {
		for { // revisa novedades del launcher con la ventana abierta
			time.Sleep(15 * time.Minute)
			app.refreshInfo()
		}
	}()
	if os.Getenv("RTS_NOWINDOW") != "" {
		os.WriteFile(filepath.Join(root, "addr.txt"), []byte(addr), 0o644)
	} else {
		openWindow("http://"+addr, root)
	}
	app.watchdog()
}

// guard: solo acepta peticiones locales legítimas (Host correcto, POST con cabecera propia).
func guard(addr string, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != addr {
			http.Error(w, "forbidden", 403)
			return
		}
		if r.Method == "POST" && r.Header.Get("X-RTS") != "1" {
			http.Error(w, "forbidden", 403)
			return
		}
		h.ServeHTTP(w, r)
	})
}

func openWindow(url, root string) {
	profile := "--user-data-dir=" + filepath.Join(root, "webview")
	args := []string{"--app=" + url, "--window-size=1180,820", profile, "--no-first-run", "--no-default-browser-check",
		"--disable-features=Translate,TranslateUI,msEdgeTranslate,EdgeTranslate,msEdgeShoppingUI,msEdgeSidebar", "--disable-translate", "--lang=es",
		"--disable-extensions", "--disable-sync", "--disable-pinch", "--overscroll-history-navigation=0", "--disable-session-crashed-bubble", "--hide-crash-restore-bubble", "--disable-infobars"}
	var cands []string
	if runtime.GOOS == "windows" {
		var edge, chrome []string
		for _, env := range []string{"ProgramFiles(x86)", "ProgramFiles", "LocalAppData"} {
			if b := os.Getenv(env); b != "" {
				edge = append(edge, filepath.Join(b, `Microsoft\Edge\Application\msedge.exe`))
				chrome = append(chrome, filepath.Join(b, `Google\Chrome\Application\chrome.exe`))
			}
		}
		cands = append(edge, chrome...)
	} else {
		for _, n := range []string{"google-chrome", "chromium", "chromium-browser", "microsoft-edge"} {
			if p, err := exec.LookPath(n); err == nil {
				cands = append(cands, p)
			}
		}
	}
	for _, c := range cands {
		if _, err := os.Stat(c); err != nil {
			continue
		}
		if exec.Command(c, args...).Start() == nil {
			return
		}
	}
	if runtime.GOOS == "windows" {
		exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	} else {
		fmt.Println("Abre en tu navegador:", url)
		exec.Command("xdg-open", url).Start()
	}
}
