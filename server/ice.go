package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

const defaultSTUNURL = "stun:stun.l.google.com:19302"

type iceConfig struct {
	stunURLs   []string
	turnURLs   []string
	turnSecret string
	turnTTL    time.Duration
}

type iceServer struct {
	URLs       []string `json:"urls"`
	Username   string   `json:"username,omitempty"`
	Credential string   `json:"credential,omitempty"`
}

func loadICEConfig(getenv func(string) string) iceConfig {
	var c iceConfig
	c.stunURLs = splitList(getenv("STUN_URLS"))
	if len(c.stunURLs) == 0 {
		c.stunURLs = []string{defaultSTUNURL}
	}
	c.turnURLs = splitList(getenv("TURN_URLS"))
	c.turnSecret = strings.TrimSpace(getenv("TURN_SECRET"))
	c.turnTTL = time.Hour
	if d, err := time.ParseDuration(strings.TrimSpace(getenv("TURN_TTL"))); err == nil && d > 0 {
		c.turnTTL = d
	}
	return c
}

func splitList(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func turnCredential(secret, username string) string {
	mac := hmac.New(sha1.New, []byte(secret))
	_, _ = mac.Write([]byte(username))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func (c iceConfig) servers(now time.Time, id string) []iceServer {
	out := []iceServer{{URLs: append([]string(nil), c.stunURLs...)}}
	if len(c.turnURLs) > 0 && c.turnSecret != "" {
		username := fmt.Sprintf("%d:%s", now.Add(c.turnTTL).Unix(), id)
		out = append(out, iceServer{
			URLs:       append([]string(nil), c.turnURLs...),
			Username:   username,
			Credential: turnCredential(c.turnSecret, username),
		})
	}
	return out
}

func (c iceConfig) handler(now func() time.Time) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		var b [8]byte
		if _, err := rand.Read(b[:]); err != nil {
			http.Error(w, "failed to generate id", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ice_servers": c.servers(now(), hex.EncodeToString(b[:])),
		})
	}
}
