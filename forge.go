package main

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	promosURL = "https://files.minecraftforge.net/net/minecraftforge/forge/promotions_slim.json"
	metaURL   = "https://maven.minecraftforge.net/net/minecraftforge/forge/maven-metadata.xml"
)

var forgeVerRe = regexp.MustCompile(`^\d+(\.\d+)+$`)

func forgeIDFor(v string) string { return mcVersion + "-forge-" + v }

func forgeMarker(gameDir, id string) string {
	return filepath.Join(versionDir(gameDir, id), ".rts_ok")
}

// latestForge devuelve la versión de Forge más nueva para 1.20.1 (ej. "47.4.10").
func latestForge() (string, error) {
	best := ""
	var errs []string
	if b, err := httpGetBytes(promosURL, nil); err == nil {
		var p struct {
			Promos map[string]string `json:"promos"`
		}
		if json.Unmarshal(b, &p) == nil {
			if v := p.Promos[mcVersion+"-latest"]; forgeVerRe.MatchString(v) {
				best = v
			}
		}
	} else {
		errs = append(errs, err.Error())
	}
	if b, err := httpGetBytes(metaURL, nil); err == nil {
		var m struct {
			Versions []string `xml:"versioning>versions>version"`
		}
		if xml.Unmarshal(b, &m) == nil {
			for _, s := range m.Versions {
				if !strings.HasPrefix(s, mcVersion+"-") {
					continue
				}
				v := strings.TrimPrefix(s, mcVersion+"-")
				if forgeVerRe.MatchString(v) && (best == "" || cmpVer(v, best) > 0) {
					best = v
				}
			}
		}
	} else {
		errs = append(errs, err.Error())
	}
	if best == "" {
		return "", errors.New("no pude consultar Forge: " + strings.Join(errs, "; "))
	}
	return best, nil
}

func (a *App) forgeInstalled(id string) bool {
	if _, err := os.Stat(forgeMarker(a.gameDir, id)); err != nil {
		return false
	}
	_, err := os.Stat(filepath.Join(versionDir(a.gameDir, id), id+".json"))
	return err == nil
}

// newestInstalledForge devuelve la versión de Forge más nueva ya instalada ("" si no hay).
func (a *App) newestInstalledForge() string {
	entries, err := os.ReadDir(filepath.Join(a.gameDir, "versions"))
	if err != nil {
		return ""
	}
	best := ""
	prefix := mcVersion + "-forge-"
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), prefix) {
			continue
		}
		v := strings.TrimPrefix(e.Name(), prefix)
		if forgeVerRe.MatchString(v) && a.forgeInstalled(e.Name()) && (best == "" || cmpVer(v, best) > 0) {
			best = v
		}
	}
	return best
}

func (a *App) installForge(java, v, id string) error {
	a.setProgress(24, fmt.Sprintf("Descargando Forge %s…", v), false)
	full := mcVersion + "-" + v
	url := fmt.Sprintf("https://maven.minecraftforge.net/net/minecraftforge/forge/%s/forge-%s-installer.jar", full, full)
	inst := filepath.Join(a.root, "cache", "forge-"+v+"-installer.jar")
	if err := downloadFile(url, inst, ""); err != nil {
		return err
	}
	// el instalador exige que exista launcher_profiles.json
	lp := filepath.Join(a.gameDir, "launcher_profiles.json")
	if _, err := os.Stat(lp); err != nil {
		os.WriteFile(lp, []byte(`{"profiles":{},"version":3}`), 0o644)
	}
	a.setProgress(28, "Instalando Forge "+v+"… (puede tardar unos minutos)", true)
	a.logf("Ejecutando el instalador de Forge %s", v)
	cmd := exec.Command(java, "-jar", inst, "--installClient", a.gameDir)
	cmd.Dir = a.root
	hideWindow(cmd)
	w := &lineWriter{fn: func(s string) { a.logf("[forge] %s", s) }}
	cmd.Stdout, cmd.Stderr = w, w
	err := cmd.Run()
	w.Flush()
	if err != nil {
		return fmt.Errorf("falló el instalador de Forge (%v). Mira el registro de abajo", err)
	}
	if _, err := os.Stat(filepath.Join(versionDir(a.gameDir, id), id+".json")); err != nil {
		return fmt.Errorf("el instalador terminó pero no creó la versión %s", id)
	}
	os.WriteFile(forgeMarker(a.gameDir, id), []byte(v), 0o644)
	os.Remove(inst)
	a.logf("Forge %s instalado", v)
	return nil
}

// pinnedForge devuelve la versión de Forge fijada por el usuario ("" = usar la más nueva).
func pinnedForge(cfg Config) string {
	v := strings.TrimSpace(cfg.ForgeVersion)
	v = strings.TrimPrefix(v, mcVersion+"-")
	if forgeVerRe.MatchString(v) {
		return v
	}
	return ""
}

// wantedForge es la versión que se debe usar: la fijada o la más nueva.
func wantedForge(cfg Config) (string, error) {
	if v := pinnedForge(cfg); v != "" {
		return v, nil
	}
	return latestForge()
}
