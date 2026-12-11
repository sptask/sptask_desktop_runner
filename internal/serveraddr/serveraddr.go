// Package serveraddr decides which SparTask server a runner pairs with: the address given on the
// command line, or the one the person types on first start. A runner never falls back to a
// developer's localhost on its own.
package serveraddr

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strings"
)

// maxPromptAttempts bounds how often an unusable answer is asked again.
const maxPromptAttempts = 5

// ErrUnknown means no server address was given and none could be asked for.
var ErrUnknown = errors.New("SparTask sunucu adresi bilinmiyor: --server=<adres> ile verin (ör. --server=https://firma.spartask.ai)")

// Normalize turns what a person types or pastes (firma.spartask.ai, https://firma.spartask.ai/app)
// into the server origin scheme://host[:port]. A missing scheme means https, except for an on-prem
// address on this computer or the local network (localhost, an IP address, a single-label name),
// which on-prem installations serve over http.
func Normalize(raw string) (string, error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return "", errors.New("adres boş")
	}
	if !strings.Contains(text, "://") {
		text = defaultScheme(text) + "://" + text
	}
	u, err := url.Parse(text)
	if err != nil {
		return "", fmt.Errorf("adres okunamadı (%s): %w", raw, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("adres http ya da https olmalı: %s", raw)
	}
	if u.Hostname() == "" || u.User != nil {
		return "", fmt.Errorf("geçersiz adres: %s", raw)
	}
	return u.Scheme + "://" + strings.ToLower(u.Host), nil
}

func defaultScheme(hostPort string) string {
	host := hostPort
	if i := strings.IndexAny(host, "/?#"); i >= 0 {
		host = host[:i]
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(strings.ToLower(host), "[]")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || net.ParseIP(host) != nil || !strings.Contains(host, ".") {
		return "http"
	}
	return "https"
}

// Ask asks for the server address on in/out. An empty answer takes def when there is one. Without
// an interactive console it takes def, or fails with ErrUnknown.
func Ask(in io.Reader, out io.Writer, def string, interactive bool) (string, error) {
	if !interactive {
		if def == "" {
			return "", ErrUnknown
		}
		return Normalize(def)
	}
	reader := bufio.NewReader(in)
	for attempt := 0; attempt < maxPromptAttempts; attempt++ {
		if def != "" {
			fmt.Fprintf(out, "SparTask adresiniz (Enter: %s): ", def)
		} else {
			fmt.Fprint(out, "SparTask adresiniz (ör. firma.spartask.ai): ")
		}
		line, readErr := reader.ReadString('\n')
		if readErr != nil {
			// No line ending: input ended (no console behind it); keep later output off the prompt line.
			fmt.Fprintln(out)
		}
		answer := strings.TrimSpace(line)
		if answer == "" {
			if def != "" {
				return Normalize(def)
			}
			if readErr != nil {
				return "", ErrUnknown
			}
			continue
		}
		addr, err := Normalize(answer)
		if err == nil {
			return addr, nil
		}
		fmt.Fprintf(out, "%v\n", err)
		if readErr != nil {
			return "", ErrUnknown
		}
	}
	return "", ErrUnknown
}

// Same reports whether two addresses name the same server.
func Same(a, b string) bool {
	na, errA := Normalize(a)
	nb, errB := Normalize(b)
	return errA == nil && errB == nil && na == nb
}
