package main

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Versión de este launcher. Se puede fijar al compilar:
//
//	go build -ldflags "-X main.appVersion=1.2.0"
var appVersion = "1.1.0"

const installName = "RTS Launcher.exe"

func installDir() string {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		h, _ := os.UserHomeDir()
		base = filepath.Join(h, ".local", "share")
	}
	return filepath.Join(base, "Programs", "RTS Launcher")
}

func selfPath() string {
	p, err := os.Executable()
	if err != nil {
		return ""
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	return p
}

func isInstalled() bool {
	p := selfPath()
	return p != "" && strings.EqualFold(filepath.Clean(filepath.Dir(p)), filepath.Clean(installDir()))
}

func cleanVer(v string) string {
	return strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(v), "v"), "V")
}

// checkLauncherUpdate mira la última release del repositorio del launcher.
// Devuelve la versión nueva y el .exe a descargar (vacío si no hay nada nuevo).
func checkLauncherUpdate(cfg Config, current string) (string, *ghAsset, error) {
	v1, a1, e1 := checkLauncherRelease(cfg, current)
	v2, a2, e2 := checkLauncherFile(cfg, current)
	switch {
	case v1 != "" && (v2 == "" || cmpVer(v1, v2) >= 0):
		return v1, a1, nil
	case v2 != "":
		return v2, a2, nil
	}
	if e1 != nil {
		return "", nil, e1
	}
	return "", nil, e2
}

func checkLauncherRelease(cfg Config, current string) (string, *ghAsset, error) {
	repo := strings.TrimSpace(cfg.LauncherRepo)
	if repo == "" {
		return "", nil, nil
	}
	c := cfg
	c.Repo, c.Branch = repo, ""
	rel, err := fetchLatestRelease(c)
	if err != nil {
		if errors.Is(err, errNotFound) {
			return "", nil, nil // todavía no hay releases
		}
		return "", nil, err
	}
	if cmpVer(cleanVer(rel.TagName), cleanVer(current)) <= 0 {
		return "", nil, nil
	}
	var best *ghAsset
	for i := range rel.Assets {
		n := strings.ToLower(rel.Assets[i].Name)
		if !strings.HasSuffix(n, ".exe") {
			continue
		}
		if best == nil || strings.Contains(n, "launcher") {
			best = &rel.Assets[i]
		}
	}
	if best == nil {
		return "", nil, errors.New("la release " + rel.TagName + " no trae un .exe")
	}
	return cleanVer(rel.TagName), best, nil
}

// swapExe reemplaza exe por newFile. En Windows un .exe en uso no se puede borrar,
// pero sí renombrar, así que el viejo pasa a .old.
func swapExe(exe, newFile string) error {
	old := exe + ".old"
	os.Remove(old)
	if err := os.Rename(exe, old); err != nil {
		return err
	}
	if err := os.Rename(newFile, exe); err != nil {
		os.Rename(old, exe)
		return err
	}
	return nil
}

func cleanupOld() {
	if p := selfPath(); p != "" {
		os.Remove(p + ".old")
	}
}

func relaunch(exe string) {
	c := exec.Command(exe)
	c.Dir = filepath.Dir(exe)
	hideWindow(c)
	c.Start()
	os.Exit(0)
}

// startSelfUpdate descarga la versión nueva del launcher, se reemplaza y se reabre.
func (a *App) startSelfUpdate() error {
	a.mu.Lock()
	if a.phase == "working" || a.gameRunning {
		a.mu.Unlock()
		return errors.New("ya hay una operación en curso")
	}
	asset, ver := a.selfAsset, a.info.LauncherLatest
	if asset == nil {
		a.mu.Unlock()
		return errors.New("no hay una versión nueva del launcher")
	}
	a.phase, a.progress, a.indeterminate, a.message = "working", 0, false, "Descargando launcher "+ver+"…"
	a.selfBusy = true
	a.mu.Unlock()
	cfg := a.getConfig()
	go func() {
		err := func() error {
			exe := selfPath()
			if exe == "" {
				return errors.New("no encuentro el .exe del launcher")
			}
			tmp := exe + ".new"
			u, hdr := asset.BrowserDownloadURL, map[string]string(nil)
			if strings.Contains(asset.URL, "/contents/") {
				u, hdr = asset.URL, map[string]string{"Accept": "application/vnd.github.raw+json"}
				if t := strings.TrimSpace(cfg.Token); t != "" {
					hdr["Authorization"] = "Bearer " + t
				}
			} else if strings.TrimSpace(cfg.Token) != "" && asset.URL != "" {
				u, hdr = asset.URL, map[string]string{"Accept": "application/octet-stream", "Authorization": "Bearer " + strings.TrimSpace(cfg.Token)}
			}
			a.logf("Descargando launcher %s…", ver)
			if err := downloadWithProgress(u, hdr, tmp, func(f float64) {
				a.mu.Lock()
				a.progress = f * 100
				a.mu.Unlock()
			}); err != nil {
				os.Remove(tmp)
				return fmt.Errorf("no pude descargar el launcher: %w", err)
			}
			if fi, err := os.Stat(tmp); err != nil || fi.Size() < 1<<20 {
				os.Remove(tmp)
				return errors.New("el archivo descargado no parece un launcher válido")
			}
			if err := swapExe(exe, tmp); err != nil {
				os.Remove(tmp)
				return fmt.Errorf("no pude reemplazar el launcher: %w", err)
			}
			a.logf("Launcher actualizado a %s, reiniciando…", ver)
			if os.Getenv("RTS_NOWINDOW") == "" {
				relaunch(exe)
			}
			return nil
		}()
		a.mu.Lock()
		a.selfBusy = false
		if err != nil {
			a.phase, a.message = "error", err.Error()
		} else {
			a.phase, a.message = "idle", "Launcher actualizado"
		}
		a.mu.Unlock()
		if err != nil {
			a.logf("✖ %v", err)
		}
	}()
	return nil
}

