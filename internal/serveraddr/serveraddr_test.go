package serveraddr

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestNormalize(t *testing.T) {
	for raw, want := range map[string]string{
		"firma.spartask.ai":                     "https://firma.spartask.ai",
		"  https://Firma.SparTask.ai/app?x=1  ": "https://firma.spartask.ai",
		"http://192.168.1.5:8080":               "http://192.168.1.5:8080",
		"localhost:8080":                        "http://localhost:8080",
		"192.168.1.5:8080":                      "http://192.168.1.5:8080",
		"sunucu:8080":                           "http://sunucu:8080",
		"https://spartask.ai/":                  "https://spartask.ai",
	} {
		got, err := Normalize(raw)
		if err != nil || got != want {
			t.Errorf("Normalize(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
	for _, raw := range []string{"", "   ", "ftp://spartask.ai", "https://", "https://user@spartask.ai"} {
		if got, err := Normalize(raw); err == nil {
			t.Errorf("Normalize(%q) = %q, want error", raw, got)
		}
	}
}

func TestAskTakesDefaultOnEnter(t *testing.T) {
	var out bytes.Buffer
	got, err := Ask(strings.NewReader("\n"), &out, "https://spartask.ai", true)
	if err != nil || got != "https://spartask.ai" {
		t.Fatalf("Ask = %q, %v", got, err)
	}
	if !strings.Contains(out.String(), "https://spartask.ai") {
		t.Fatalf("prompt does not show the default: %q", out.String())
	}
}

func TestAskTakesTypedAddressAndRetriesBadOnes(t *testing.T) {
	var out bytes.Buffer
	got, err := Ask(strings.NewReader("ftp://x\nfirma.spartask.ai\n"), &out, "https://spartask.ai", true)
	if err != nil || got != "https://firma.spartask.ai" {
		t.Fatalf("Ask = %q, %v", got, err)
	}
}

func TestAskWithoutDefaultNeedsAnAnswer(t *testing.T) {
	got, err := Ask(strings.NewReader("\n\n192.168.1.5:8080\n"), &bytes.Buffer{}, "", true)
	if err != nil || got != "http://192.168.1.5:8080" {
		t.Fatalf("Ask = %q, %v", got, err)
	}
	if _, err := Ask(strings.NewReader(""), &bytes.Buffer{}, "", true); !errors.Is(err, ErrUnknown) {
		t.Fatalf("Ask at EOF without default: %v, want ErrUnknown", err)
	}
}

func TestAskWithoutConsole(t *testing.T) {
	got, err := Ask(strings.NewReader(""), &bytes.Buffer{}, "https://spartask.ai", false)
	if err != nil || got != "https://spartask.ai" {
		t.Fatalf("Ask = %q, %v", got, err)
	}
	if _, err := Ask(strings.NewReader("ignored\n"), &bytes.Buffer{}, "", false); !errors.Is(err, ErrUnknown) {
		t.Fatalf("Ask without console and default: %v, want ErrUnknown", err)
	}
}

func TestSame(t *testing.T) {
	if !Same("spartask.ai", "https://SPARTASK.ai/") {
		t.Fatal("same server not recognised")
	}
	if Same("https://spartask.ai", "http://localhost:8080") || Same("", "") {
		t.Fatal("different or empty servers reported as same")
	}
}

func TestNormalizeFixedEdgeCases(t *testing.T) {
	for raw, want := range map[string]string{
		"::1":                                "http://[::1]",
		"[::1]:8080":                         "http://[::1]:8080",
		"firma.spartask.ai/x?next=https://y": "https://firma.spartask.ai",
		"https://spartask.ai:443":            "https://spartask.ai",
		"http://127.0.0.1:80":                "http://127.0.0.1",
		"HTTPS://Firma.SparTask.ai.":         "https://firma.spartask.ai",
		"sirket.local":                       "http://sirket.local",
		"sunucu.lan:8080":                    "http://sunucu.lan:8080",
		"spartask.firma.com.tr:8080":         "https://spartask.firma.com.tr:8080",
	} {
		got, err := Normalize(raw)
		if err != nil || got != want {
			t.Errorf("Normalize(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
	for _, raw := range []string{"host.example:99999", "host.example:0", "firma.spartask.ai:", "firma.spartask.ai:abc"} {
		if got, err := Normalize(raw); err == nil {
			t.Errorf("Normalize(%q) = %q, want error", raw, got)
		}
	}
}

func TestSameIgnoresDefaultPorts(t *testing.T) {
	if !Same("https://spartask.ai", "https://spartask.ai:443") || !Same("http://127.0.0.1", "127.0.0.1:80") {
		t.Fatal("default ports should not make servers differ")
	}
}
