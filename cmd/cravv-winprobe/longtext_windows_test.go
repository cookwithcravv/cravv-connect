package main

import (
	"strings"
	"testing"
)

func TestLongTextHasTheExactLength(t *testing.T) {
	number, last, err := randomParts()
	if err != nil {
		t.Fatal(err)
	}
	if len(number) != 4 || len(last) != lastWordLength {
		t.Fatalf("number %q, last word %q", number, last)
	}
	for _, length := range promptLengths {
		text := longText(length, number, last)
		if len(text) != length || !strings.HasPrefix(text, "Number "+number+". word1 word2 ") || !strings.HasSuffix(text, " "+last) {
			t.Errorf("length %d gave %d characters: %q", length, len(text), text)
		}
	}
	// Every remainder can be filled.
	for length := 60; length < 700; length++ {
		if n := len(longText(length, number, last)); n != length {
			t.Fatalf("length %d gave %d characters", length, n)
		}
	}
}

// What the person types is never repeated: it could be a PIN or a name.
func TestLastWordResultRepeatsNothing(t *testing.T) {
	for typed, want := range map[string]string{
		"ABCDEF":     "matched",
		" abcdef ":   "matched",
		"word42":     "did not match, stopped at word 42",
		"Word42..":   "did not match, stopped at word 42",
		"word123456": "did not match",
		"wordada":    "did not match",
		"1234":       "did not match",
		"ada":        "did not match",
		"":           "none",
	} {
		if got := lastWordResult(typed, "ABCDEF"); got != want {
			t.Errorf("lastWordResult(%q) = %q, want %q", typed, got, want)
		}
	}
}

func TestBlockListsLongPrompts(t *testing.T) {
	if b := (results{}).block(); !strings.Contains(b, "4. Long prompts: skipped\n") {
		t.Errorf("without the check:\n%s", b)
	}
	b := results{long: []string{"300 characters: x", "450 characters: y"}}.block()
	if !strings.Contains(b, "4. Long prompts:\n   300 characters: x\n   450 characters: y\n") {
		t.Errorf("with the check:\n%s", b)
	}
}
