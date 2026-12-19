package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
)

var ghAPI = "https://api.github.com"

type ghItem struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	SHA         string `json:"sha"`
	Size        int64  `json:"size"`
	DownloadURL string `json:"download_url"`
}

type modsManifest struct {
	Targets map[string]map[string]string `json:"targets"` // carpeta -> nombre -> sha git
	Extras  []string                     `json:"extras"`  // jars copiados desde MODSEXTRA
	Release *releaseManifest             `json:"release"`
}

var errNotFound = errors.New("no encontrado")

func (a *App) manifestPath() string { return filepath.Join(a.gameDir, ".rts", "mods_manifest.json") }

func (a *App) loadManifest() modsManifest {
	m := modsManifest{}
	if b, err := os.ReadFile(a.manifestPath()); err == nil {
		json.Unmarshal(b, &m)
	}
	if m.Targets == nil {
		m.Targets = map[string]map[string]string{}
	}
	return m
}

func (a *App) saveManifest(m modsManifest) {
	os.MkdirAll(filepath.Dir(a.manifestPath()), 0o755)
	b, _ := json.MarshalIndent(m, "", "  ")
	os.WriteFile(a.manifestPath(), b, 0o644)
}

// target = una carpeta del repo que se espeja en una carpeta del juego.
type target struct {
	key, label, repoPath, localDir string
	exts                           []string
	required                       bool
}

func (a *App) targets(cfg Config) []target {
	ts := []target{{"mods", "mods", cfg.ModsPath, a.modsDir, []string{".jar"}, true}}
	if p := strings.Trim(strings.TrimSpace(cfg.ShadersPath), "/"); p != "" {
		ts = append(ts, target{"shaderpacks", "shaders", p, filepath.Join(a.gameDir, "shaderpacks"), []string{".zip"}, false})
	}
	if p := strings.Trim(strings.TrimSpace(cfg.ResPath), "/"); p != "" {
		ts = append(ts, target{"resourcepacks", "texturas", p, filepath.Join(a.gameDir, "resourcepacks"), []string{".zip"}, false})
	}
	return ts
}

// parseRepo acepta "dueño/repo" o una URL de GitHub (incluso con /tree/rama).
func parseRepo(cfg Config) (owner, repo, branch string, err error) {
	s := strings.TrimSpace(cfg.Repo)
	for _, p := range []string{"https://github.com/", "http://github.com/", "github.com/", "www.github.com/"} {
		s = strings.TrimPrefix(s, p)
	}
	s = strings.TrimSuffix(strings.Trim(s, "/"), ".git")
	parts := strings.Split(s, "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return "", "", "", errors.New("el repositorio debe ser 'usuario/repositorio' o la URL de GitHub")
	}
	owner, repo = parts[0], strings.TrimSuffix(parts[1], ".git")
	branch = strings.TrimSpace(cfg.Branch)
	if branch == "" && len(parts) >= 4 && parts[2] == "tree" {
		branch = strings.Join(parts[3:], "/")
	}
	return
}

func escapePath(p string) string {
	segs := strings.Split(p, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return strings.Join(segs, "/")
}

// listRepoFiles lista los archivos (con esas extensiones) de una carpeta del repositorio.
func listRepoFiles(cfg Config, path string, exts []string) ([]ghItem, error) {
	owner, repo, branch, err := parseRepo(cfg)
	if err != nil {
		return nil, err
	}
	p := strings.Trim(strings.TrimSpace(path), "/")
	u := fmt.Sprintf("%s/repos/%s/%s/contents", ghAPI, owner, repo)
	if p != "" {
		u += "/" + escapePath(p)
	}
	if branch != "" {
		u += "?ref=" + url.QueryEscape(branch)
	}
	req, _ := http.NewRequest("GET", u, nil)
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept", "application/vnd.github+json")
	if t := strings.TrimSpace(cfg.Token); t != "" {
		req.Header.Set("Authorization", "Bearer "+t)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	switch resp.StatusCode {
	case 200:
	case 404:
		return nil, fmt.Errorf("%w: no encuentro %s/%s (carpeta '%s'). Revisa el nombre, la rama o agrega un token si es privado", errNotFound, owner, repo, p)
	case 401:
		return nil, errors.New("GitHub rechazó el token")
	case 403, 429:
		return nil, errors.New("GitHub limitó las consultas; espera un rato o agrega un token en Ajustes")
	default:
		return nil, fmt.Errorf("GitHub respondió HTTP %d", resp.StatusCode)
	}
	var items []ghItem
	if err := json.Unmarshal(body, &items); err != nil {
		return nil, fmt.Errorf("'%s' no es una carpeta en el repositorio", p)
	}
	var files []ghItem
	for _, it := range items {
		if it.Type != "file" || filepath.Base(it.Name) != it.Name || it.DownloadURL == "" {
			continue
		}
		low := strings.ToLower(it.Name)
		for _, e := range exts {
			if strings.HasSuffix(low, e) {
				files = append(files, it)
				break
			}
		}
	}
	return files, nil
}

func countJars(dir string) int {
	n := 0
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".jar") {
			n++
		}
	}
	return n
}

