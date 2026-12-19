package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const vanillaJSON = `{"id":"1.20.1","mainClass":"net.minecraft.client.main.Main","assets":"5",
"assetIndex":{"id":"5","url":"http://x/5.json","sha1":"a","size":1},
"downloads":{"client":{"url":"http://x/c.jar","sha1":"a","size":1}},
"arguments":{"game":["--username","${auth_player_name}","--version","${version_name}","--gameDir","${game_directory}","--assetsDir","${assets_root}","--assetIndex","${assets_index_name}","--uuid","${auth_uuid}","--accessToken","${auth_access_token}","--clientId","${clientid}","--xuid","${auth_xuid}","--userType","${user_type}","--versionType","${version_type}",
{"rules":[{"action":"allow","features":{"is_demo_user":true}}],"value":"--demo"}],
"jvm":[{"rules":[{"action":"allow","os":{"name":"windows"}}],"value":"-XX:HeapDumpPath=x.heapdump"},
{"rules":[{"action":"allow","os":{"name":"windows","version":"^10\\."}}],"value":["-Dos.name=Windows 10","-Dos.version=10.0"]},
{"rules":[{"action":"allow","os":{"name":"osx"}}],"value":["-XstartOnFirstThread"]},
"-Djava.library.path=${natives_directory}","-Dminecraft.launcher.brand=${launcher_name}","-cp","${classpath}"]},
"libraries":[
{"name":"com.mojang:logging:1.1.1","downloads":{"artifact":{"path":"com/mojang/logging/1.1.1/logging-1.1.1.jar","url":"http://x/l.jar","sha1":"a","size":1}}},
{"name":"org.lwjgl:lwjgl:3.3.1","downloads":{"artifact":{"path":"org/lwjgl/lwjgl/3.3.1/lwjgl-3.3.1.jar","url":"http://x/a","sha1":"a","size":1}}},
{"name":"org.lwjgl:lwjgl:3.3.1:natives-windows","rules":[{"action":"allow","os":{"name":"windows"}}],"downloads":{"artifact":{"path":"org/lwjgl/lwjgl/3.3.1/lwjgl-3.3.1-natives-windows.jar","url":"http://x/b","sha1":"a","size":1}}},
{"name":"org.lwjgl:lwjgl:3.3.1:natives-windows-x86","rules":[{"action":"allow","os":{"name":"windows","arch":"x86"}}],"downloads":{"artifact":{"path":"org/lwjgl/lwjgl/3.3.1/lwjgl-3.3.1-natives-windows-x86.jar","url":"http://x/c","sha1":"a","size":1}}},
{"name":"org.lwjgl:lwjgl:3.3.1:natives-linux","rules":[{"action":"allow","os":{"name":"linux"}}],"downloads":{"artifact":{"path":"org/lwjgl/lwjgl/3.3.1/lwjgl-3.3.1-natives-linux.jar","url":"http://x/d","sha1":"a","size":1}}}
]}`

const forgeJSON = `{"id":"1.20.1-forge-47.4.29","inheritsFrom":"1.20.1","mainClass":"cpw.mods.bootstraplauncher.BootstrapLauncher",
"arguments":{"game":["--launchTarget","forgeclient","--fml.forgeVersion","47.4.29","--fml.mcVersion","1.20.1"],
"jvm":["-Djava.net.preferIPv6Addresses=system","-DignoreList=bootstraplauncher,${version_name}.jar","-DlibraryDirectory=${library_directory}","-p","${library_directory}/cpw/mods/bootstraplauncher/1.1.2/bootstraplauncher-1.1.2.jar${classpath_separator}${library_directory}/a.jar","--add-modules","ALL-MODULE-PATH"]},
"libraries":[{"name":"net.minecraftforge:forge:1.20.1-47.4.29:client","downloads":{"artifact":{"path":"net/minecraftforge/forge/1.20.1-47.4.29/forge-1.20.1-47.4.29-client.jar","url":"","sha1":"","size":0}}},
{"name":"com.mojang:logging:1.1.1","downloads":{"artifact":{"path":"com/mojang/logging/1.1.1/logging-1.1.1.jar","url":"http://f/l.jar","sha1":"a","size":1}}}]}`

