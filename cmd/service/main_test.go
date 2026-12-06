package main

import (
	"bufio"
	"strings"
	"testing"
)

func TestReadCommandDiscardsAnOversizedLine(t *testing.T) {
	input := bufio.NewReaderSize(strings.NewReader(
		`ctrl {"params":{"id":"nested","pad":"`+strings.Repeat("a", 300)+`"},"id":"lo\u006eg"}`+"\n"+
			`ctrl {"id":"next","method":"queue.status"}`+"\n"), 32)

	line, oversized, id, err := readCommand(input, 64)
	if err != nil || !oversized || len(line) != 64 || id != "long" {
		t.Fatalf("oversized command: len=%d oversized=%v err=%v id=%q", len(line), oversized, err, id)
	}
	line, oversized, id, err = readCommand(input, 64)
	if err != nil || oversized || id != "" || !strings.Contains(string(line), `"id":"next"`) {
		t.Fatalf("next command was not retained: oversized=%v err=%v id=%q", oversized, err, id)
	}
}
