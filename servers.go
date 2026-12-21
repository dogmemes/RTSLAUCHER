package main

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
)

const (
	defaultServerName = "RTS"
	defaultServerIP   = "51.81.150.35:25612"
)

func nbtString(buf *bytes.Buffer, name, val string) {
	buf.WriteByte(8)
	binary.Write(buf, binary.BigEndian, uint16(len(name)))
	buf.WriteString(name)
	binary.Write(buf, binary.BigEndian, uint16(len(val)))
	buf.WriteString(val)
}

// serversDat arma un servers.dat (NBT sin comprimir) con un solo servidor.
func serversDat(name, ip string) []byte {
	var b bytes.Buffer
	b.Write([]byte{10, 0, 0}) // compuesto raíz sin nombre
	b.Write([]byte{9, 0, 7})  // lista "servers"
	b.WriteString("servers")
	b.WriteByte(10) // de compuestos
	binary.Write(&b, binary.BigEndian, int32(1))
	nbtString(&b, "ip", ip)
	nbtString(&b, "name", name)
	b.WriteByte(0) // fin del servidor
	b.WriteByte(0) // fin de la raíz
	return b.Bytes()
}

// seedServer añade el servidor RTS a la lista de multijugador la primera vez.
// Si el jugador ya tiene su propia lista, no la toca.
func (a *App) seedServer() {
	cfg := a.getConfig()
	if cfg.ServerSeeded {
		return
	}
	p := filepath.Join(a.gameDir, "servers.dat")
	if _, err := os.Stat(p); err != nil {
		os.MkdirAll(a.gameDir, 0o755)
		if err := os.WriteFile(p, serversDat(defaultServerName, defaultServerIP), 0o644); err != nil {
			return
		}
	}
	cfg.ServerSeeded = true
	a.setConfig(cfg)
}
