package main

import (
	"bufio"
	"encoding/json"
	"fmt"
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
		fmt.Fprintln(os.Stderr, "start_error invalid_settings")
		os.Exit(1)
	}
	if settings.Listen == "" {
		settings.Listen = core.Address
	}
	server, err := localapi.Start(settings.Listen, settings.PairingKey)
	if err != nil {
		fmt.Fprintln(os.Stderr, "start_error", localapi.StartErrorCode(err))
		os.Exit(1)
	}
	fmt.Println("ready " + server.BaseURL())
	emitDiagnostic := func() {
		body, err := json.Marshal(server.Diagnostics())
		if err == nil {
			fmt.Printf("diagnostics %s\n", body)
		}
	}
	ownerClosed := make(chan struct{})
	go func() {
		defer close(ownerClosed)
		commands := bufio.NewScanner(owner)
		for commands.Scan() {
			if commands.Text() == "diagnostics" {
				emitDiagnostic()
			}
		}
	}()
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	defer signal.Stop(sig)
	select {
	case <-ownerClosed:
	case <-sig:
	}
	server.Stop()
	emitDiagnostic()
}
