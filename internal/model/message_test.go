package model

import (
	"strings"
	"testing"
)

func TestCleanMessageKeepsWhatTheUserTyped(t *testing.T) {
	for in, want := range map[string]string{
		"- a list":              "- a list",
		"/compact":              "/compact",
		"!ls":                   "!ls",
		"  indented\n\ttabbed":  "  indented\n\ttabbed",
		"one\r\ntwo\rthree":     "one\ntwo\nthree",
		"caf\xc3\xa9 and more ": "caf\xc3\xa9 and more ",
	} {
		if got, err := CleanMessage(in); err != nil || got != want {
			t.Errorf("CleanMessage(%q) = %q, %v", in, got, err)
		}
	}
}

func TestCleanMessageRefusesWhatCouldActAsKeys(t *testing.T) {
	for in, want := range map[string]string{
		"":                                     "empty",
		" \r\n\t ":                             "empty",
		"hi\x1b[201~\r1":                       "U+001B",
		"stop\x03":                             "U+0003",
		"c1 \xc2\x9b31m":                       "U+009B",
		"del \x7f":                             "U+007F",
		"broken \xff text":                     "UTF-8",
		strings.Repeat("x", MaxMessageBytes+1): "over the limit",
	} {
		if got, err := CleanMessage(in); err == nil || !strings.Contains(err.Error(), want) || got != "" {
			t.Errorf("CleanMessage(%.20q) = %.20q, %v, want %q", in, got, err, want)
		}
	}
}
