package main

import (
	"crypto/md5"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

type Info struct {
	ForgeInstalled string `json:"forgeInstalled"`
	ForgeLatest    string `json:"forgeLatest"`
	ForgeStatus    string `json:"forgeStatus"` // ok | update | missing | error
	ModsStatus     string `json:"modsStatus"`  // ok | update | none | error
	ModsNote       string `json:"modsNote"`
	Source         string `json:"source"` // release | folders
	ReleaseTag     string `json:"releaseTag"`
	ModsCount      int    `json:"modsCount"`
	RemoteCount    int    `json:"remoteCount"`
	RemoteShaders  int    `json:"remoteShaders"`
	RemoteRes      int    `json:"remoteRes"`
	ExtraCount     int    `json:"extraCount"`
	JavaReady      bool   `json:"javaReady"`
	Checking       bool   `json:"checking"`
	LauncherVer    string `json:"launcherVer"`
	LauncherLatest string `json:"launcherLatest"`
	LauncherNote   string `json:"launcherNote"`
	Installed      bool   `json:"installed"`
}

type App struct {
	root, gameDir, modsDir, extraDir string

	mu            sync.Mutex
	cfg           Config
	phase         string // idle | working | playing | error
	progress      float64
	indeterminate bool
	message       string
	logs          []string
	info          Info
	lastPing      time.Time
	gameRunning   bool
	account       Account
	auth          authInfo
	authCancel    func()
	crash         *CrashInfo
	selfAsset     *ghAsset
	selfBusy      bool
	selfTried     string
}

func newApp(root string) *App {
	a := &App{root: root, phase: "idle", message: "Listo para jugar", lastPing: time.Now().Add(40 * time.Second)}
	a.gameDir = filepath.Join(root, "minecraft")
	a.modsDir = filepath.Join(a.gameDir, "mods")
	a.extraDir = filepath.Join(a.gameDir, "MODSEXTRA")
	os.MkdirAll(a.modsDir, 0o755)
	os.MkdirAll(a.extraDir, 0o755)
	readme := filepath.Join(a.extraDir, "LEEME.txt")
	if _, err := os.Stat(readme); err != nil {
		os.WriteFile(readme, []byte("Pon aquí los .jar de mods extra (Forge 1.20.1).\r\nCada vez que juegues, el launcher los copia a la carpeta mods junto con los del repositorio.\r\nSi borras un .jar de aquí, también se quita del juego.\r\n"), 0o644)
	}
	a.cfg = loadConfig(root)
	a.account = a.loadAccount()
	a.info.ModsStatus = "none"
	a.seedServer()
	return a
}

func (a *App) logf(format string, args ...any) {
	line := time.Now().Format("15:04:05") + "  " + fmt.Sprintf(format, args...)
	a.mu.Lock()
	a.logs = append(a.logs, line)
	if len(a.logs) > 500 {
		a.logs = a.logs[len(a.logs)-500:]
	}
	a.mu.Unlock()
	if f, err := os.OpenFile(filepath.Join(a.root, "launcher.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
		f.WriteString(line + "\n")
		f.Close()
	}
}

func (a *App) setProgress(p float64, msg string, indeterminate bool) {
	a.mu.Lock()
	a.progress, a.message, a.indeterminate = p, msg, indeterminate
	a.mu.Unlock()
}

// rng devuelve un callback que mapea 0..1 al rango [lo,hi] de progreso.
func (a *App) rng(lo, hi float64, msg string) func(float64) {
	return func(f float64) { a.setProgress(lo+(hi-lo)*f, msg, false) }
}

func (a *App) getConfig() Config {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg
}

func (a *App) setConfig(c Config) error {
	c.Username = strings.TrimSpace(c.Username)
	c.Repo = strings.TrimSpace(c.Repo)
	if c.RamMB < 1024 {
		c.RamMB = 1024
	}
	if c.RamMB > 65536 {
		c.RamMB = 65536
	}
	a.mu.Lock()
	a.cfg = c
	a.mu.Unlock()
	return saveConfig(a.root, c)
}

func (a *App) touch() {
	a.mu.Lock()
	a.lastPing = time.Now()
	a.mu.Unlock()
}

// watchdog cierra el launcher cuando se cierra la ventana (y el juego no corre).
func (a *App) watchdog() {
	for {
		time.Sleep(2 * time.Second)
		a.mu.Lock()
		idle := time.Since(a.lastPing) > 12*time.Second && !a.gameRunning && a.phase != "working"
		a.mu.Unlock()
		if idle {
			os.Exit(0)
		}
	}
}

func (a *App) refreshInfo() {
	a.mu.Lock()
	if a.info.Checking {
		a.mu.Unlock()
		return
	}
	a.info.Checking = true
	a.mu.Unlock()

	cfg := a.getConfig()
	var in Info
	in.JavaReady = a.javaReady(cfg)
	in.ModsCount = countJars(a.modsDir)
	in.ExtraCount = countJars(a.extraDir)
	in.ForgeInstalled = a.newestInstalledForge()
	if pin := pinnedForge(cfg); pin != "" {
		in.ForgeInstalled = ""
		if a.forgeInstalled(forgeIDFor(pin)) {
			in.ForgeInstalled = pin
		}
	}

	latest, err := wantedForge(cfg)
	switch {
	case err != nil:
		in.ForgeStatus = "error"
	default:
		in.ForgeLatest = latest
		switch {
		case in.ForgeInstalled == "":
			in.ForgeStatus = "missing"
		case cmpVer(latest, in.ForgeInstalled) > 0:
			in.ForgeStatus = "update"
		default:
			in.ForgeStatus = "ok"
		}
	}

	if strings.TrimSpace(cfg.Repo) == "" {
		in.ModsStatus = "none"
	} else {
		man := a.loadManifest()
		in.ModsStatus = "ok"
		handled := false
		if cfg.Source != "folders" {
			rel, err := fetchLatestRelease(cfg)
			if err == nil {
				if zips := releaseZips(rel); len(zips) > 0 {
					handled = true
					in.Source, in.ReleaseTag = "release", rel.TagName
					if man.Release != nil && man.Release.Sig == releaseSig(rel, zips) {
						in.RemoteCount, in.RemoteShaders, in.RemoteRes = man.Release.Counts[0], man.Release.Counts[1], man.Release.Counts[2]
					} else {
						in.ModsStatus = "update"
						in.RemoteCount, in.RemoteShaders, in.RemoteRes = -1, -1, -1
					}
				}
			} else if !errors.Is(err, errNotFound) && cfg.Source == "release" {
				in.ModsStatus, in.ModsNote = "error", err.Error()
				handled = true
			}
		}
		if !handled {
			in.Source = "folders"
			for _, t := range a.targets(cfg) {
				remote, err := listRepoFiles(cfg, t.repoPath, t.exts)
				if err != nil {
					if errors.Is(err, errNotFound) && !t.required {
						continue
					}
					if t.required {
						in.ModsStatus, in.ModsNote = "error", err.Error()
					}
					continue
				}
				switch t.key {
				case "mods":
					in.RemoteCount = len(remote)
				case "shaderpacks":
					in.RemoteShaders = len(remote)
				case "resourcepacks":
					in.RemoteRes = len(remote)
				}
				if in.ModsStatus == "ok" && a.needsSync(t, remote, man) {
					in.ModsStatus = "update"
				}
			}
		}
	}
	in.LauncherVer, in.Installed = appVersion, isInstalled() || os.Getenv("RTS_ROOT") != ""
	lv, asset, lerr := checkLauncherUpdate(cfg, appVersion)
	in.LauncherLatest = lv
	if lerr != nil {
		in.LauncherNote = lerr.Error()
	}
	a.mu.Lock()
	a.info = in
	a.selfAsset = asset
	auto := cfg.AutoUpdate && asset != nil && a.phase != "working" && !a.gameRunning && a.selfTried != lv
	if auto {
		a.selfTried = lv // un solo intento automático por versión (si falla, queda el botón)
	}
	a.mu.Unlock()
	if auto {
		a.logf("Hay una versión nueva del launcher (%s): actualizando solo…", lv)
		a.startSelfUpdate()
	}
}

func (a *App) startPlay() error { return a.startRun(true) }

// startUpdate descarga/actualiza todo (Java, Forge, juego, repositorio) sin abrir Minecraft.
func (a *App) startUpdate() error { return a.startRun(false) }

func (a *App) startRun(play bool) error {
	a.mu.Lock()
	if a.phase == "working" || a.gameRunning {
		a.mu.Unlock()
		return errors.New("ya hay una operación en curso")
	}
	a.phase, a.progress, a.indeterminate, a.message = "working", 0, false, "Empezando…"
	a.crash = nil
	a.mu.Unlock()
	go func() {
		if err := a.pipeline(play); err != nil {
			a.logf("✖ %v", err)
			a.mu.Lock()
			a.phase, a.message, a.indeterminate = "error", err.Error(), false
			a.mu.Unlock()
		}
		a.refreshInfo()
	}()
	return nil
}

func offlineUUID(name string) string {
	h := md5.Sum([]byte("OfflinePlayer:" + name))
	h[6] = (h[6] & 0x0f) | 0x30
	h[8] = (h[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", h[0:4], h[4:6], h[6:8], h[8:10], h[10:])
}

func (a *App) pipeline(play bool) error {
	cfg := a.getConfig()
	ms := cfg.AuthMode == "microsoft"
	if !play {
		// solo actualizar: no hace falta cuenta
	} else if ms {
		if a.getAccount().Refresh == "" {
			return errors.New("No has iniciado sesión con Microsoft. Inicia sesión en la barra lateral o cambia a modo offline")
		}
	} else if !validUser(cfg.Username) {
		return errors.New("El nombre de usuario debe tener entre 3 y 16 letras, números o _")
	}
	a.logf("──── Iniciando RTS Launcher ────")

	a.setProgress(2, "Preparando Java…", false)
	java, err := a.ensureJava(cfg)
	if err != nil {
		return err
	}

	a.setProgress(12, "Buscando la última versión de Forge…", false)
	forgeV, ferr := wantedForge(cfg)
	if ferr != nil {
		a.logf("⚠ %v", ferr)
		forgeV = a.newestInstalledForge()
		if forgeV == "" {
			return fmt.Errorf("no pude consultar Forge y no hay ninguna versión instalada (¿tienes internet?)")
		}
		a.logf("Uso la versión instalada: Forge %s", forgeV)
	} else {
		if pinnedForge(cfg) != "" {
			a.logf("Forge fijado en Ajustes para %s: %s", mcVersion, forgeV)
		} else {
			a.logf("Forge más nuevo para %s: %s", mcVersion, forgeV)
		}
	}
	forgeID := forgeIDFor(forgeV)

	a.setProgress(16, "Revisando Minecraft "+mcVersion+"…", true)
	if _, err := a.ensureVanilla(); err != nil {
		return err
	}

	if !a.forgeInstalled(forgeID) {
		if err := a.installForge(java, forgeV, forgeID); err != nil {
			return err
		}
	} else {
		a.logf("Forge %s ya está instalado", forgeV)
	}

	vj, err := loadVersion(a.gameDir, forgeID)
	if err != nil {
		return fmt.Errorf("no pude leer la versión de Forge: %w", err)
	}
	natives := filepath.Join(versionDir(a.gameDir, forgeID), "natives")
	if err := a.ensureLibraries(vj, natives, a.rng(52, 60, "Comprobando librerías…")); err != nil {
		return err
	}
	if err := a.ensureAssets(vj, a.rng(60, 84, "Descargando recursos del juego…")); err != nil {
		return err
	}

	a.setProgress(85, "Sincronizando mods…", false)
	if err := a.syncMods(cfg, a.rng(85, 97, "Descargando mods…")); err != nil {
		return err
	}

	if !play {
		a.mu.Lock()
		a.phase, a.progress, a.indeterminate, a.message = "idle", 100, false, "Todo actualizado ✔"
		a.mu.Unlock()
		a.logf("──── Actualización terminada ────")
		return nil
	}

	au := launchAuth{Name: cfg.Username, UUID: offlineUUID(cfg.Username), Token: "0", ClientID: "0"}
	if ms {
		a.setProgress(97, "Iniciando sesión con Microsoft…", true)
		tok, name, uuid, err := a.refreshMS()
		if err != nil {
			return err
		}
		au = launchAuth{Name: name, UUID: uuid, Token: tok, ClientID: strings.TrimSpace(cfg.MSClientID)}
		a.logf("Jugando como %s (cuenta Microsoft)", name)
	} else {
		a.logf("Jugando como %s (modo offline)", cfg.Username)
	}
	a.setProgress(98, "Abriendo Minecraft…", true)
	args, err := a.buildArgs(vj, forgeID, natives, cfg, au)
	if err != nil {
		return err
	}
	return a.launch(java, args)
}

func (a *App) buildArgs(vj *VersionJSON, forgeID, natives string, cfg Config, au launchAuth) ([]string, error) {
	if vj.Arguments == nil {
		return nil, errors.New("el JSON de la versión no trae argumentos")
	}
	sep := string(os.PathListSeparator)
	libDir := filepath.Join(a.gameDir, "libraries")

	var cp []string
	for _, l := range activeLibs(vj) {
		if art := libArtifact(l); art != nil && art.Path != "" {
			p := filepath.Join(libDir, filepath.FromSlash(art.Path))
			if _, err := os.Stat(p); err == nil {
				cp = append(cp, p)
			}
		}
	}
	cp = append(cp, filepath.Join(versionDir(a.gameDir, vj.RootID), vj.RootID+".jar"))

	vars := map[string]string{
		"auth_player_name":    au.Name,
		"version_name":        vj.RootID,
		"game_directory":      a.gameDir,
		"assets_root":         filepath.Join(a.gameDir, "assets"),
		"assets_index_name":   vj.AssetIndex.ID,
		"auth_uuid":           au.UUID,
		"auth_access_token":   au.Token,
		"clientid":            au.ClientID,
		"auth_xuid":           "0",
		"user_type":           "msa",
		"version_type":        "release",
		"natives_directory":   natives,
		"launcher_name":       "RTSLauncher",
		"launcher_version":    "1.0",
		"classpath":           strings.Join(cp, sep),
		"library_directory":   libDir,
		"classpath_separator": sep,
	}
	sub := func(s string) string {
		for k, v := range vars {
			s = strings.ReplaceAll(s, "${"+k+"}", v)
		}
		return s
	}
	expand := func(list []ArgVal) []string {
		var out []string
		for _, av := range list {
			if !rulesAllow(av.Rules) {
				continue
			}
			for _, v := range av.Values {
				out = append(out, sub(v))
			}
		}
		return out
	}

	ram := cfg.RamMB
	args := []string{fmt.Sprintf("-Xmx%dM", ram), "-Xms512M", "-Dfile.encoding=UTF-8"}
	args = append(args, expand(vj.Arguments.JVM)...)
	if lg := vj.Logging.Client; lg.File.URL != "" && lg.Argument != "" {
		lp := filepath.Join(a.gameDir, "assets", "log_configs", lg.File.ID)
		if !fileOK(lp, lg.File.Size) {
			if err := downloadFile(lg.File.URL, lp, lg.File.SHA1); err != nil {
				a.logf("⚠ no pude bajar la config de logs: %v", err)
			}
		}
		if _, err := os.Stat(lp); err == nil {
			args = append(args, strings.ReplaceAll(lg.Argument, "${path}", lp))
		}
	}
	args = append(args, vj.MainClass)
	args = append(args, expand(vj.Arguments.Game)...)
	return args, nil
}

func (a *App) launch(java string, args []string) error {
	logPath := filepath.Join(a.gameDir, "logs", "rtslauncher-game.log")
	os.MkdirAll(filepath.Dir(logPath), 0o755)
	f, err := os.Create(logPath)
	if err != nil {
		return err
	}
	cmd := exec.Command(java, args...)
	cmd.Dir = a.gameDir
	cmd.Stdout, cmd.Stderr = f, f
	hideWindow(cmd)
	if err := cmd.Start(); err != nil {
		f.Close()
		return fmt.Errorf("no pude iniciar Java: %w", err)
	}
	a.logf("Minecraft iniciado (PID %d)", cmd.Process.Pid)
	a.mu.Lock()
	a.gameRunning, a.phase, a.progress, a.indeterminate, a.message = true, "playing", 100, false, "Minecraft está en ejecución"
	a.mu.Unlock()
	go func() {
		err := cmd.Wait()
		f.Close()
		hint := ""
		if err != nil {
			hint = a.diagnoseCrash(logPath)
		}
		a.mu.Lock()
		a.gameRunning = false
		if err != nil {
			a.phase, a.message = "error", "Minecraft se cerró con un error. "+hint
		} else {
			a.phase, a.message = "idle", "Juego cerrado. ¡Hasta la próxima!"
		}
		a.progress = 0
		a.mu.Unlock()
		a.logf("Minecraft terminó (%v)", err)
	}()
	return nil
}

func openURL(u string) {
	switch runtime.GOOS {
	case "windows":
		exec.Command("rundll32", "url.dll,FileProtocolHandler", u).Start()
	case "darwin":
		exec.Command("open", u).Start()
	default:
		exec.Command("xdg-open", u).Start()
	}
}

func openFolder(path string) {
	os.MkdirAll(path, 0o755)
	switch runtime.GOOS {
	case "windows":
		exec.Command("explorer", path).Start()
	case "darwin":
		exec.Command("open", path).Start()
	default:
		exec.Command("xdg-open", path).Start()
	}
}

// diagnoseCrash lee los logs del juego, copia las líneas clave al registro del launcher
// y devuelve una explicación corta en español.
func (a *App) diagnoseCrash(gameLog string) (hint string) {
	var lines []string
	read := func(p string) {
		b, err := os.ReadFile(p)
		if err != nil {
			return
		}
		lines = append(lines, strings.Split(strings.ReplaceAll(string(b), "\r", ""), "\n")...)
	}
	read(gameLog)
	read(filepath.Join(a.gameDir, "logs", "latest.log"))
	if es, err := os.ReadDir(filepath.Join(a.gameDir, "crash-reports")); err == nil && len(es) > 0 {
		newest := es[len(es)-1]
		for _, e := range es {
			i1, _ := e.Info()
			i2, _ := newest.Info()
			if i1 != nil && i2 != nil && i1.ModTime().After(i2.ModTime()) {
				newest = e
			}
		}
		read(filepath.Join(a.gameDir, "crash-reports", newest.Name()))
	}
	keys := []string{"Missing or unsupported mandatory dependencies", "Mod ID:", "Requested by", "Duplicate mod", "Caused by:", "OutOfMemoryError", "UnsupportedClassVersionError", "Failed to load mod", "ModLoadingException", "Incompatible", "requires", "NoClassDefFoundError", "Mixin apply failed", "InvalidMixinException", "Exception in thread", "export package"}
	seen := map[string]bool{}
	shown := 0
	a.logf("──── Diagnóstico del cierre de Minecraft ────")
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if t == "" || seen[t] || shown >= 25 {
			continue
		}
		for _, k := range keys {
			if strings.Contains(t, k) {
				if len(t) > 220 {
					t = t[:220] + "…"
				}
				seen[t] = true
				a.logf("  %s", t)
				shown++
				break
			}
		}
	}
	all := strings.Join(lines, "\n")
	suspects := a.analyzeCrash(lines)
	defer func() {
		a.mu.Lock()
		a.crash = &CrashInfo{Hint: hint, Suspects: suspects}
		a.mu.Unlock()
	}()
	if strings.Contains(all, "ResolutionException") && strings.Contains(all, "export package") {
		// Dos jars traen las mismas clases (paquete partido). Un nombre de archivo que empieza
		// con número o paréntesis, como "(1.20.1) mod.jar", genera módulos "_1._20._1".
		var sus []string
		if es, err := os.ReadDir(a.modsDir); err == nil {
			for _, e := range es {
				n := e.Name()
				if strings.HasSuffix(strings.ToLower(n), ".jar") && !(n[0] >= 'A' && n[0] <= 'Z' || n[0] >= 'a' && n[0] <= 'z') {
					sus = append(sus, n)
				}
			}
		}
		if len(sus) > 0 {
			a.logf("  Archivos sospechosos (nombre empieza con número o símbolo): %s", strings.Join(sus, ", "))
			return "Dos mods chocan (traen las mismas clases). Sospechoso: " + strings.Join(sus, ", ") + ". Quítalo del zip del repositorio."
		}
		return "Dos mods chocan (traen las mismas clases). Mira el Registro para ver cuáles."
	}
	switch {
	case strings.Contains(all, "OutOfMemoryError"):
		return "Se quedó sin memoria: sube la RAM en Ajustes (con muchos mods usa 8 GB o más)."
	case strings.Contains(all, "UnsupportedClassVersionError"):
		return "Versión de Java incorrecta para algún mod o para Forge. Deja la ruta de Java vacía en Ajustes."
	case strings.Contains(all, "Missing or unsupported mandatory dependencies"):
		return "Falta una dependencia o hay un mod que no es de 1.20.1. Mira el Registro para ver cuál."
	case strings.Contains(all, "Duplicate mod"):
		return "Hay un mod repetido (mira el Registro y borra uno en la carpeta mods o MODSEXTRA)."
	case shown > 0:
		return "Algún mod falla al cargar. Mira el Registro para ver cuál."
	}
	return "Revisa logs/rtslauncher-game.log y logs/latest.log."
}
