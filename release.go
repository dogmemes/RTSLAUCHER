package main

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type ghAsset struct {
	ID                 int64  `json:"id"`
	Name               string `json:"name"`
	Size               int64  `json:"size"`
	UpdatedAt          string `json:"updated_at"`
	BrowserDownloadURL string `json:"browser_download_url"`
	URL                string `json:"url"`
}

type ghRelease struct {
	TagName string    `json:"tag_name"`
	Name    string    `json:"name"`
	Assets  []ghAsset `json:"assets"`
}

type releaseManifest struct {
	Sig    string   `json:"sig"`
	Tag    string   `json:"tag"`
	Files  []string `json:"files"`  // rutas relativas al juego (mods/x.jar, ...)
	Counts [3]int   `json:"counts"` // mods, shaders, texturas
}

func ghHeaders(cfg Config, req *http.Request) {
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept", "application/vnd.github+json")
	if t := strings.TrimSpace(cfg.Token); t != "" {
		req.Header.Set("Authorization", "Bearer "+t)
	}
}

// fetchLatestRelease devuelve la última release publicada (errNotFound si no hay).
func fetchLatestRelease(cfg Config) (*ghRelease, error) {
	owner, repo, _, err := parseRepo(cfg)
	if err != nil {
		return nil, err
	}
	req, _ := http.NewRequest("GET", fmt.Sprintf("%s/repos/%s/%s/releases/latest", ghAPI, owner, repo), nil)
	ghHeaders(cfg, req)
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	switch resp.StatusCode {
	case 200:
	case 404:
		return nil, fmt.Errorf("%w: el repositorio no tiene releases publicadas", errNotFound)
	case 401:
		return nil, errors.New("GitHub rechazó el token")
	case 403, 429:
		return nil, errors.New("GitHub limitó las consultas; espera un rato o agrega un token en Ajustes")
	default:
		return nil, fmt.Errorf("GitHub respondió HTTP %d", resp.StatusCode)
	}
	var rel ghRelease
	if err := json.Unmarshal(body, &rel); err != nil {
		return nil, err
	}
	return &rel, nil
}

func releaseZips(rel *ghRelease) []ghAsset {
	var out []ghAsset
	for _, a := range rel.Assets {
		if strings.HasSuffix(strings.ToLower(a.Name), ".zip") {
			out = append(out, a)
		}
	}
	return out
}

func releaseSig(rel *ghRelease, zips []ghAsset) string {
	s := rel.TagName
	for _, z := range zips {
		s += fmt.Sprintf("|%d@%s", z.ID, z.UpdatedAt)
	}
	return s
}

// mapEntry traduce una ruta del zip a una ruta dentro del juego (mods/, shaderpacks/, resourcepacks/).
// Acepta una carpeta envoltorio opcional ("RTS/mods/a.jar").
func mapEntry(name string, allowWrapper bool) (string, bool) {
	name = strings.ReplaceAll(name, "\\", "/")
	if strings.HasSuffix(name, "/") {
		return "", false
	}
	var segs []string
	for _, s := range strings.Split(name, "/") {
		if s == "" || s == "." {
			continue
		}
		if s == ".." {
			return "", false
		}
		segs = append(segs, s)
	}
	maxI := 0
	if allowWrapper {
		maxI = 1
	}
	for i := 0; i < len(segs) && i <= maxI; i++ {
		switch strings.ToLower(segs[i]) {
		case "mods", "shaderpacks", "resourcepacks":
			if i+1 < len(segs) {
				return strings.ToLower(segs[i]) + "/" + strings.Join(segs[i+1:], "/"), true
			}
		}
	}
	return "", false
}

func isKnownDir(s string) bool {
	switch strings.ToLower(s) {
	case "mods", "shaderpacks", "resourcepacks":
		return true
	}
	return false
}

// wrapperAllowed: se acepta una carpeta envoltorio solo si es la única carpeta de nivel superior.
func wrapperAllowed(names []string) bool {
	tops := map[string]bool{}
	for _, n := range names {
		segs := strings.Split(strings.ReplaceAll(n, "\\", "/"), "/")
		if len(segs) < 2 || segs[0] == "" || segs[0] == ".." || segs[0] == "." {
			continue
		}
		if isKnownDir(segs[0]) {
			return false
		}
		tops[segs[0]] = true
	}
	return len(tops) == 1
}

func countKind(rel string) int {
	switch {
	case strings.HasPrefix(rel, "mods/"):
		return 0
	case strings.HasPrefix(rel, "shaderpacks/"):
		return 1
	case strings.HasPrefix(rel, "resourcepacks/"):
		return 2
	}
	return -1
}

func (a *App) extractRelease(zipPath string) ([]string, error) {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return nil, fmt.Errorf("el zip de la release está dañado: %w", err)
	}
	defer r.Close()
	base := filepath.Clean(a.gameDir) + string(os.PathSeparator)
	var out []string
	var names []string
	for _, f := range r.File {
		names = append(names, f.Name)
	}
	wrap := wrapperAllowed(names)
	for _, f := range r.File {
		rel, ok := mapEntry(f.Name, wrap)
		if !ok || f.FileInfo().IsDir() {
			continue
		}
		dest := filepath.Join(a.gameDir, filepath.FromSlash(rel))
		if !strings.HasPrefix(dest, base) {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return nil, err
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		tmp := dest + ".part"
		w, err := os.Create(tmp)
		if err != nil {
			rc.Close()
			return nil, err
		}
		_, err = io.Copy(w, rc)
		w.Close()
		rc.Close()
		if err != nil {
			os.Remove(tmp)
			return nil, err
		}
		if err := os.Rename(tmp, dest); err != nil {
			return nil, err
		}
		out = append(out, rel)
	}
	return out, nil
}