func namesOf(m map[string]string) map[string]bool {
	out := map[string]bool{}
	for n := range m {
		out[n] = true
	}
	return out
}

// needsSync dice si lo local difiere de lo remoto para ese target.
func (a *App) needsSync(t target, remote []ghItem, man modsManifest) bool {
	have := man.Targets[t.key]
	for _, it := range remote {
		if have[it.Name] != it.SHA || !fileOK(filepath.Join(t.localDir, it.Name), 0) {
			return true
		}
	}
	for n := range have {
		found := false
		for _, it := range remote {
			if it.Name == n {
				found = true
				break
			}
		}
		if !found {
			return true
		}
	}
	return false
}

// syncTarget espeja una carpeta del repo en su carpeta local. Devuelve los nombres que vienen del repo.
func (a *App) syncTarget(cfg Config, t target, man *modsManifest, prog func(float64)) (map[string]bool, error) {
	os.MkdirAll(t.localDir, 0o755)
	old := man.Targets[t.key]
	remote, err := listRepoFiles(cfg, t.repoPath, t.exts)
	if err != nil {
		if errors.Is(err, errNotFound) && !t.required {
			a.logf("El repositorio no tiene carpeta '%s' (%s): la omito", t.repoPath, t.label)
			return namesOf(old), nil
		}
		if len(old) > 0 || !t.required {
			a.logf("⚠ %s: %v — dejo lo que ya hay", t.label, err)
			return namesOf(old), nil
		}
		return nil, err
	}
	newFiles := map[string]string{}
	var todo []ghItem
	for _, it := range remote {
		newFiles[it.Name] = it.SHA
		if old[it.Name] != it.SHA || !fileOK(filepath.Join(t.localDir, it.Name), 0) {
			todo = append(todo, it)
		}
	}
	for n := range old {
		if _, still := newFiles[n]; !still {
			os.Remove(filepath.Join(t.localDir, n))
			a.logf("Quitado (ya no está en el repo): %s", n)
		}
	}
	if len(todo) == 0 {
		a.logf("%s al día (%d del repositorio)", strings.ToUpper(t.label[:1])+t.label[1:], len(remote))
		prog(1)
	} else {
		a.logf("Descargando %d archivo(s) de %s…", len(todo), t.label)
		var done int64
		err := parallel(4, len(todo), func(i int) error {
			it := todo[i]
			defer func() { prog(float64(atomic.AddInt64(&done, 1)) / float64(len(todo))) }()
			if err := downloadFile(it.DownloadURL, filepath.Join(t.localDir, it.Name), ""); err != nil {
				return err
			}
			a.logf("  ↓ %s", it.Name)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	man.Targets[t.key] = newFiles
	return namesOf(newFiles), nil
}

// syncMods deja en mods/ los jars del repo + los de MODSEXTRA, y sincroniza shaders y texturas.
func (a *App) syncMods(cfg Config, prog func(float64)) error {
	os.MkdirAll(a.modsDir, 0o755)
	os.MkdirAll(a.extraDir, 0o755)
	man := a.loadManifest()
	repoNames := namesOf(man.Targets["mods"])

	if strings.TrimSpace(cfg.Repo) == "" {
		a.logf("No hay repositorio configurado (Ajustes → Repositorio)")
	} else {
		usedRelease := false
		if cfg.Source != "folders" {
			used, err := a.syncRelease(cfg, &man, func(f float64) { prog(f * 0.9) })
			if err != nil {
				a.saveManifest(man)
				return err
			}
			if !used && cfg.Source == "release" {
				return errors.New("el repositorio no tiene una release con un .zip (Ajustes → Fuente del contenido)")
			}
			if used {
				usedRelease = true
				repoNames = releaseModNames(man.Release)
			}
		}
		if !usedRelease {
			ts := a.targets(cfg)
			for i, t := range ts {
				lo, hi := float64(i)/float64(len(ts)), float64(i+1)/float64(len(ts))
				names, err := a.syncTarget(cfg, t, &man, func(f float64) { prog(lo + (hi-lo)*f) })
				if err != nil {
					a.saveManifest(man)
					return err
				}
				if t.key == "mods" {
					repoNames = names
				}
			}
		}
	}

	// MODSEXTRA: quitar los copiados antes y copiar los actuales
	for _, n := range man.Extras {
		if !repoNames[n] {
			os.Remove(filepath.Join(a.modsDir, n))
		}
	}
	man.Extras = nil
	entries, _ := os.ReadDir(a.extraDir)
	extras := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".jar") {
			continue
		}
		if repoNames[e.Name()] {
			a.logf("MODSEXTRA: %s ya viene del repositorio, lo omito", e.Name())
			continue
		}
		if err := copyFile(filepath.Join(a.extraDir, e.Name()), filepath.Join(a.modsDir, e.Name())); err != nil {
			return fmt.Errorf("no pude copiar %s desde MODSEXTRA: %w", e.Name(), err)
		}
		man.Extras = append(man.Extras, e.Name())
		extras++
	}
	if extras > 0 {
		a.logf("MODSEXTRA: %d mod(s) extra añadidos", extras)
	}
	a.saveManifest(man)
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".part"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	out.Close()
	return os.Rename(tmp, dst)
}
