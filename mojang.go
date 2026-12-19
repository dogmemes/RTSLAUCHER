package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
)

const (
	mcVersion   = "1.20.1"
	manifestURL = "https://piston-meta.mojang.com/mc/game/version_manifest_v2.json"
)

type Artifact struct {
	Path string `json:"path"`
	URL  string `json:"url"`
	SHA1 string `json:"sha1"`
	Size int64  `json:"size"`
}

type OSRule struct {
	Name    string `json:"name"`
	Arch    string `json:"arch"`
	Version string `json:"version"`
}

type Rule struct {
	Action   string          `json:"action"`
	OS       *OSRule         `json:"os"`
	Features map[string]bool `json:"features"`
}

type Library struct {
	Name      string `json:"name"`
	URL       string `json:"url"`
	Downloads *struct {
		Artifact    *Artifact            `json:"artifact"`
		Classifiers map[string]*Artifact `json:"classifiers"`
	} `json:"downloads"`
	Natives map[string]string `json:"natives"`
	Rules   []Rule            `json:"rules"`
	Extract *struct {
		Exclude []string `json:"exclude"`
	} `json:"extract"`
}

type ArgVal struct {
	Values []string
	Rules  []Rule
}

func (a *ArgVal) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		a.Values = []string{s}
		return nil
	}
	var o struct {
		Rules []Rule          `json:"rules"`
		Value json.RawMessage `json:"value"`
	}
	if err := json.Unmarshal(b, &o); err != nil {
		return err
	}
	a.Rules = o.Rules
	var one string
	if json.Unmarshal(o.Value, &one) == nil {
		a.Values = []string{one}
		return nil
	}
	return json.Unmarshal(o.Value, &a.Values)
}

type Arguments struct {
	Game []ArgVal `json:"game"`
	JVM  []ArgVal `json:"jvm"`
}

type VersionJSON struct {
	ID           string     `json:"id"`
	InheritsFrom string     `json:"inheritsFrom"`
	MainClass    string     `json:"mainClass"`
	Arguments    *Arguments `json:"arguments"`
	Libraries    []Library  `json:"libraries"`
	Downloads    struct {
		Client *Artifact `json:"client"`
	} `json:"downloads"`
	AssetIndex struct {
		ID   string `json:"id"`
		SHA1 string `json:"sha1"`
		URL  string `json:"url"`
		Size int64  `json:"size"`
	} `json:"assetIndex"`
	Assets  string `json:"assets"`
	Logging struct {
		Client struct {
			Argument string `json:"argument"`
			File     struct {
				ID   string `json:"id"`
				SHA1 string `json:"sha1"`
				URL  string `json:"url"`
				Size int64  `json:"size"`
			} `json:"file"`
		} `json:"client"`
	} `json:"logging"`

	RootID string `json:"-"` // versión base cuyo .jar se usa
}

func osName() string {
	switch runtime.GOOS {
	case "windows":
		return "windows"
	case "darwin":
		return "osx"
	}
	return "linux"
}

func osArch() string {
	switch runtime.GOARCH {
	case "386":
		return "x86"
	case "arm64":
		return "arm64"
	}
	return "x86_64"
}

func ruleMatches(r Rule) bool {
	if len(r.Features) > 0 {
		return false // ninguna feature opcional (demo, resolución, quickplay) está activa
	}
	if r.OS != nil {
		if r.OS.Name != "" && r.OS.Name != osName() {
			return false
		}
		if r.OS.Arch != "" && r.OS.Arch != osArch() {
			return false
		}
		if r.OS.Version != "" {
			return false
		}
	}
	return true
}

func rulesAllow(rules []Rule) bool {
	if len(rules) == 0 {
		return true
	}
	allowed := false
	for _, r := range rules {
		if ruleMatches(r) {
			allowed = r.Action == "allow"
		}
	}
	return allowed
}

func versionDir(gameDir, id string) string { return filepath.Join(gameDir, "versions", id) }

func readVersionFile(path string) (*VersionJSON, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var v VersionJSON
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &v, nil
}

