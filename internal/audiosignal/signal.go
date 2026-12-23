package audiosignal

import (
	"encoding/json"
	"fmt"
	"net/url"
)

type Source struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	IsDefault bool   `json:"is_default"`
}

type MachineAudio struct {
	MachineID string   `json:"machine_id"`
	Hostname  string   `json:"hostname,omitempty"`
	Username  string   `json:"username,omitempty"`
	Online    bool     `json:"online"`
	Sources   []Source `json:"sources"`
}

type Signal struct {
	Action    string          `json:"action"`
	MachineID string          `json:"machine_id,omitempty"`
	Hostname  string          `json:"hostname,omitempty"`
	Username  string          `json:"username,omitempty"`
	SourceID  string          `json:"source_id,omitempty"`
	SessionID string          `json:"session_id,omitempty"`
	Direct    bool            `json:"direct,omitempty"`
	SDP       string          `json:"sdp,omitempty"`
	Candidate json.RawMessage `json:"candidate,omitempty"`
	Sources   []Source        `json:"sources,omitempty"`
	Machines  []MachineAudio  `json:"machines,omitempty"`
	Message   string          `json:"message,omitempty"`
}

func parseBase(base string) (*url.URL, error) {
	u, err := url.Parse(base)
	if err != nil {
		return nil, fmt.Errorf("invalid base URL %q: %w", base, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("invalid base URL scheme %q", u.Scheme)
	}
	if u.Host == "" {
		return nil, fmt.Errorf("base URL %q has no host", base)
	}
	return u, nil
}

func WSURL(base string) (string, error) {
	u, err := parseBase(base)
	if err != nil {
		return "", err
	}
	if u.Scheme == "https" {
		u.Scheme = "wss"
	} else {
		u.Scheme = "ws"
	}
	u.Path = "/ws"
	u.RawQuery = ""
	return u.String(), nil
}

func CredentialsURL(base string) (string, error) {
	u, err := parseBase(base)
	if err != nil {
		return "", err
	}
	u.Path = "/v1/turn-credentials"
	u.RawQuery = ""
	return u.String(), nil
}

func SourcesChanged(prev, next []Source) bool {
	if len(prev) == 0 && len(next) == 0 {
		return false
	}
	pm := make(map[string]Source, len(prev))
	for _, s := range prev {
		pm[s.ID] = s
	}
	nm := make(map[string]Source, len(next))
	for _, s := range next {
		nm[s.ID] = s
	}
	if len(pm) != len(nm) {
		return true
	}
	for id, p := range pm {
		n, ok := nm[id]
		if !ok || p != n {
			return true
		}
	}
	return false
}