func TestArgs(t *testing.T) {
	root := t.TempDir()
	a := newApp(root)
	os.MkdirAll(versionDir(a.gameDir, "1.20.1"), 0o755)
	os.MkdirAll(versionDir(a.gameDir, "1.20.1-forge-47.4.29"), 0o755)
	os.WriteFile(filepath.Join(versionDir(a.gameDir, "1.20.1"), "1.20.1.json"), []byte(vanillaJSON), 0o644)
	os.WriteFile(filepath.Join(versionDir(a.gameDir, "1.20.1-forge-47.4.29"), "1.20.1-forge-47.4.29.json"), []byte(forgeJSON), 0o644)
	vj, err := loadVersion(a.gameDir, "1.20.1-forge-47.4.29")
	if err != nil {
		t.Fatal(err)
	}
	if vj.RootID != "1.20.1" || vj.MainClass != "cpw.mods.bootstraplauncher.BootstrapLauncher" {
		t.Fatalf("merge mal: %+v", vj.RootID)
	}
	// crear los jars para que entren al classpath
	for _, l := range activeLibs(vj) {
		if art := libArtifact(l); art != nil {
			p := filepath.Join(a.gameDir, "libraries", filepath.FromSlash(art.Path))
			os.MkdirAll(filepath.Dir(p), 0o755)
			os.WriteFile(p, []byte("x"), 0o644)
		}
	}
	cfg := Config{Username: "Tester", RamMB: 4096}
	args, err := a.buildArgs(vj, "1.20.1-forge-47.4.29", "/n", cfg, launchAuth{Name: "Tester", UUID: offlineUUID("Tester"), Token: "0", ClientID: "0"})
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(args, " ")
	t.Log(joined)
	for _, bad := range []string{"${", "--demo", "-XstartOnFirstThread", "natives-windows-x86", "Windows 10"} {
		if strings.Contains(joined, bad) {
			t.Errorf("no debería contener %q", bad)
		}
	}
	for _, good := range []string{"--launchTarget forgeclient", "--username Tester", "cpw.mods.bootstraplauncher.BootstrapLauncher --username", "-Xmx4096M", "natives-linux", "forge-1.20.1-47.4.29-client.jar", "1.20.1/1.20.1.jar", "--version 1.20.1 ", "-DignoreList=bootstraplauncher,1.20.1.jar"} {
		if !strings.Contains(joined, good) {
			t.Errorf("debería contener %q", good)
		}
	}
	// dedupe: logging solo una vez con url de forge (hijo gana)
	n := 0
	for _, l := range activeLibs(vj) {
		if l.Name == "com.mojang:logging:1.1.1" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("dedupe falló: %d", n)
	}
}

func TestUUID(t *testing.T) {
	if got := offlineUUID("Notch"); got != "b50ad385-829d-3141-a216-7e7d7539ba7f" {
		t.Errorf("uuid offline incorrecto: %s", got)
	}
}

func TestCmpVer(t *testing.T) {
	if cmpVer("47.4.29", "47.4.9") != 1 || cmpVer("47.4.0", "47.4") != 0 || cmpVer("47.3.99", "47.4.0") != -1 {
		t.Error("cmpVer mal")
	}
}

func TestParseRepo(t *testing.T) {
	o, r, b, err := parseRepo(Config{Repo: "https://github.com/foo/bar.git"})
	if err != nil || o != "foo" || r != "bar" || b != "" {
		t.Error(o, r, b, err)
	}
	o, r, b, _ = parseRepo(Config{Repo: "github.com/foo/bar/tree/dev/x"})
	if o != "foo" || r != "bar" || b != "dev/x" {
		t.Error(o, r, b)
	}
	if _, _, _, err := parseRepo(Config{Repo: "solo"}); err == nil {
		t.Error("debería fallar")
	}
}

func TestGitHub(t *testing.T) {
	items, err := listRepoFiles(Config{Repo: "octocat/Hello-World"}, "", []string{".jar"})
	t.Logf("root jars=%d err=%v", len(items), err)
	_, err = listRepoFiles(Config{Repo: "octocat/Hello-World"}, "nope", []string{".jar"})
	t.Logf("404: %v", err)
}

func TestSyncModsExtras(t *testing.T) {
	root := t.TempDir()
	a := newApp(root)
	os.WriteFile(filepath.Join(a.extraDir, "extra1.jar"), []byte("abc"), 0o644)
	os.WriteFile(filepath.Join(a.extraDir, "notes.txt"), []byte("x"), 0o644)
	if err := a.syncMods(Config{}, func(float64) {}); err != nil {
		t.Fatal(err)
	}
	if !fileOK(filepath.Join(a.modsDir, "extra1.jar"), 3) || fileOK(filepath.Join(a.modsDir, "notes.txt"), 0) {
		t.Fatal("copia de extras mal")
	}
	os.Remove(filepath.Join(a.extraDir, "extra1.jar"))
	a.syncMods(Config{}, func(float64) {})
	if fileOK(filepath.Join(a.modsDir, "extra1.jar"), 0) {
		t.Fatal("extra borrado debería quitarse de mods")
	}
}
