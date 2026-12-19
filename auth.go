package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const msScope = "XboxLive.signin offline_access"

var (
	msBase     = "https://login.microsoftonline.com/consumers/oauth2/v2.0"
	xblURL     = "https://user.auth.xboxlive.com/user/authenticate"
	xstsURL    = "https://xsts.auth.xboxlive.com/xsts/authorize"
	mcLoginURL = "https://api.minecraftservices.com/authentication/login_with_xbox"
	mcProfURL  = "https://api.minecraftservices.com/minecraft/profile"
)

var authClient = &http.Client{Timeout: 30 * time.Second}

type Account struct {
	Refresh string `json:"refresh"`
	Name    string `json:"name"`
	UUID    string `json:"uuid"`
}

type authInfo struct {
	Active   bool   `json:"active"`
	UserCode string `json:"userCode"`
	URL      string `json:"url"`
	Error    string `json:"error"`
}

// launchAuth: lo que se le pasa a Minecraft según el modo de cuenta.
type launchAuth struct {
	Name, UUID, Token, ClientID string
}

func (a *App) accountPath() string { return filepath.Join(a.root, "account.json") }

func (a *App) loadAccount() Account {
	var acc Account
	if b, err := os.ReadFile(a.accountPath()); err == nil {
		json.Unmarshal(b, &acc)
	}
	return acc
}

func (a *App) saveAccount(acc Account) {
	b, _ := json.MarshalIndent(acc, "", "  ")
	os.WriteFile(a.accountPath(), b, 0o600)
	a.mu.Lock()
	a.account = acc
	a.mu.Unlock()
}

func (a *App) getAccount() Account {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.account
}

func doReq(req *http.Request, out any) (int, error) {
	req.Header.Set("User-Agent", ua)
	resp, err := authClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if out != nil {
		json.Unmarshal(body, out)
	}
	return resp.StatusCode, nil
}

func postForm(u string, v url.Values, out any) (int, error) {
	req, err := http.NewRequest("POST", u, strings.NewReader(v.Encode()))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return doReq(req, out)
}

func postJSON(u string, body, out any) (int, error) {
	b, _ := json.Marshal(body)
	req, err := http.NewRequest("POST", u, bytes.NewReader(b))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	return doReq(req, out)
}

type tokenResp struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	Error        string `json:"error"`
	ErrorDesc    string `json:"error_description"`
}

func firstNonEmpty(s ...string) string {
	for _, x := range s {
		if x != "" {
			return x
		}
	}
	return ""
}

