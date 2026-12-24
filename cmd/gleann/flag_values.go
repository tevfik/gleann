package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// numberFlag returns the numeric value of flag in args. ok is false when the
// flag is absent. A value that is not a number, or is below min, is an error
// (exit 2): ignoring it would run the command with other settings than asked.
func numberFlag[T int | float64](args []string, flag string, min T) (n T, ok bool) {
	val := getFlag(args, flag)
	if val == "" {
		return n, false
	}
	var err error
	switch d := any(&n).(type) {
	case *int:
		*d, err = strconv.Atoi(val)
	case *float64:
		*d, err = strconv.ParseFloat(val, 64)
	}
	if err != nil || !(n >= min) { // NaN too
		fmt.Fprintf(os.Stderr, "error: %s needs a number of at least %v, got %q\n", flag, min, val)
		exitFunc(2)
		return n, false
	}
	return n, true
}

// parseYesNo reads the value of a flag such as --mcp. ok is false for
// anything that is neither yes nor no.
func parseYesNo(val string) (yes, ok bool) {
	switch strings.ToLower(val) {
	case "true", "1", "yes", "on":
		return true, true
	case "false", "0", "no", "off":
		return false, true
	}
	return false, false
}

// mcpFlagValue is parseYesNo for the value of --mcp; anything else ends the
// command with exit 2 (it used to hide the index from MCP).
func mcpFlagValue(val string) bool {
	yes, ok := parseYesNo(val)
	if !ok {
		fmt.Fprintf(os.Stderr, "error: --mcp must be true or false, got %q\n", val)
		exitFunc(2)
	}
	return yes
}
