package guard

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"time"
)

func browserWritesSupported() bool {
	return runtime.GOOS == "linux" || runtime.GOOS == "windows"
}

// The approval URL goes directly to the desktop browser, never to CLI output.
func openApprovalBrowser(ctx context.Context, url string) error {
	if runtime.GOOS == "windows" {
		return exec.CommandContext(ctx, "rundll32.exe", "url.dll,FileProtocolHandler", url).Run()
	}
	if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return fmt.Errorf("no desktop display")
	}
	return exec.CommandContext(ctx, "xdg-open", url).Run()
}

var approvalPage = template.Must(template.New("approval").Parse(`<!doctype html>
<html lang="ru"><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}}</title><style>body{font:18px system-ui;max-width:42rem;margin:3rem auto;padding:0 1rem}pre{white-space:pre-wrap;overflow-wrap:anywhere;font:inherit}button{padding:.6rem 1rem;margin-right:1rem}</style>
<h1>{{.Title}}</h1><pre>{{.Body}}</pre><form method="post"><button name="choice" value="deny" autofocus>Отмена</button><button name="choice" value="allow">{{.Accept}}</button></form></html>`))

func confirmBrowser(parent context.Context, p Prompt, open func(context.Context, string) error) (Answer, error) {
	ctx, cancel := context.WithTimeout(parent, dialogTimeout)
	defer cancel()
	var token [32]byte
	if _, err := rand.Read(token[:]); err != nil {
		return NoChannel, err
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return NoChannel, err
	}
	host := ln.Addr().String()
	origin := "http://" + host
	path := "/" + base64.RawURLEncoding.EncodeToString(token[:])
	answer := make(chan Answer, 1)
	srv := &http.Server{ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second}
	srv.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; form-action 'self'; base-uri 'none'")
		if r.Host != host || r.URL.Path != path {
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodGet {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_ = approvalPage.Execute(w, p)
			return
		}
		if r.Method != http.MethodPost || r.Header.Get("Origin") != origin {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 128)
		if err := r.ParseForm(); err != nil || len(r.PostForm["choice"]) != 1 {
			http.Error(w, "Invalid choice", http.StatusBadRequest)
			return
		}
		var result Answer
		switch r.PostForm.Get("choice") {
		case "allow":
			result = Approved
		case "deny":
			result = Denied
		default:
			http.Error(w, "Invalid choice", http.StatusBadRequest)
			return
		}
		fmt.Fprintln(w, "Выбор сохранён. Можно закрыть вкладку.")
		select {
		case answer <- result:
		default:
		}
	})
	go func() { _ = srv.Serve(ln) }()
	defer func() {
		end, stop := context.WithTimeout(context.Background(), time.Second)
		defer stop()
		_ = srv.Shutdown(end)
	}()
	launchError := make(chan error, 1)
	go func() {
		if err := open(ctx, origin+path); err != nil {
			launchError <- err
		}
	}()
	select {
	case a := <-answer:
		return a, nil
	case <-launchError:
		return NoChannel, fmt.Errorf("could not open the desktop browser for approval")
	case <-ctx.Done():
		return Denied, nil
	}
}