// installSelf copia el launcher a una carpeta fija, crea accesos directos y lo abre desde ahí.
func (a *App) installSelf() error {
	if runtime.GOOS != "windows" && os.Getenv("RTS_TESTINSTALL") == "" {
		return errors.New("la instalación solo está disponible en Windows")
	}
	src := selfPath()
	if src == "" {
		return errors.New("no encuentro el .exe del launcher")
	}
	dir := installDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	dst := filepath.Join(dir, installName)
	if !strings.EqualFold(src, dst) {
		in, err := os.Open(src)
		if err != nil {
			return err
		}
		defer in.Close()
		tmp := dst + ".tmp"
		out, err := os.Create(tmp)
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			out.Close()
			return err
		}
		out.Close()
		os.Remove(dst + ".old")
		if _, err := os.Stat(dst); err == nil {
			os.Rename(dst, dst+".old")
		}
		if err := os.Rename(tmp, dst); err != nil {
			return err
		}
	}
	if runtime.GOOS == "windows" {
		script := `$w=New-Object -ComObject WScript.Shell;` +
			`foreach($d in @([Environment]::GetFolderPath('Desktop'),[Environment]::GetFolderPath('Programs'))){` +
			`$s=$w.CreateShortcut((Join-Path $d 'RTS Launcher.lnk'));$s.TargetPath=$env:RTS_EXE;$s.WorkingDirectory=$env:RTS_DIR;$s.IconLocation=$env:RTS_EXE;$s.Save()}`
		c := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", script)
		c.Env = append(os.Environ(), "RTS_EXE="+dst, "RTS_DIR="+dir)
		hideWindow(c)
		if out, err := c.CombinedOutput(); err != nil {
			a.logf("No pude crear los accesos directos: %v %s", err, strings.TrimSpace(string(out)))
		}
	}
	a.logf("Launcher instalado en %s", dst)
	if os.Getenv("RTS_NOWINDOW") == "" {
		go func() { time.Sleep(600 * time.Millisecond); relaunch(dst) }()
	}
	return nil
}

// checkLauncherFile mira latest/version.txt y latest/RTS Launcher.exe en el repositorio
// (sirve cuando no hay releases: basta con subir esos dos archivos).
func checkLauncherFile(cfg Config, current string) (string, *ghAsset, error) {
	repo := strings.TrimSpace(cfg.LauncherRepo)
	if repo == "" {
		return "", nil, nil
	}
	c := cfg
	c.Repo, c.Branch = repo, ""
	owner, name, _, err := parseRepo(c)
	if err != nil {
		return "", nil, err
	}
	base := fmt.Sprintf("%s/repos/%s/%s/contents/latest/", ghAPI, owner, name)
	req, _ := http.NewRequest("GET", base+"version.txt", nil)
	ghHeaders(cfg, req)
	req.Header.Set("Accept", "application/vnd.github.raw+json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return "", nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 404 {
		return "", nil, nil
	}
	if resp.StatusCode != 200 {
		return "", nil, fmt.Errorf("GitHub respondió HTTP %d", resp.StatusCode)
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
	ver := cleanVer(strings.TrimSpace(string(b)))
	if ver == "" || cmpVer(ver, cleanVer(current)) <= 0 {
		return "", nil, nil
	}
	return ver, &ghAsset{Name: installName, URL: base + url.PathEscape(installName)}, nil
}
