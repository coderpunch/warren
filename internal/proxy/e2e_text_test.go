package proxy

import (
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The end-to-end test compares the close texts that the client of Open
// WebUI gets with the restart text of warren (the answer to Q8, cases E24,
// E62 and E86). Thus its constant must be the text that warren sends.
func TestEndToEndRestartText(t *testing.T) {
	src, err := os.ReadFile("../../test/e2e/openwebui.py")
	if err != nil {
		t.Fatal(err)
	}
	line := "RESTART_TEXT = " + strconv.Quote(restartText)
	if !slices.Contains(strings.Split(string(src), "\n"), line) {
		t.Errorf("test/e2e/openwebui.py does not have the line %s", line)
	}
}
