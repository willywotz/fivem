package audiosignal

import "testing"

func TestWSURL(t *testing.T) {
	ok := map[string]string{
		"http://localhost:8080":             "ws://localhost:8080/ws",
		"https://fivem-tools.willywotz.com": "wss://fivem-tools.willywotz.com/ws",
		"https://host/":                     "wss://host/ws",
		"https://host/base":                 "wss://host/ws",
	}
	for in, want := range ok {
		got, err := WSURL(in)
		if err != nil {
			t.Errorf("WSURL(%q) error: %v", in, err)
			continue
		}
		if got != want {
			t.Errorf("WSURL(%q) = %q, want %q", in, got, want)
		}
	}
	for _, in := range []string{"ftp://x", "::bad", ""} {
		if got, err := WSURL(in); err == nil {
			t.Errorf("WSURL(%q) = %q, want error", in, got)
		}
	}
}

func TestCredentialsURL(t *testing.T) {
	ok := map[string]string{
		"https://host/":          "https://host/v1/turn-credentials",
		"http://localhost:8080":  "http://localhost:8080/v1/turn-credentials",
		"https://host/whatever/": "https://host/v1/turn-credentials",
	}
	for in, want := range ok {
		got, err := CredentialsURL(in)
		if err != nil {
			t.Errorf("CredentialsURL(%q) error: %v", in, err)
			continue
		}
		if got != want {
			t.Errorf("CredentialsURL(%q) = %q, want %q", in, got, want)
		}
	}
	for _, in := range []string{"ftp://x", "::bad", ""} {
		if got, err := CredentialsURL(in); err == nil {
			t.Errorf("CredentialsURL(%q) = %q, want error", in, got)
		}
	}
}

func TestSourcesChanged(t *testing.T) {
	a := []Source{
		{ID: "1", Name: "Mic", Kind: "input", IsDefault: true},
		{ID: "2", Name: "Speakers", Kind: "output"},
	}
	sameReordered := []Source{a[1], a[0]}
	if SourcesChanged(a, sameReordered) {
		t.Error("reordered equal lists reported changed")
	}
	if SourcesChanged(a, a) {
		t.Error("equal lists reported changed")
	}

	renamed := []Source{a[0], {ID: "2", Name: "Headphones", Kind: "output"}}
	if !SourcesChanged(a, renamed) {
		t.Error("name change not detected")
	}
	rekind := []Source{a[0], {ID: "2", Name: "Speakers", Kind: "input"}}
	if !SourcesChanged(a, rekind) {
		t.Error("kind change not detected")
	}
	defaultOff := []Source{{ID: "1", Name: "Mic", Kind: "input"}, a[1]}
	if !SourcesChanged(a, defaultOff) {
		t.Error("default change not detected")
	}
	if !SourcesChanged(a, append(a, Source{ID: "3"})) {
		t.Error("added source not detected")
	}
	if !SourcesChanged(a, a[:1]) {
		t.Error("removed source not detected")
	}
	replaced := []Source{a[0], {ID: "9", Name: "Speakers", Kind: "output"}}
	if !SourcesChanged(a, replaced) {
		t.Error("replaced source not detected")
	}
}