// msChain: token de Microsoft -> Xbox Live -> XSTS -> Minecraft. Devuelve token de Minecraft, nombre y UUID.
func (a *App) msChain(msAccess string) (mcToken, name, uuid string, err error) {
	var xbl struct {
		Token         string `json:"Token"`
		DisplayClaims struct {
			Xui []struct {
				Uhs string `json:"uhs"`
			} `json:"xui"`
		} `json:"DisplayClaims"`
	}
	st, err := postJSON(xblURL, map[string]any{
		"Properties":   map[string]any{"AuthMethod": "RPS", "SiteName": "user.auth.xboxlive.com", "RpsTicket": "d=" + msAccess},
		"RelyingParty": "http://auth.xboxlive.com", "TokenType": "JWT"}, &xbl)
	if err != nil {
		return "", "", "", err
	}
	if st != 200 || xbl.Token == "" || len(xbl.DisplayClaims.Xui) == 0 {
		return "", "", "", fmt.Errorf("Xbox Live respondió HTTP %d", st)
	}
	uhs := xbl.DisplayClaims.Xui[0].Uhs

	var xsts struct {
		Token string `json:"Token"`
		XErr  int64  `json:"XErr"`
	}
	st, err = postJSON(xstsURL, map[string]any{
		"Properties":   map[string]any{"SandboxId": "RETAIL", "UserTokens": []string{xbl.Token}},
		"RelyingParty": "rp://api.minecraftservices.com/", "TokenType": "JWT"}, &xsts)
	if err != nil {
		return "", "", "", err
	}
	if st != 200 || xsts.Token == "" {
		switch xsts.XErr {
		case 2148916233:
			return "", "", "", errors.New("esta cuenta Microsoft no tiene perfil de Xbox; créalo en xbox.com y vuelve a intentar")
		case 2148916235:
			return "", "", "", errors.New("Xbox Live no está disponible en el país de esta cuenta")
		case 2148916236, 2148916237:
			return "", "", "", errors.New("la cuenta necesita verificación de edad adulta en Xbox")
		case 2148916238:
			return "", "", "", errors.New("es una cuenta de menor: un adulto debe añadirla a un grupo familiar de Microsoft")
		}
		return "", "", "", fmt.Errorf("XSTS respondió HTTP %d", st)
	}

	var mc struct {
		AccessToken string `json:"access_token"`
	}
	st, err = postJSON(mcLoginURL,
		map[string]string{"identityToken": "XBL3.0 x=" + uhs + ";" + xsts.Token}, &mc)
	if err != nil {
		return "", "", "", err
	}
	if st == 403 {
		return "", "", "", errors.New("Minecraft rechazó el Client ID (403): Mojang todavía no aprobó tu aplicación de Azure. Pide la aprobación en aka.ms/mce-reviewappid")
	}
	if st != 200 || mc.AccessToken == "" {
		return "", "", "", fmt.Errorf("Minecraft Services respondió HTTP %d", st)
	}

	req, _ := http.NewRequest("GET", mcProfURL, nil)
	req.Header.Set("Authorization", "Bearer "+mc.AccessToken)
	var prof struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	st, err = doReq(req, &prof)
	if err != nil {
		return "", "", "", err
	}
	if st == 404 || prof.ID == "" {
		return "", "", "", errors.New("esta cuenta no tiene Minecraft Java Edition")
	}
	return mc.AccessToken, prof.Name, prof.ID, nil
}

