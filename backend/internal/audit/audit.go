// Package audit schreibt sicherheitsrelevante Ereignisse als JSON-Zeilen
// (stdout -> journald, optional zusätzlich in eine Datei).
package audit

import (
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
)

type Logger struct{ l *slog.Logger }

func New(w io.Writer) *Logger {
	return &Logger{l: slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			if a.Key == slog.LevelKey || a.Key == slog.MessageKey {
				return slog.Attr{}
			}
			return a
		},
	}))}
}

// OpenFile hängt an eine Datei an (Rechte 0600).
func OpenFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
}

// Event protokolliert ein Ereignis. JSON-Kodierung verhindert Log-Injection.
func (a *Logger) Event(r *http.Request, user, event, detail string) {
	ip := ""
	if r != nil {
		ip, _, _ = net.SplitHostPort(r.RemoteAddr)
	}
	a.l.Info("", "audit", event, "user", user, "ip", ip, "detail", detail)
}
