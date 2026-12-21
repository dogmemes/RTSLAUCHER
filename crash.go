package main

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

type Suspect struct {
	ID   string `json:"id"`   // id del mod según el log
	File string `json:"file"` // jar probable en la carpeta mods
	Why  string `json:"why"`  // por qué se sospecha
}

type CrashInfo struct {
	Hint     string    `json:"hint"`
	Suspects []Suspect `json:"suspects"`
}

var (
	reMixinCfg  = regexp.MustCompile(`in ([A-Za-z0-9_\-\.]+?)\.mixins?(?:\.[A-Za-z0-9_\-]+)?\.json`)
	reModID     = regexp.MustCompile(`(?i)Mod ?ID: '?([a-z][a-z0-9_]{1,63})'?`)
	reFrame     = regexp.MustCompile(`(?:TRANSFORMER|LAYER PLUGIN|SERVICE|PLUGIN)/([a-z][a-z0-9_]+)@`)
	reSuspected = regexp.MustCompile(`\(([a-z][a-z0-9_]+)\), Version`)
	reMissing   = regexp.MustCompile(`Mod ID: '([a-z][a-z0-9_]+)', Requested by: '([a-z][a-z0-9_]+)'`)
	reApplyFail = regexp.MustCompile(`([a-z0-9_\-]+)\.mixins?(?:\.[a-z0-9_\-]+)?\.json`)
	reMergedBy  = regexp.MustCompile(`merged by (?:[a-z0-9_]+\.)+([a-z0-9_]+)\.mixin\.`)
	norm        = regexp.MustCompile(`[^a-z0-9]`)
)

var skipIDs = map[string]bool{"minecraft": true, "forge": true, "mixin": true, "cpw": true, "fml": true, "securejarhandler": true,
	"modlauncher": true, "bootstraplauncher": true, "java": true, "javafmllanguage": true, "lowcodelanguage": true, "mclanguage": true, "fmlcore": true,
	"org": true, "com": true, "net": true, "sun": true, "jdk": true, "base": true}

// analyzeCrash busca en los logs los mods más probables de haber causado el cierre.
func (a *App) analyzeCrash(lines []string) []Suspect {
	score := map[string]int{}
	why := map[string]string{}
	add := func(id string, pts int, w string) {
		id = strings.ToLower(id)
		if id == "" || skipIDs[id] {
			return
		}
		score[id] += pts
		if why[id] == "" || pts >= 5 {
			why[id] = w
		}
	}
	inTrace := false
	traceLines := 0
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if m := reMixinCfg.FindStringSubmatch(t); m != nil && strings.Contains(t, "injection") {
			add(m[1], 8, "falló un mixin suyo")
		}
		if strings.Contains(t, "Mixin apply failed") || strings.Contains(t, "FAILED during APPLY") {
			if m := reApplyFail.FindStringSubmatch(t); m != nil {
				add(m[1], 9, "su mixin chocó con otro mod")
			}
			if m := reMergedBy.FindStringSubmatch(t); m != nil {
				add(m[1], 8, "choca con el mixin de otro mod")
			}
		}
		if strings.Contains(t, "Failed to create mod instance") {
			if m := reModID.FindStringSubmatch(t); m != nil {
				add(m[1], 9, "no pudo crear su instancia")
			}
		}
		if m := reMissing.FindStringSubmatch(t); m != nil {
			add(m[2], 7, "pide un mod que falta ("+m[1]+")")
			add(m[1], 2, "falta y otro mod lo necesita")
		}
		if strings.Contains(t, "Suspected Mod") {
			for j := i + 1; j < len(lines) && j < i+6; j++ {
				if m := reSuspected.FindStringSubmatch(lines[j]); m != nil {
					add(m[1], 9, "sospechoso según el crash-report")
				}
			}
		}
		if strings.Contains(t, "Caused by:") || strings.Contains(t, "Exception in thread") {
			inTrace, traceLines = true, 0
		}
		if inTrace {
			traceLines++
			if m := reFrame.FindStringSubmatch(t); m != nil {
				add(m[1], 1, "aparece en el error")
			}
			if traceLines > 60 {
				inTrace = false
			}
		}
	}
	type kv struct {
		id string
		n  int
	}
	var all []kv
	for id, n := range score {
		all = append(all, kv{id, n})
	}
	sort.Slice(all, func(i, j int) bool { return all[i].n > all[j].n })

	jars := []string{}
	if es, err := os.ReadDir(a.modsDir); err == nil {
		for _, e := range es {
			if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".jar") {
				jars = append(jars, e.Name())
			}
		}
	}
	var out []Suspect
	for _, k := range all {
		if len(out) >= 4 {
			break
		}
		if k.n < 2 && len(out) > 0 {
			break
		}
		s := Suspect{ID: k.id, Why: why[k.id]}
		nid := norm.ReplaceAllString(k.id, "")
		for _, j := range jars {
			if strings.Contains(norm.ReplaceAllString(strings.ToLower(j), ""), nid) {
				s.File = j
				break
			}
		}
		out = append(out, s)
	}
	return out
}

func readLogLines(paths ...string) []string {
	var lines []string
	for _, p := range paths {
		if b, err := os.ReadFile(p); err == nil {
			lines = append(lines, strings.Split(strings.ReplaceAll(string(b), "\r", ""), "\n")...)
		}
	}
	return lines
}

func newestCrashReport(gameDir string) string {
	dir := filepath.Join(gameDir, "crash-reports")
	es, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	best, bestT := "", int64(0)
	for _, e := range es {
		if i, err := e.Info(); err == nil && i.ModTime().Unix() >= bestT {
			best, bestT = filepath.Join(dir, e.Name()), i.ModTime().Unix()
		}
	}
	return best
}