// startMSLogin inicia el flujo de código de dispositivo.
func (a *App) startMSLogin() error {
	cfg := a.getConfig()
	cid := strings.TrimSpace(cfg.MSClientID)
	if cid == "" {
		return errors.New("Falta el Client ID de Azure (Ajustes → Cuenta Microsoft). Mientras tanto puedes jugar en modo offline")
	}
	a.mu.Lock()
	if a.auth.Active {
		a.mu.Unlock()
		return errors.New("ya hay un inicio de sesión en curso")
	}
	a.mu.Unlock()

	var dc struct {
		DeviceCode string `json:"device_code"`
		UserCode   string `json:"user_code"`
		URI        string `json:"verification_uri"`
		ExpiresIn  int    `json:"expires_in"`
		Interval   int    `json:"interval"`
		Error      string `json:"error"`
		ErrorDesc  string `json:"error_description"`
	}
	_, err := postForm(msBase+"/devicecode", url.Values{"client_id": {cid}, "scope": {msScope}}, &dc)
	if err != nil {
		return fmt.Errorf("no pude contactar a Microsoft: %w", err)
	}
	if dc.DeviceCode == "" {
		return fmt.Errorf("Microsoft rechazó el Client ID: %s", firstNonEmpty(strings.SplitN(dc.ErrorDesc, "\r", 2)[0], dc.Error, "respuesta vacía"))
	}
	if dc.Interval < 2 {
		dc.Interval = 5
	}
	if dc.ExpiresIn <= 0 {
		dc.ExpiresIn = 900
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.mu.Lock()
	a.auth = authInfo{Active: true, UserCode: dc.UserCode, URL: dc.URI}
	a.authCancel = cancel
	a.mu.Unlock()
	a.logf("Inicio de sesión Microsoft: código %s en %s", dc.UserCode, dc.URI)
	openURL(dc.URI)
	go a.pollMSLogin(ctx, cid, dc.DeviceCode, time.Duration(dc.Interval)*time.Second, time.Duration(dc.ExpiresIn)*time.Second)
	return nil
}

func (a *App) authFail(msg string) {
	a.logf("✖ Microsoft: %s", msg)
	a.mu.Lock()
	a.auth = authInfo{Error: msg}
	a.mu.Unlock()
}

func (a *App) pollMSLogin(ctx context.Context, cid, deviceCode string, interval, expires time.Duration) {
	deadline := time.Now().Add(expires)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
		var tr tokenResp
		if _, err := postForm(msBase+"/token", url.Values{
			"grant_type": {"urn:ietf:params:oauth:grant-type:device_code"},
			"client_id":  {cid}, "device_code": {deviceCode}}, &tr); err != nil {
			continue // fallo de red momentáneo
		}
		switch tr.Error {
		case "":
		case "authorization_pending":
			continue
		case "slow_down":
			interval += 5 * time.Second
			continue
		case "authorization_declined":
			a.authFail("cancelaste el inicio de sesión en Microsoft")
			return
		default:
			a.authFail(firstNonEmpty(strings.SplitN(tr.ErrorDesc, "\r", 2)[0], tr.Error))
			return
		}
		mcTok, name, uuid, err := a.msChain(tr.AccessToken)
		_ = mcTok
		if err != nil {
			a.authFail(err.Error())
			return
		}
		a.saveAccount(Account{Refresh: tr.RefreshToken, Name: name, UUID: uuid})
		cfg := a.getConfig()
		cfg.AuthMode = "microsoft"
		a.setConfig(cfg)
		a.mu.Lock()
		a.auth = authInfo{}
		a.authCancel = nil
		a.mu.Unlock()
		a.logf("Sesión iniciada como %s", name)
		return
	}
	a.authFail("el código venció; vuelve a intentarlo")
}

func (a *App) cancelMSLogin() {
	a.mu.Lock()
	if a.authCancel != nil {
		a.authCancel()
		a.authCancel = nil
	}
	a.auth = authInfo{}
	a.mu.Unlock()
}

func (a *App) logoutMS() {
	a.cancelMSLogin()
	os.Remove(a.accountPath())
	a.saveAccount(Account{})
	cfg := a.getConfig()
	cfg.AuthMode = "offline"
	a.setConfig(cfg)
	a.logf("Sesión de Microsoft cerrada")
}

// refreshMS renueva la sesión guardada y devuelve credenciales frescas para lanzar el juego.
func (a *App) refreshMS() (tok, name, uuid string, err error) {
	acc := a.getAccount()
	cfg := a.getConfig()
	if acc.Refresh == "" || strings.TrimSpace(cfg.MSClientID) == "" {
		return "", "", "", errors.New("no has iniciado sesión con Microsoft (usa la barra lateral o cambia a modo offline)")
	}
	var tr tokenResp
	if _, err := postForm(msBase+"/token", url.Values{
		"grant_type": {"refresh_token"}, "client_id": {strings.TrimSpace(cfg.MSClientID)},
		"refresh_token": {acc.Refresh}, "scope": {msScope}}, &tr); err != nil {
		return "", "", "", fmt.Errorf("no pude contactar a Microsoft: %w", err)
	}
	if tr.AccessToken == "" {
		return "", "", "", fmt.Errorf("la sesión de Microsoft venció (%s). Vuelve a iniciar sesión", firstNonEmpty(strings.SplitN(tr.ErrorDesc, "\r", 2)[0], tr.Error))
	}
	if tr.RefreshToken != "" {
		acc.Refresh = tr.RefreshToken
	}
	tok, name, uuid, err = a.msChain(tr.AccessToken)
	if err != nil {
		return "", "", "", err
	}
	acc.Name, acc.UUID = name, uuid
	a.saveAccount(acc)
	return tok, name, uuid, nil
}