var dlClient = &http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, ResponseHeaderTimeout: 60 * time.Second}}

// downloadWithProgress descarga archivos grandes informando el avance (0..1).
func downloadWithProgress(u string, headers map[string]string, dest string, prog func(float64)) error {
	os.MkdirAll(filepath.Dir(dest), 0o755)
	var last error
	for attempt := 1; attempt <= 3; attempt++ {
		last = func() error {
			req, err := http.NewRequest("GET", u, nil)
			if err != nil {
				return err
			}
			req.Header.Set("User-Agent", ua)
			for k, v := range headers {
				req.Header.Set(k, v)
			}
			resp, err := dlClient.Do(req)
			if err != nil {
				return err
			}
			defer resp.Body.Close()
			if resp.StatusCode != 200 {
				return fmt.Errorf("HTTP %d", resp.StatusCode)
			}
			tmp := dest + ".part"
			f, err := os.Create(tmp)
			if err != nil {
				return err
			}
			var done int64
			buf := make([]byte, 256*1024)
			for {
				n, rerr := resp.Body.Read(buf)
				if n > 0 {
					if _, werr := f.Write(buf[:n]); werr != nil {
						f.Close()
						return werr
					}
					done += int64(n)
					if resp.ContentLength > 0 {
						prog(float64(done) / float64(resp.ContentLength))
					}
				}
				if rerr == io.EOF {
					break
				}
				if rerr != nil {
					f.Close()
					os.Remove(tmp)
					return rerr
				}
			}
			f.Close()
			return os.Rename(tmp, dest)
		}()
		if last == nil {
			return nil
		}
		time.Sleep(time.Duration(attempt) * time.Second)
	}
	return last
}

// syncRelease instala el contenido de la última release. used=false si no hay release usable.
func (a *App) syncRelease(cfg Config, man *modsManifest, prog func(float64)) (used bool, err error) {
	rel, err := fetchLatestRelease(cfg)
	if err != nil {
		if errors.Is(err, errNotFound) {
			return false, nil
		}
		if man.Release != nil {
			a.logf("⚠ release: %v — dejo lo que ya hay", err)
			return true, nil
		}
		return false, err
	}
	zips := releaseZips(rel)
	if len(zips) == 0 {
		return false, nil
	}
	sig := releaseSig(rel, zips)
	if m := man.Release; m != nil && m.Sig == sig {
		ok := true
		for _, f := range m.Files {
			if _, e := os.Stat(filepath.Join(a.gameDir, filepath.FromSlash(f))); e != nil {
				ok = false
				break
			}
		}
		if ok {
			a.logf("Release %s al día", rel.TagName)
			prog(1)
			return true, nil
		}
	}
	a.logf("Descargando release %s…", rel.TagName)
	var files []string
	for zi, z := range zips {
		tmp := filepath.Join(a.root, "cache", fmt.Sprintf("release-%d.zip", z.ID))
		u, hdr := z.BrowserDownloadURL, map[string]string(nil)
		if strings.TrimSpace(cfg.Token) != "" && z.URL != "" {
			u, hdr = z.URL, map[string]string{"Accept": "application/octet-stream", "Authorization": "Bearer " + strings.TrimSpace(cfg.Token)}
		}
		lo, hi := float64(zi)/float64(len(zips)), float64(zi+1)/float64(len(zips))
		if err := downloadWithProgress(u, hdr, tmp, func(f float64) { prog((lo + (hi-lo)*f) * 0.9) }); err != nil {
			return true, fmt.Errorf("no pude descargar %s: %w", z.Name, err)
		}
		a.logf("Instalando %s…", z.Name)
		got, err := a.extractRelease(tmp)
		os.Remove(tmp)
		if err != nil {
			return true, err
		}
		if len(got) == 0 {
			a.logf("⚠ %s no tiene carpetas mods/, shaderpacks/ ni resourcepacks/", z.Name)
		}
		files = append(files, got...)
	}
	if len(files) == 0 {
		return true, errors.New("la release no trae las carpetas mods, shaderpacks o resourcepacks dentro del zip")
	}
	keep := map[string]bool{}
	var counts [3]int
	for _, f := range files {
		keep[f] = true
		if k := countKind(f); k >= 0 && !strings.Contains(strings.TrimPrefix(f, strings.SplitN(f, "/", 2)[0]+"/"), "/") {
			counts[k]++
		}
	}
	if man.Release != nil {
		for _, old := range man.Release.Files {
			if !keep[old] {
				os.Remove(filepath.Join(a.gameDir, filepath.FromSlash(old)))
				a.logf("Quitado (ya no está en la release): %s", old)
			}
		}
	}
	man.Release = &releaseManifest{Sig: sig, Tag: rel.TagName, Files: files, Counts: counts}
	a.logf("Release %s instalada: %d mods, %d shaders, %d texturas", rel.TagName, counts[0], counts[1], counts[2])
	prog(1)
	return true, nil
}

func releaseModNames(m *releaseManifest) map[string]bool {
	out := map[string]bool{}
	if m == nil {
		return out
	}
	for _, f := range m.Files {
		if strings.HasPrefix(f, "mods/") && strings.Count(f, "/") == 1 {
			out[strings.TrimPrefix(f, "mods/")] = true
		}
	}
	return out
}
