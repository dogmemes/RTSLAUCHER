package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
)

type Config struct {
	Username     string `json:"username"`
	RamMB        int    `json:"ramMB"`
	Repo         string `json:"repo"`
	Branch       string `json:"branch"`
	ModsPath     string `json:"modsPath"`
	ShadersPath  string `json:"shadersPath"`
	ResPath      string `json:"resPath"`
	Token        string `json:"token"`
	JavaPath     string `json:"javaPath"`
	AuthMode     string `json:"authMode"` // offline | microsoft
	MSClientID   string `json:"msClientId"`
	Source       string `json:"source"`       // auto | release | folders
	ForgeVersion string `json:"forgeVersion"` // vacío = la más nueva
	AutoUpdate   bool   `json:"autoUpdate"`   // actualizar el launcher solo cuando hay versión nueva
	ServerSeeded bool   `json:"serverSeeded"` // ya se añadió el servidor RTS a la lista
	LauncherRepo string `json:"launcherRepo"` // repo de GitHub con las releases del launcher
}

func defaultConfig() Config {
	return Config{AuthMode: "offline", Source: "auto", AutoUpdate: true, Username: "Jugador", RamMB: 8192, Repo: "dogmemes/RTS", LauncherRepo: "dogmemes/RTSLAUCHER", ModsPath: "mods", ShadersPath: "shaderpacks", ResPath: "resourcepacks"}
}

func loadConfig(root string) Config {
	cfg := defaultConfig()
	if b, err := os.ReadFile(filepath.Join(root, "launcher.json")); err == nil {
		json.Unmarshal(b, &cfg)
	}
	if cfg.RamMB < 1024 {
		cfg.RamMB = 1024
	}
	return cfg
}

func saveConfig(root string, cfg Config) error {
	b, _ := json.MarshalIndent(cfg, "", "  ")
	return os.WriteFile(filepath.Join(root, "launcher.json"), b, 0o600)
}

var userRe = regexp.MustCompile(`^[A-Za-z0-9_]{3,16}$`)

func validUser(u string) bool { return userRe.MatchString(u) }
