package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestTurnCredentialKnownVector(t *testing.T) {
	if got := turnCredential("secret", "1700000000:abc"); got != "JHgegmW+/B84iarkT5SFAOC1Iqw=" {
		t.Fatalf("turnCredential = %q", got)
	}
}

func getenvMap(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadICEConfigDefaults(t *testing.T) {
	c := loadICEConfig(getenvMap(map[string]string{}))
	if len(c.stunURLs) != 1 || c.stunURLs[0] != "stun:stun.l.google.com:19302" {
		t.Fatalf("stunURLs = %v", c.stunURLs)
	}
	if len(c.turnURLs) != 0 {
		t.Fatalf("turnURLs = %v, want none", c.turnURLs)
	}
	if c.turnTTL != time.Hour {
		t.Fatalf("turnTTL = %v, want 1h", c.turnTTL)
	}
}

func TestLoadICEConfigParsesLists(t *testing.T) {
	c := loadICEConfig(getenvMap(map[string]string{
		"STUN_URLS":   "stun:a , stun:b ",
		"TURN_URLS":   "turn:a:3478,turns:b:5349?transport=tcp",
		"TURN_SECRET": "s",
		"TURN_TTL":    "90s",
	}))
	if len(c.stunURLs) != 2 || c.stunURLs[0] != "stun:a" || c.stunURLs[1] != "stun:b" {
		t.Fatalf("stunURLs = %v", c.stunURLs)
	}
	if len(c.turnURLs) != 2 || c.turnURLs[1] != "turns:b:5349?transport=tcp" {
		t.Fatalf("turnURLs = %v", c.turnURLs)
	}
	if c.turnSecret != "s" || c.turnTTL != 90*time.Second {
		t.Fatalf("secret/ttl = %q/%v", c.turnSecret, c.turnTTL)
	}
}

func TestServersWithoutTURN(t *testing.T) {
	c := loadICEConfig(getenvMap(map[string]string{}))
	got := c.servers(time.Unix(1700000000, 0), "abc")
	if len(got) != 1 || len(got[0].URLs) != 1 || got[0].URLs[0] != "stun:stun.l.google.com:19302" {
		t.Fatalf("servers = %+v", got)
	}
	if got[0].Username != "" || got[0].Credential != "" {
		t.Fatalf("unexpected credentials: %+v", got[0])
	}
}

func TestServersWithTURN(t *testing.T) {
	c := loadICEConfig(getenvMap(map[string]string{
		"TURN_URLS":   "turn:h:3478",
		"TURN_SECRET": "secret",
		"TURN_TTL":    "3600s",
	}))
	got := c.servers(time.Unix(1700000000, 0), "abc")
	if len(got) != 2 {
		t.Fatalf("servers = %+v", got)
	}
	if got[1].URLs[0] != "turn:h:3478" {
		t.Fatalf("turn urls = %v", got[1].URLs)
	}
	wantUser := "1700003600:abc"
	if got[1].Username != wantUser {
		t.Fatalf("username = %q, want %q", got[1].Username, wantUser)
	}
	if got[1].Credential != turnCredential("secret", wantUser) {
		t.Fatalf("credential = %q", got[1].Credential)
	}
}

func TestCredentialsHandler(t *testing.T) {
	c := iceConfig{stunURLs: []string{"stun:h:3478"}, turnURLs: []string{"turn:h:3478"}, turnSecret: "secret", turnTTL: time.Hour}
	h := c.handler(func() time.Time { return time.Unix(1700000000, 0) })

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/turn-credentials", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("content type = %q", ct)
	}
	var body struct {
		ICEServers []iceServer `json:"ice_servers"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(body.ICEServers) != 2 {
		t.Fatalf("ice_servers = %+v", body.ICEServers)
	}
	u := body.ICEServers[1].Username
	if u == "" || body.ICEServers[1].Credential != turnCredential("secret", u) {
		t.Fatalf("bad turn credential: %+v", body.ICEServers[1])
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/turn-credentials", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, want 405", rec.Code)
	}
}