// loadVersion lee versions/<id>/<id>.json y resuelve inheritsFrom.
func loadVersion(gameDir, id string) (*VersionJSON, error) {
	v, err := readVersionFile(filepath.Join(versionDir(gameDir, id), id+".json"))
	if err != nil {
		return nil, err
	}
	if v.InheritsFrom == "" {
		v.RootID = v.ID
		return v, nil
	}
	p, err := loadVersion(gameDir, v.InheritsFrom)
	if err != nil {
		return nil, err
	}
	m := *p
	m.ID = v.ID
	m.RootID = p.RootID
	if v.MainClass != "" {
		m.MainClass = v.MainClass
	}
	m.Libraries = append(append([]Library{}, v.Libraries...), p.Libraries...)
	args := &Arguments{}
	if p.Arguments != nil {
		args.JVM = append(args.JVM, p.Arguments.JVM...)
		args.Game = append(args.Game, p.Arguments.Game...)
	}
	if v.Arguments != nil {
		args.JVM = append(args.JVM, v.Arguments.JVM...)
		args.Game = append(args.Game, v.Arguments.Game...)
	}
	m.Arguments = args
	if v.AssetIndex.ID != "" {
		m.AssetIndex = v.AssetIndex
	}
	if v.Assets != "" {
		m.Assets = v.Assets
	}
	if v.Downloads.Client != nil {
		m.Downloads.Client = v.Downloads.Client
	}
	return &m, nil
}

func libKey(name string) string {
	name = strings.SplitN(name, "@", 2)[0]
	p := strings.Split(name, ":")
	if len(p) < 2 {
		return name
	}
	k := p[0] + ":" + p[1]
	if len(p) > 3 {
		k += ":" + p[3]
	}
	return k
}

func mavenPath(name string) string {
	ext := "jar"
	if i := strings.Index(name, "@"); i >= 0 {
		ext = name[i+1:]
		name = name[:i]
	}
	p := strings.Split(name, ":")
	if len(p) < 3 {
		return ""
	}
	file := p[1] + "-" + p[2]
	if len(p) > 3 {
		file += "-" + p[3]
	}
	return strings.ReplaceAll(p[0], ".", "/") + "/" + p[1] + "/" + p[2] + "/" + file + "." + ext
}

// activeLibs: librerías que aplican en este SO, sin duplicados (gana la del hijo).
func activeLibs(vj *VersionJSON) []Library {
	seen := map[string]bool{}
	var out []Library
	for _, l := range vj.Libraries {
		if !rulesAllow(l.Rules) {
			continue
		}
		k := libKey(l.Name)
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, l)
	}
	return out
}

// libArtifact devuelve el artefacto principal (path/url/sha1/size) de una librería.
func libArtifact(l Library) *Artifact {
	if l.Downloads != nil && l.Downloads.Artifact != nil {
		return l.Downloads.Artifact
	}
	if l.Downloads != nil && l.Natives != nil {
		return nil
	}
	p := mavenPath(l.Name)
	if p == "" {
		return nil
	}
	base := l.URL
	if base == "" {
		base = "https://libraries.minecraft.net/"
	}
	if !strings.HasSuffix(base, "/") {
		base += "/"
	}
	return &Artifact{Path: p, URL: base + p}
}

type dlItem struct {
	art       *Artifact
	dest      string
	nativeDir string
	exclude   []string
}

func collectLibDownloads(vj *VersionJSON, gameDir, nativesDir string) []dlItem {
	var items []dlItem
	for _, l := range activeLibs(vj) {
		if art := libArtifact(l); art != nil && art.Path != "" {
			items = append(items, dlItem{art: art, dest: filepath.Join(gameDir, "libraries", filepath.FromSlash(art.Path))})
		}
		if l.Natives != nil && l.Downloads != nil {
			if cls, ok := l.Natives[osName()]; ok {
				cls = strings.ReplaceAll(cls, "${arch}", "64")
				if art := l.Downloads.Classifiers[cls]; art != nil {
					it := dlItem{art: art, dest: filepath.Join(gameDir, "libraries", filepath.FromSlash(art.Path)), nativeDir: nativesDir}
					if l.Extract != nil {
						it.exclude = l.Extract.Exclude
					}
					items = append(items, it)
				}
			}
		}
	}
	return items
}

