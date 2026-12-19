package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

func (a *App) javaDir() string { return filepath.Join(a.root, "runtime", "java17") }

func (a *App) bundledJava() string {
	return filepath.Join(a.javaDir(), "bin", "java.exe")
}

func (a *App) javaReady(cfg Config) bool {
	if cfg.JavaPath != "" {
		_, err := os.Stat(cfg.JavaPath)
		return err == nil
	}
	if runtime.GOOS != "windows" {
		_, err := exec.LookPath("java")
		return err == nil
	}
	_, err := os.Stat(a.bundledJava())
	return err == nil
}

// ensureJava devuelve la ruta a java; descarga Temurin 17 (JRE) la primera vez.
func (a *App) ensureJava(cfg Config) (string, error) {
	if cfg.JavaPath != "" {
		if _, err := os.Stat(cfg.JavaPath); err != nil {
			return "", fmt.Errorf("la ruta de Java de Ajustes no existe: %s", cfg.JavaPath)
		}
		return cfg.JavaPath, nil
	}
	if runtime.GOOS != "windows" {
		p, err := exec.LookPath("java")
		if err != nil {
			return "", fmt.Errorf("no encuentro Java 17 en el sistema")
		}
		return p, nil
	}
	exe := a.bundledJava()
	if _, err := os.Stat(exe); err == nil {
		return exe, nil
	}
	arch := "x64"
	if runtime.GOARCH == "arm64" {
		arch = "aarch64"
	}
	a.setProgress(3, "Descargando Java 17 (solo la primera vez)…", true)
	a.logf("Descargando Java 17 (Temurin)…")
	zipPath := filepath.Join(a.root, "cache", "java17.zip")
	url := "https://api.adoptium.net/v3/binary/latest/17/ga/windows/" + arch + "/jre/hotspot/normal/eclipse"
	if err := downloadFile(url, zipPath, ""); err != nil {
		return "", err
	}
	tmp := filepath.Join(a.root, "runtime", "tmp")
	os.RemoveAll(tmp)
	if err := unzip(zipPath, tmp, nil); err != nil {
		return "", fmt.Errorf("no pude descomprimir Java: %w", err)
	}
	entries, _ := os.ReadDir(tmp)
	inner := ""
	for _, e := range entries {
		if e.IsDir() {
			if _, err := os.Stat(filepath.Join(tmp, e.Name(), "bin", "java.exe")); err == nil {
				inner = filepath.Join(tmp, e.Name())
			}
		}
	}
	if inner == "" {
		return "", fmt.Errorf("el Java descargado no tiene java.exe")
	}
	os.RemoveAll(a.javaDir())
	if err := os.Rename(inner, a.javaDir()); err != nil {
		return "", err
	}
	os.RemoveAll(tmp)
	os.Remove(zipPath)
	a.logf("Java 17 listo")
	return exe, nil
}
