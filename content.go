package main

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type ContentItem struct {
	Name  string `json:"name"`
	Size  int64  `json:"size"`
	Extra bool   `json:"extra"`
}

type ContentList struct {
	Mods    []ContentItem `json:"mods"`
	Shaders []ContentItem `json:"shaders"`
	Res     []ContentItem `json:"res"`
}

func listDir(dir, ext string, extras map[string]bool) []ContentItem {
	out := []ContentItem{}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ext) {
			continue
		}
		st, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, ContentItem{Name: e.Name(), Size: st.Size(), Extra: extras[e.Name()]})
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}

// listContent devuelve lo que hay instalado ahora mismo en la carpeta del juego.
func (a *App) listContent() ContentList {
	man := a.loadManifest()
	ex := map[string]bool{}
	for _, n := range man.Extras {
		ex[n] = true
	}
	// también cuenta como extra lo que está en MODSEXTRA
	if es, err := os.ReadDir(a.extraDir); err == nil {
		for _, e := range es {
			ex[e.Name()] = true
		}
	}
	return ContentList{
		Mods:    listDir(a.modsDir, ".jar", ex),
		Shaders: listDir(filepath.Join(a.gameDir, "shaderpacks"), ".zip", nil),
		Res:     listDir(filepath.Join(a.gameDir, "resourcepacks"), ".zip", nil),
	}
}
