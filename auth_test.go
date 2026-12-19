package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func fakeMS(t *testing.T, mcStatus int) *httptest.Server {
	polls := 0
	mux := http.NewServeMux()
	mux.HandleFunc("/devicecode", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		if r.Form.Get("client_id") != "cid-123" || r.Form.Get("scope") != msScope {
			t.Errorf("devicecode form mal: %v", r.Form)
		}
		fmt.Fprint(w, `{"device_code":"DC","user_code":"ABCD1234","verification_uri":"https://microsoft.com/link","expires_in":60,"interval":2}`)
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		switch r.Form.Get("grant_type") {
		case "refresh_token":
			if r.Form.Get("refresh_token") != "R1" {
				w.WriteHeader(400)
				fmt.Fprint(w, `{"error":"invalid_grant","error_description":"expired"}`)
				return
			}
			fmt.Fprint(w, `{"access_token":"MSA2","refresh_token":"R2"}`)
		default:
			polls++
			if polls < 2 {
				w.WriteHeader(400)
				fmt.Fprint(w, `{"error":"authorization_pending"}`)
				return
			}
			fmt.Fprint(w, `{"access_token":"MSA1","refresh_token":"R1"}`)
		}
	})
	mux.HandleFunc("/xbl", func(w http.ResponseWriter, r *http.Request) {
		var b struct{ Properties struct{ RpsTicket string } }
		json.NewDecoder(r.Body).Decode(&b)
		if b.Properties.RpsTicket != "d=MSA1" && b.Properties.RpsTicket != "d=MSA2" {
			t.Errorf("RpsTicket mal: %s", b.Properties.RpsTicket)
		}
		fmt.Fprint(w, `{"Token":"XBL","DisplayClaims":{"xui":[{"uhs":"UHS"}]}}`)
	})
	mux.HandleFunc("/xsts", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"Token":"XSTS"}`) })
	mux.HandleFunc("/mclogin", func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			IdentityToken string `json:"identityToken"`
		}
		json.NewDecoder(r.Body).Decode(&b)
		if b.IdentityToken != "XBL3.0 x=UHS;XSTS" {
			t.Errorf("identityToken mal: %s", b.IdentityToken)
		}
		if mcStatus != 200 {
			w.WriteHeader(mcStatus)
			return
		}
		fmt.Fprint(w, `{"access_token":"MCTOKEN"}`)
	})
	mux.HandleFunc("/profile", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer MCTOKEN" {
			w.WriteHeader(401)
			return
		}
		fmt.Fprint(w, `{"id":"0123456789abcdef0123456789abcdef","name":"Steve"}`)
	})
	srv := httptest.NewServer(mux)
	msBase, xblURL, xstsURL = srv.URL, srv.URL+"/xbl", srv.URL+"/xsts"
	mcLoginURL, mcProfURL = srv.URL+"/mclogin", srv.URL+"/profile"
	return srv
}

func TestMicrosoftFlow(t *testing.T) {
	srv := fakeMS(t, 200)
	defer srv.Close()
	a := newApp(t.TempDir())
	a.cfg.MSClientID = "cid-123"
	if err := a.startMSLogin(); err != nil {
		t.Fatal(err)
	}
	if a.auth.UserCode != "ABCD1234" || !a.auth.Active {
		t.Fatalf("auth: %+v", a.auth)
	}
	for i := 0; i < 40; i++ {
		time.Sleep(500 * time.Millisecond)
		a.mu.Lock()
		done := !a.auth.Active
		a.mu.Unlock()
		if done {
			break
		}
	}
	acc := a.getAccount()
	if acc.Name != "Steve" || acc.Refresh != "R1" || a.getConfig().AuthMode != "microsoft" {
		t.Fatalf("login no completó: %+v auth=%+v", acc, a.auth)
	}
	// persistencia
	b := newApp(a.root)
	if b.getAccount().Name != "Steve" {
		t.Fatal("la cuenta no se guardó")
	}
	// refresco
	tok, name, uuid, err := a.refreshMS()
	if err != nil || tok != "MCTOKEN" || name != "Steve" || uuid != "0123456789abcdef0123456789abcdef" {
		t.Fatalf("refresh: %v %v %v %v", tok, name, uuid, err)
	}
	if a.getAccount().Refresh != "R2" {
		t.Fatal("no rotó el refresh token")
	}
	a.logoutMS()
	if a.getAccount().Refresh != "" || a.getConfig().AuthMode != "offline" {
		t.Fatal("logout mal")
	}
	if _, _, _, err := a.refreshMS(); err == nil {
		t.Fatal("debería fallar sin sesión")
	}
}

func TestMicrosoft403(t *testing.T) {
	srv := fakeMS(t, 403)
	defer srv.Close()
	a := newApp(t.TempDir())
	_, _, _, err := a.msChain("MSA1")
	if err == nil || len(err.Error()) < 20 {
		t.Fatal("debería explicar el 403")
	}
	t.Log(err)
}

func TestNoClientID(t *testing.T) {
	a := newApp(t.TempDir())
	a.cfg.MSClientID = ""
	if err := a.startMSLogin(); err == nil {
		t.Fatal("debería exigir client id")
	}
}
