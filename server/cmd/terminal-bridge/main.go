package main

import (
	"github.com/multica-ai/multica/server/internal/terminalbridge"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

func main() {
	token, err := os.ReadFile(os.Getenv("MULTICA_TERMINAL_BRIDGE_TOKEN_FILE"))
	if err != nil {
		log.Fatal(err)
	}
	if len(strings.TrimSpace(string(token))) < 32 {
		log.Fatal("bridge token must contain at least 32 characters")
	}
	addr := os.Getenv("MULTICA_TERMINAL_BRIDGE_LISTEN")
	if addr == "" {
		addr = "127.0.0.1:8095"
	}
	server := http.Server{Addr: addr, Handler: terminalbridge.Bridge{Token: strings.TrimSpace(string(token))}, ReadHeaderTimeout: 5 * time.Second}
	log.Printf("terminal bridge listening on %s", addr)
	log.Fatal(server.ListenAndServe())
}
