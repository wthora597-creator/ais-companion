package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"

	"github.com/Mag1cFall/AIStudio2API/companion/internal/core"
	"github.com/Mag1cFall/AIStudio2API/companion/internal/localapi"
)

func main() {
	var settings struct {
		PairingKey string `json:"pairingKey"`
		Listen     string `json:"listen"`
	}
	owner := bufio.NewReader(os.Stdin)
	line, err := owner.ReadSlice('\n')
	if err != nil || json.Unmarshal(line, &settings) != nil {
		fmt.Fprintln(os.Stderr, "Invalid companion control message.")
		os.Exit(1)
	}
	if settings.Listen == "" {
		settings.Listen = core.Address
	}
	server, err := localapi.Start(settings.Listen, settings.PairingKey)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Companion service could not start.")
		os.Exit(1)
	}
	defer server.Stop()
	fmt.Println("ready " + server.BaseURL())
	ownerClosed := make(chan struct{})
	go func() {
		defer close(ownerClosed)
		_, _ = io.Copy(io.Discard, owner)
	}()
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	defer signal.Stop(sig)
	select {
	case <-ownerClosed:
	case <-sig:
	}
}