func (a *App) ensureLibraries(vj *VersionJSON, nativesDir string, prog func(float64)) error {
	os.MkdirAll(nativesDir, 0o755)
	items := collectLibDownloads(vj, a.gameDir, nativesDir)
	var done int64
	total := len(items)
	err := parallel(8, total, func(i int) error {
		it := items[i]
		defer func() { prog(float64(atomic.AddInt64(&done, 1)) / float64(total)) }()
		if !fileOK(it.dest, it.art.Size) {
			if it.art.URL == "" {
				return fmt.Errorf("falta la librería %s y no tiene URL (debería generarla el instalador de Forge)", it.art.Path)
			}
			if err := downloadFile(it.art.URL, it.dest, it.art.SHA1); err != nil {
				return err
			}
		}
		if it.nativeDir != "" {
			ex := it.exclude
			return unzip(it.dest, it.nativeDir, func(n string) bool {
				if strings.HasPrefix(n, "META-INF/") {
					return true
				}
				for _, e := range ex {
					if strings.HasPrefix(n, e) {
						return true
					}
				}
				return false
			})
		}
		return nil
	})
	return err
}

func (a *App) ensureAssets(vj *VersionJSON, prog func(float64)) error {
	if vj.AssetIndex.URL == "" {
		return errors.New("el JSON de Minecraft no trae índice de assets")
	}
	idx := filepath.Join(a.gameDir, "assets", "indexes", vj.AssetIndex.ID+".json")
	if !fileOK(idx, vj.AssetIndex.Size) {
		if err := downloadFile(vj.AssetIndex.URL, idx, vj.AssetIndex.SHA1); err != nil {
			return err
		}
	}
	b, err := os.ReadFile(idx)
	if err != nil {
		return err
	}
	var index struct {
		Objects map[string]struct {
			Hash string `json:"hash"`
			Size int64  `json:"size"`
		} `json:"objects"`
	}
	if err := json.Unmarshal(b, &index); err != nil {
		return err
	}
	type obj struct {
		hash string
		size int64
	}
	seen := map[string]bool{}
	var missing []obj
	for _, o := range index.Objects {
		if seen[o.Hash] {
			continue
		}
		seen[o.Hash] = true
		p := filepath.Join(a.gameDir, "assets", "objects", o.Hash[:2], o.Hash)
		if !fileOK(p, o.Size) {
			missing = append(missing, obj{o.Hash, o.Size})
		}
	}
	if len(missing) == 0 {
		prog(1)
		return nil
	}
	a.logf("Descargando %d archivos de sonido y texturas…", len(missing))
	var done int64
	total := len(missing)
	return parallel(16, total, func(i int) error {
		o := missing[i]
		defer func() { prog(float64(atomic.AddInt64(&done, 1)) / float64(total)) }()
		p := filepath.Join(a.gameDir, "assets", "objects", o.hash[:2], o.hash)
		return downloadFile("https://resources.download.minecraft.net/"+o.hash[:2]+"/"+o.hash, p, o.hash)
	})
}

func (a *App) ensureVanilla() (*VersionJSON, error) {
	jp := filepath.Join(versionDir(a.gameDir, mcVersion), mcVersion+".json")
	if _, err := os.Stat(jp); err != nil {
		a.logf("Descargando datos de Minecraft %s…", mcVersion)
		var man struct {
			Versions []struct {
				ID  string `json:"id"`
				URL string `json:"url"`
			} `json:"versions"`
		}
		b, err := httpGetBytes(manifestURL, nil)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(b, &man); err != nil {
			return nil, err
		}
		url := ""
		for _, v := range man.Versions {
			if v.ID == mcVersion {
				url = v.URL
			}
		}
		if url == "" {
			return nil, fmt.Errorf("Mojang no lista la versión %s", mcVersion)
		}
		data, err := httpGetBytes(url, nil)
		if err != nil {
			return nil, err
		}
		os.MkdirAll(filepath.Dir(jp), 0o755)
		if err := os.WriteFile(jp, data, 0o644); err != nil {
			return nil, err
		}
	}
	vj, err := readVersionFile(jp)
	if err != nil {
		return nil, err
	}
	c := vj.Downloads.Client
	if c == nil {
		return nil, errors.New("el JSON de Minecraft no trae el cliente")
	}
	jar := filepath.Join(versionDir(a.gameDir, mcVersion), mcVersion+".jar")
	if !fileOK(jar, c.Size) {
		a.logf("Descargando Minecraft %s…", mcVersion)
		if err := downloadFile(c.URL, jar, c.SHA1); err != nil {
			return nil, err
		}
	}
	return vj, nil
}
