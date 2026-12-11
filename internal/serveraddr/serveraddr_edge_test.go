package serveraddr

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestNormalizeEdgeCases(t *testing.T) {
	for raw, want := range map[string]string{
		"[::1]:8080":                          "http://[::1]:8080",
		"http://[::1]:8080/x?y=1":             "http://[::1]:8080",
		"HTTPS://Firma.SparTask.AI/app?x=1#f": "https://firma.spartask.ai",
		"Https://spartask.ai":                 "https://spartask.ai",
		"10.0.0.5":                            "http://10.0.0.5",
		"firma.spartask.ai\r":                 "https://firma.spartask.ai",
		"firma.spartask.ai:8443":              "https://firma.spartask.ai:8443",
	} {
		got, err := Normalize(raw)
		if err != nil || got != want {
			t.Errorf("Normalize(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
	for _, raw := range []string{"firma spartask.ai", "http://", "//firma.spartask.ai", "https://firma.spartask.ai:abc", "javascript:alert(1)", "user:pass@firma.spartask.ai"} {
		if got, err := Normalize(raw); err == nil {
			t.Errorf("Normalize(%q) = %q, want error", raw, got)
		}
	}
}

func TestAskEdgeCases(t *testing.T) {
	// Windows console lines end in CRLF.
	if got, err := Ask(strings.NewReader("firma.spartask.ai\r\n"), &bytes.Buffer{}, "https://spartask.ai", true); err != nil || got != "https://firma.spartask.ai" {
		t.Errorf("CRLF answer: %q, %v", got, err)
	}
	// Input that ends without a line ending still counts.
	if got, err := Ask(strings.NewReader("firma.spartask.ai"), &bytes.Buffer{}, "https://spartask.ai", true); err != nil || got != "https://firma.spartask.ai" {
		t.Errorf("answer at EOF: %q, %v", got, err)
	}
	// An unusable answer at EOF does not silently fall back to the default.
	if got, err := Ask(strings.NewReader("ftp://x"), &bytes.Buffer{}, "https://spartask.ai", true); !errors.Is(err, ErrUnknown) {
		t.Errorf("bad answer at EOF: %q, %v; want ErrUnknown", got, err)
	}
	// At most five prompts, then ErrUnknown even if a good answer follows.
	var out bytes.Buffer
	got, err := Ask(strings.NewReader(strings.Repeat("ftp://x\n", 5)+"good.example\n"), &out, "", true)
	if !errors.Is(err, ErrUnknown) || got != "" {
		t.Errorf("after five bad answers: %q, %v; want ErrUnknown", got, err)
	}
	if n := strings.Count(out.String(), "SparTask adresiniz"); n != 5 {
		t.Errorf("prompts = %d, want 5", n)
	}
	// Empty lines without a default keep asking, then give up.
	if _, err := Ask(strings.NewReader(strings.Repeat("\n", 6)), &bytes.Buffer{}, "", true); !errors.Is(err, ErrUnknown) {
		t.Errorf("only empty lines: %v; want ErrUnknown", err)
	}
	// Without a console a bad default is an error, not a silent localhost.
	if _, err := Ask(strings.NewReader(""), &bytes.Buffer{}, "ftp://x", false); err == nil {
		t.Error("bad default without console accepted")
	}
}

func TestSameEdgeCases(t *testing.T) {
	for _, p := range [][2]string{
		{"HTTP://LOCALHOST:8080", "http://localhost:8080/"},
		{"firma.spartask.ai/app", "https://firma.spartask.ai"},
		{"[::1]:8080", "http://[::1]:8080"},
	} {
		if !Same(p[0], p[1]) {
			t.Errorf("Same(%q, %q) = false, want true", p[0], p[1])
		}
	}
	for _, p := range [][2]string{
		{"http://firma.spartask.ai", "https://firma.spartask.ai"},
		{"https://firma.spartask.ai", "https://other.spartask.ai"},
		{"spartask.ai", ""},
		{"ftp://x", "ftp://x"},
	} {
		if Same(p[0], p[1]) {
			t.Errorf("Same(%q, %q) = true, want false", p[0], p[1])
		}
	}
}
