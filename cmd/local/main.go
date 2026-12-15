// Command local runs the services as a plain HTTP server with in-memory
// storage and keys generated at startup. Board files are written to a local
// folder and served under /boards/. For development only: everything but the
// board files is lost when it stops.
package main

import (
	"crypto/rand"
	"crypto/rsa"
	"flag"
	"log"
	"net/http"
	"strings"
	"time"

	"gameservices/internal/app"
	"gameservices/internal/boardfiles"
	"gameservices/internal/pow"
	"gameservices/internal/store"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8080", "listen address")
	difficulty := flag.Int("difficulty", 16, "proof-of-work difficulty in leading zero bits")
	boardsDir := flag.String("boards-dir", "out/boards", "folder for published board files")
	googleClientID := flag.String("google-client-id", "", "Google OAuth client ID; empty turns linking off")
	flag.Parse()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		log.Fatal(err)
	}
	macKey := make([]byte, 32)
	if _, err := rand.Read(macKey); err != nil {
		log.Fatal(err)
	}
	issuer := "http://" + *addr
	const keyID = "local-1"

	built, err := app.Build(app.Settings{
		Issuer:         issuer,
		SigningKey:     key,
		SigningKeyID:   keyID,
		MACKey:         macKey,
		PowDifficulty:  pow.Fixed(*difficulty),
		Store:          store.NewMemory(),
		Leaderboard:    store.NewMemoryLeaderboard(),
		BoardFiles:     boardfiles.NewFolder(*boardsDir),
		BoardURL:       issuer + "/boards",
		Servers:        store.NewMemoryServers(),
		GoogleClientID: *googleClientID,
	})
	if err != nil {
		log.Fatal(err)
	}
	wellKnown, err := app.WellKnownHandler(issuer, keyID, &key.PublicKey)
	if err != nil {
		log.Fatal(err)
	}

	boards := http.StripPrefix("/boards/", http.FileServer(http.Dir(*boardsDir)))
	root := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		switch {
		case strings.HasPrefix(r.URL.Path, "/.well-known/"):
			wellKnown.ServeHTTP(rec, r)
		case strings.HasPrefix(r.URL.Path, "/boards/") && r.Method == http.MethodGet:
			rec.Header().Set("Cache-Control", boardfiles.CacheControl)
			boards.ServeHTTP(rec, r)
		default:
			built.Handler.ServeHTTP(rec, r)
		}
		// Log method, path and status only: never headers or bodies, which carry tokens.
		log.Printf("%s %s %d %s", r.Method, r.URL.Path, rec.status, time.Since(start).Round(time.Microsecond))
	})

	log.Printf("local login service on %s (difficulty %d, in-memory, keys regenerate on restart)", issuer, *difficulty)
	srv := &http.Server{Addr: *addr, Handler: root, ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(srv.ListenAndServe())
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}
